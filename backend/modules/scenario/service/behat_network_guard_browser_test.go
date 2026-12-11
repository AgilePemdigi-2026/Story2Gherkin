//go:build browser

package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/google/uuid"
	"github.com/story2gherkin/modules/scenario/dto"
)

// Run with: go test -tags browser ./modules/scenario/service/

// requireBrowser skips when no headless Chrome/Chromium is available.
func requireBrowser(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, append(
		chromedp.DefaultExecAllocatorOptions[:], chromedp.NoSandbox, chromedp.DisableGPU,
	)...)
	defer cancelAlloc()
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()
	if err := chromedp.Do(browserCtx); err != nil {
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

	steps := func(path, text string) []behatStep {
		return []behatStep{
			{Text: "open", Action: "open", Target: path},
			{Text: "check", Action: "assert_text", Target: text},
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

func TestRunAllowsPrivateTargetsOnlyWhenEnabled(t *testing.T) {
	requireBrowser(t)
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "<p>local app</p>")
	}))
	t.Cleanup(local.Close)

	service, runs := newBehatService(true)
	result, err := service.Run(context.Background(), uuid.NewString(), uuid.NewString(),
		dto.BehatRunRequest{BaseURL: local.URL})
	if err != nil || result.Status != "PASS" || runs.created != 1 {
		t.Errorf("Run with private targets enabled = %+v, %v (created %d); want PASS", result, err, runs.created)
	}
}
