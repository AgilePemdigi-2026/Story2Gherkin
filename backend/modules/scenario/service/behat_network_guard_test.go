package service

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/google/uuid"
	"github.com/story2gherkin/database/entities"
	"github.com/story2gherkin/modules/scenario/dto"
	"github.com/story2gherkin/modules/scenario/repository"
)

type fakeOwnedScenarios struct {
	repository.ReviewRepository
	scenario entities.GherkinScenario
}

func (f fakeOwnedScenarios) GetOwned(context.Context, uuid.UUID, uuid.UUID) (entities.GherkinScenario, error) {
	return f.scenario, nil
}

type fakeBehatRuns struct {
	repository.BehatRunRepository
	created int
}

func (f *fakeBehatRuns) Create(context.Context, *entities.BehatRun) error { f.created++; return nil }
func (f *fakeBehatRuns) Update(context.Context, *entities.BehatRun) error { return nil }

func newBehatService(allowPrivate bool) (BehatRunService, *fakeBehatRuns) {
	runs := &fakeBehatRuns{}
	scenarios := fakeOwnedScenarios{scenario: entities.GherkinScenario{ID: uuid.New(), Status: dto.ScenarioValid}}
	users := fakeUsers{user: entities.User{ID: uuid.New(), Role: entities.RoleSystemAnalyst}}
	return NewBehatRunService(runs, scenarios, users, allowPrivate), runs
}

func TestRunRejectsInternalBaseURLBeforeStartingBrowser(t *testing.T) {
	service, runs := newBehatService(false)
	steps := []dto.BehatStepInput{{Text: "open", Action: "open", Value: "/"}}
	for _, base := range []string{
		"http://127.0.0.1:8001",         // ai-service on the host
		"http://localhost:5173",         // loopback by name
		"http://192.168.88.217:11434",   // LAN (Ollama VM)
		"http://169.254.169.254/latest", // cloud metadata
		"http://[::1]:8888",             // IPv6 loopback
		"http://[::ffff:10.0.0.5]:5432", // IPv4-mapped private address
	} {
		_, err := service.Run(context.Background(), uuid.NewString(), uuid.NewString(),
			dto.BehatRunRequest{BaseURL: base, Steps: steps})
		if !errors.Is(err, ErrBehatBlockedTarget) {
			t.Errorf("Run(%s) error = %v; want ErrBehatBlockedTarget", base, err)
		}
	}
	if runs.created != 0 {
		t.Errorf("blocked requests created %d run record(s); want 0", runs.created)
	}
}

func TestRunAllowsPrivateTargetsOnlyWhenEnabled(t *testing.T) {
	requireBrowser(t)
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "<p>local app</p>")
	}))
	t.Cleanup(local.Close)

	service, runs := newBehatService(true)
	result, err := service.Run(context.Background(), uuid.NewString(), uuid.NewString(), dto.BehatRunRequest{
		BaseURL: local.URL,
		Steps: []dto.BehatStepInput{
			{Text: "open", Action: "open", Value: "/"},
			{Text: "check", Action: "assert_text", Value: "local app"},
		},
	})
	if err != nil || result.Status != "PASS" || runs.created != 1 {
		t.Errorf("Run with private targets enabled = %+v, %v (created %d); want PASS", result, err, runs.created)
	}
}

func TestIsPublicAddr(t *testing.T) {
	public := []string{"8.8.8.8", "1.1.1.1", "203.0.114.1", "2606:4700:4700::1111"}
	internal := []string{
		"127.0.0.1", "10.0.0.1", "172.17.0.2", "192.168.88.217", "169.254.169.254",
		"100.64.0.1", "0.0.0.0", "224.0.0.1", "255.255.255.255", "198.18.0.1",
		"192.0.2.10", "::", "::1", "fe80::1", "fc00::1", "fd12::1", "ff02::1",
		"::ffff:127.0.0.1", "::ffff:192.168.1.1", "64:ff9b::a00:1", "2001:db8::1",
	}
	for _, raw := range public {
		if !isPublicAddr(netip.MustParseAddr(raw)) {
			t.Errorf("isPublicAddr(%s) = false; want true", raw)
		}
	}
	for _, raw := range internal {
		if isPublicAddr(netip.MustParseAddr(raw)) {
			t.Errorf("isPublicAddr(%s) = true; want false", raw)
		}
	}
}

func TestCheckPublicHost(t *testing.T) {
	ctx := context.Background()
	if err := checkPublicHost(ctx, net.DefaultResolver, "8.8.8.8"); err != nil {
		t.Errorf("public IP rejected: %v", err)
	}
	for _, host := range []string{"127.0.0.1", "192.168.88.217", "169.254.169.254", "[::1]", "::1", "localhost"} {
		if err := checkPublicHost(ctx, net.DefaultResolver, host); !errors.Is(err, ErrBehatBlockedTarget) {
			t.Errorf("checkPublicHost(%q) = %v; want ErrBehatBlockedTarget", host, err)
		}
	}
	if err := checkPublicHost(ctx, net.DefaultResolver, "no-such-host.invalid"); !errors.Is(err, ErrBehatInvalid) {
		t.Errorf("unresolvable host = %v; want ErrBehatInvalid", err)
	}
}

func TestOpenURL(t *testing.T) {
	base := "https://staging.example.com"
	for value, want := range map[string]string{
		"":         "https://staging.example.com",
		"/login":   "https://staging.example.com/login",
		"/a?b=1#c": "https://staging.example.com/a?b=1#c",
	} {
		if got, err := openURL(base, value); err != nil || got != want {
			t.Errorf("openURL(%q) = %q, %v; want %q", value, got, err, want)
		}
	}
	for _, value := range []string{"@evil.example", ".evil.example/x", ":8080/admin", "evil"} {
		if got, err := openURL(base, value); err == nil {
			t.Errorf("openURL(%q) = %q; want rejection", value, got)
		}
	}
}

// allowPorts permits loopback test servers on the given ports and nothing else.
func allowPorts(servers ...*httptest.Server) egressPolicy {
	allowed := map[uint16]bool{}
	for _, server := range servers {
		allowed[netip.MustParseAddrPort(server.Listener.Addr().String()).Port()] = true
	}
	return func(target netip.AddrPort) bool { return allowed[target.Port()] }
}

func proxiedClient(t *testing.T, proxy *egressProxy, tlsConfig *tls.Config) *http.Client {
	t.Helper()
	proxyURL, err := url.Parse(proxy.URL())
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSClientConfig: tlsConfig},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func startProxy(t *testing.T, policy egressPolicy) *egressProxy {
	t.Helper()
	proxy, err := startEgressProxy(policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxy.Close)
	return proxy
}

func countingServer(t *testing.T, tlsServer bool, body string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	hits := &atomic.Int32{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, body)
	})
	server := httptest.NewUnstartedServer(handler)
	if tlsServer {
		server.StartTLS()
	} else {
		server.Start()
	}
	t.Cleanup(server.Close)
	return server, hits
}

func TestEgressProxyForwardsAllowedTraffic(t *testing.T) {
	plain, _ := countingServer(t, false, "plain ok")
	secure, _ := countingServer(t, true, "tls ok")
	proxy := startProxy(t, allowPorts(plain, secure))
	client := proxiedClient(t, proxy, secure.Client().Transport.(*http.Transport).TLSClientConfig)

	for server, want := range map[*httptest.Server]string{plain: "plain ok", secure: "tls ok"} {
		response, err := client.Get(server.URL)
		if err != nil {
			t.Fatalf("GET %s through proxy: %v", server.URL, err)
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK || string(body) != want {
			t.Errorf("GET %s = %d %q; want 200 %q", server.URL, response.StatusCode, body, want)
		}
	}
	if blocked := proxy.Blocked(); len(blocked) != 0 {
		t.Errorf("Blocked() = %v; want none", blocked)
	}
}

func TestEgressProxyBlocksInternalTraffic(t *testing.T) {
	plain, plainHits := countingServer(t, false, "internal")
	secure, secureHits := countingServer(t, true, "internal")
	proxy := startProxy(t, publicOnly)
	client := proxiedClient(t, proxy, secure.Client().Transport.(*http.Transport).TLSClientConfig)

	response, err := client.Get(plain.URL)
	if err != nil {
		t.Fatalf("GET through proxy: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Errorf("plain HTTP status = %d; want 403", response.StatusCode)
	}

	// A hostname is checked after resolution, at dial time.
	port := plain.Listener.Addr().(*net.TCPAddr).Port
	response, err = client.Get(fmt.Sprintf("http://localhost:%d/", port))
	if err != nil {
		t.Fatalf("GET localhost through proxy: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Errorf("localhost status = %d; want 403", response.StatusCode)
	}

	if _, err := client.Get(secure.URL); err == nil {
		t.Error("HTTPS tunnel to an internal address succeeded; want CONNECT refused")
	}

	if plainHits.Load() != 0 || secureHits.Load() != 0 {
		t.Errorf("internal servers were reached: plain=%d tls=%d", plainHits.Load(), secureHits.Load())
	}
	if blocked := proxy.Blocked(); len(blocked) != 3 {
		t.Errorf("Blocked() = %v; want 3 entries", blocked)
	}
}

// requireBrowser skips browser tests where no headless Chrome/Chromium exists.
func requireBrowser(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("browser test skipped in -short mode")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, append(
		chromedp.DefaultExecAllocatorOptions[:], chromedp.NoSandbox, chromedp.DisableGPU,
	)...)
	defer cancelAlloc()
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()
	if err := chromedp.Run(browserCtx); err != nil {
		t.Skipf("headless Chrome unavailable: %v", err)
	}
}

func TestExecuteStepsKeepsBrowserOffInternalAddresses(t *testing.T) {
	requireBrowser(t)

	internal, internalHits := countingServer(t, false, "internal secret")
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, internal.URL+"/secret", http.StatusFound)
		case "/beacon":
			fmt.Fprintf(w, `<p>public page</p><img src="%s/pixel.png"><script>fetch(%q).catch(() => {})</script>`,
				internal.URL, internal.URL+"/fetch")
		default:
			fmt.Fprint(w, "<p>public page</p>")
		}
	}))
	t.Cleanup(public.Close)

	steps := func(path, text string) []dto.BehatStepInput {
		return []dto.BehatStepInput{
			{Text: "open", Action: "open", Value: path},
			{Text: "check", Action: "assert_text", Value: text},
		}
	}
	guarded := allowPorts(public)

	results, _ := executeSteps(context.Background(), public.URL, steps("/", "public page"), guarded)
	if status := overallStatus(results); status != "PASS" {
		t.Fatalf("allowed page through the guard = %s %+v; want PASS", status, results)
	}

	results, _ = executeSteps(context.Background(), public.URL, steps("/redirect", "internal secret"), guarded)
	if status := overallStatus(results); status == "PASS" {
		t.Errorf("redirect to an internal address passed: %+v", results)
	}
	if !strings.Contains(results[len(results)-1].Message+results[0].Message, "blocked request") {
		t.Errorf("redirect result does not explain the block: %+v", results)
	}

	results, _ = executeSteps(context.Background(), public.URL, steps("/beacon", "public page"), guarded)
	if status := overallStatus(results); status != "PASS" {
		t.Errorf("page with blocked subresources = %s %+v; want PASS", status, results)
	}
	time.Sleep(300 * time.Millisecond) // let any stray subresource request arrive
	if hits := internalHits.Load(); hits != 0 {
		t.Fatalf("internal server reached %d time(s) through redirect, image or fetch", hits)
	}

	// Control: without the guard the same redirect does reach the internal server,
	// which proves the assertions above can detect a leak.
	results, _ = executeSteps(context.Background(), public.URL, steps("/redirect", "internal secret"), nil)
	if status := overallStatus(results); status != "PASS" || internalHits.Load() == 0 {
		t.Errorf("unguarded control = %s, hits=%d; want PASS and a hit", status, internalHits.Load())
	}
}
