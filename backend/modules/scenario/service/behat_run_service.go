package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/google/uuid"
	"github.com/story2gherkin/database/entities"
	"github.com/story2gherkin/modules/scenario/dto"
	"github.com/story2gherkin/modules/scenario/repository"
	"gorm.io/gorm"
)

var (
	ErrBehatForbidden = errors.New("only System Analysts may run end-to-end tests")
	ErrBehatNotFound  = errors.New("scenario not found")
	ErrBehatInvalid   = errors.New("invalid end-to-end test request")
	// ErrBehatBlockedTarget prevents the server-side browser from reaching
	// Docker services, the LAN, loopback or cloud metadata (SSRF).
	ErrBehatBlockedTarget = errors.New("the base URL points to a private or internal network address")
)

const (
	behatStepTimeout  = 10 * time.Second
	behatTotalTimeout = 60 * time.Second
	behatHistoryLimit = 10
)

type BehatRunService interface {
	Run(ctx context.Context, userID, scenarioID string, req dto.BehatRunRequest) (dto.BehatRunResponse, error)
	History(ctx context.Context, userID, scenarioID string) ([]dto.BehatRunSummary, error)
}

type behatRunService struct {
	runs      repository.BehatRunRepository
	scenarios repository.ReviewRepository
	users     ReviewUserRepository
	// allowPrivateTargets disables the network guard. Only for local
	// development, where the application under test runs on localhost/LAN.
	allowPrivateTargets bool
}

func NewBehatRunService(
	runs repository.BehatRunRepository,
	scenarios repository.ReviewRepository,
	users ReviewUserRepository,
	allowPrivateTargets bool,
) BehatRunService {
	return &behatRunService{
		runs:                runs,
		scenarios:           scenarios,
		users:               users,
		allowPrivateTargets: allowPrivateTargets,
	}
}

func (s *behatRunService) authorize(ctx context.Context, userID string) (uuid.UUID, error) {
	id, err := uuid.Parse(userID)
	if err != nil {
		return uuid.Nil, ErrBehatForbidden
	}
	user, err := s.users.GetUserById(ctx, nil, id.String())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, ErrBehatForbidden
	}
	if err != nil {
		return uuid.Nil, err
	}
	if user.Role != entities.RoleSystemAnalyst {
		return uuid.Nil, ErrBehatForbidden
	}
	return id, nil
}

func (s *behatRunService) ownedScenario(
	ctx context.Context,
	owner uuid.UUID,
	scenarioID string,
) (entities.GherkinScenario, error) {
	id, err := uuid.Parse(scenarioID)
	if err != nil {
		return entities.GherkinScenario{}, ErrBehatNotFound
	}
	scenario, err := s.scenarios.GetOwned(ctx, owner, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return entities.GherkinScenario{}, ErrBehatNotFound
	}
	return scenario, err
}

func (s *behatRunService) Run(
	ctx context.Context,
	userID, scenarioID string,
	req dto.BehatRunRequest,
) (dto.BehatRunResponse, error) {
	owner, err := s.authorize(ctx, userID)
	if err != nil {
		return dto.BehatRunResponse{}, err
	}
	scenario, err := s.ownedScenario(ctx, owner, scenarioID)
	if err != nil {
		return dto.BehatRunResponse{}, err
	}
	if scenario.Status != dto.ScenarioValid {
		return dto.BehatRunResponse{}, ErrBehatInvalid
	}
	base, err := normalizeBaseURL(req.BaseURL)
	if err != nil {
		return dto.BehatRunResponse{}, ErrBehatInvalid
	}
	var policy egressPolicy
	if !s.allowPrivateTargets {
		baseURL, _ := url.Parse(base)
		if err := checkPublicHost(ctx, net.DefaultResolver, baseURL.Hostname()); err != nil {
			return dto.BehatRunResponse{}, err
		}
		policy = publicOnly
	}

	parsed := parseFeature(scenario.GherkinText)
	if len(parsed) == 0 {
		return dto.BehatRunResponse{}, ErrBehatInvalid
	}
	target := parsed[0]
	if req.Scenario != "" {
		found := false
		for _, item := range parsed {
			if item.Name == req.Scenario {
				target, found = item, true
				break
			}
		}
		if !found {
			return dto.BehatRunResponse{}, ErrBehatInvalid
		}
	}

	steps, err := parseSteps(target.Steps, req.Values)
	if err != nil {
		return dto.BehatRunResponse{}, ErrBehatInvalid
	}

	run := &entities.BehatRun{
		ID:         uuid.New(),
		ScenarioID: scenario.ID,
		OwnerID:    owner,
		BaseURL:    base,
		Status:     entities.BehatRunError,
		Steps:      []entities.BehatStepResult{},
	}
	if err := s.runs.Create(ctx, run); err != nil {
		return dto.BehatRunResponse{}, err
	}

	started := time.Now()
	results, message := executeSteps(context.Background(), base, steps, policy)
	run.Steps = results
	run.Message = message
	run.DurationMS = time.Since(started).Milliseconds()
	run.Status = overallStatus(results)
	_ = s.runs.Update(ctx, run)

	return dto.BehatRunResponse{
		RunID:      run.ID.String(),
		Status:     string(run.Status),
		DurationMS: run.DurationMS,
		Steps:      toStepDTO(results),
		Message:    message,
	}, nil
}

func (s *behatRunService) History(
	ctx context.Context,
	userID, scenarioID string,
) ([]dto.BehatRunSummary, error) {
	owner, err := s.authorize(ctx, userID)
	if err != nil {
		return nil, err
	}
	scenario, err := s.ownedScenario(ctx, owner, scenarioID)
	if err != nil {
		return nil, err
	}
	rows, err := s.runs.ListByScenario(ctx, owner, scenario.ID, behatHistoryLimit)
	if err != nil {
		return nil, err
	}

	summaries := make([]dto.BehatRunSummary, 0, len(rows))
	for _, row := range rows {
		summaries = append(summaries, dto.BehatRunSummary{
			RunID:      row.ID.String(),
			Status:     string(row.Status),
			BaseURL:    row.BaseURL,
			DurationMS: row.DurationMS,
			Steps:      toStepDTO(row.Steps),
			Message:    row.Message,
			CreatedAt:  row.CreatedAt,
		})
	}
	return summaries, nil
}

func normalizeBaseURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", ErrBehatInvalid
	}
	return strings.TrimRight(u.String(), "/"), nil
}

type behatScenario struct {
	Name  string
	Steps []string
}

// parseFeature extracts scenarios and their step text from saved Gherkin.
func parseFeature(gherkin string) []behatScenario {
	scenarios := []behatScenario{}
	current := -1
	for _, line := range strings.Split(gherkin, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(trimmed), "scenario:") {
			scenarios = append(scenarios, behatScenario{
				Name: strings.TrimSpace(trimmed[len("scenario:"):]),
			})
			current = len(scenarios) - 1
			continue
		}
		if current < 0 {
			continue
		}
		for _, keyword := range []string{"Given ", "When ", "Then ", "And ", "But "} {
			if strings.HasPrefix(trimmed, keyword) {
				scenarios[current].Steps = append(
					scenarios[current].Steps,
					strings.TrimSpace(trimmed[len(keyword):]),
				)
				break
			}
		}
	}
	return scenarios
}

type behatStep struct {
	Text   string
	Action string
	Target string
	Value  string
}

var behatStepPatterns = []struct {
	action  string
	pattern *regexp.Regexp
}{
	{"open", regexp.MustCompile(`^I open "([^"]+)"$`)},
	{"fill", regexp.MustCompile(`^I fill "([^"]+)" with "([^"]*)"$`)},
	{"press_enter", regexp.MustCompile(`^I press Enter in "([^"]+)"$`)},
	{"click", regexp.MustCompile(`^I click "([^"]+)"$`)},
	// Mink style: the option comes first, the dropdown label second.
	{"select", regexp.MustCompile(`^I select "([^"]+)" from "([^"]+)"$`)},
	{"check", regexp.MustCompile(`^I check "([^"]+)"$`)},
	{"uncheck", regexp.MustCompile(`^I uncheck "([^"]+)"$`)},
	{"assert_text", regexp.MustCompile(`^I see "([^"]+)"$`)},
	{"assert_url", regexp.MustCompile(`^the URL contains "([^"]+)"$`)},
}

var placeholderPattern = regexp.MustCompile(`<([A-Za-z0-9_]+)>`)

func substitute(text string, values map[string]string) (string, error) {
	missing := ""
	result := placeholderPattern.ReplaceAllStringFunc(text, func(match string) string {
		key := match[1 : len(match)-1]
		value, ok := values[key]
		if !ok {
			missing = key
			return match
		}
		return value
	})
	if missing != "" {
		return "", fmt.Errorf("missing value for <%s>", missing)
	}
	return result, nil
}

func parseSteps(texts []string, values map[string]string) ([]behatStep, error) {
	steps := make([]behatStep, 0, len(texts))
	for _, original := range texts {
		resolved, err := substitute(original, values)
		if err != nil {
			return nil, err
		}
		matched := false
		for _, candidate := range behatStepPatterns {
			if match := candidate.pattern.FindStringSubmatch(resolved); match != nil {
				step := behatStep{Text: original, Action: candidate.action, Target: match[1]}
				if len(match) > 2 {
					step.Value = match[2]
				}
				if candidate.action == "select" {
					// Keep Target as the element label for every action.
					step.Target, step.Value = match[2], match[1]
				}
				steps = append(steps, step)
				matched = true
				break
			}
		}
		if !matched {
			return nil, fmt.Errorf("unsupported step: %s", original)
		}
	}
	return steps, nil
}

func overallStatus(results []entities.BehatStepResult) entities.BehatRunStatus {
	status := entities.BehatRunPass
	for _, result := range results {
		switch result.Status {
		case "ERROR":
			return entities.BehatRunError
		case "FAIL":
			status = entities.BehatRunFail
		}
	}
	return status
}

func toStepDTO(results []entities.BehatStepResult) []dto.BehatStepResult {
	steps := make([]dto.BehatStepResult, 0, len(results))
	for _, result := range results {
		steps = append(steps, dto.BehatStepResult{
			Index:   result.Index,
			Text:    result.Text,
			Status:  result.Status,
			Message: result.Message,
		})
	}
	return steps
}

// assertionError marks a failed check, not an infrastructure failure.
type assertionError struct{ message string }

func (e assertionError) Error() string { return e.message }

// executeSteps runs the steps in headless Chromium. A non-nil policy routes
// every browser connection through an egress proxy that enforces it.
func executeSteps(
	parent context.Context,
	base string,
	steps []behatStep,
	policy egressPolicy,
) ([]entities.BehatStepResult, string) {
	ctx, cancel := context.WithTimeout(parent, behatTotalTimeout)
	defer cancel()

	options := append(
		chromedp.DefaultExecAllocatorOptions[:],
		chromedp.NoSandbox,
		chromedp.DisableGPU,
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.CombinedOutput(os.Stderr),
	)

	var proxy *egressProxy
	if policy != nil {
		var err error
		if proxy, err = startEgressProxy(policy); err != nil {
			return failAll(steps, "could not start the network guard: "+err.Error())
		}
		defer proxy.Close()
		options = append(options,
			chromedp.ProxyServer(proxy.URL()),
			// Chromium bypasses proxies for loopback unless told otherwise.
			chromedp.Flag("proxy-bypass-list", "<-loopback>"),
			// WebRTC and QUIC use UDP, which would not pass through the proxy.
			chromedp.Flag("force-webrtc-ip-handling-policy", "disable_non_proxied_udp"),
			chromedp.Flag("disable-quic", true),
		)
	}

	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, options...)
	defer cancelAlloc()

	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()

	results := make([]entities.BehatStepResult, 0, len(steps))
	if len(steps) == 0 {
		return results, ""
	}
	// The first Do owns the Chrome session for the lifetime of its context.
	err := chromedp.Do(browserCtx)
	for index, step := range steps {
		result := entities.BehatStepResult{Index: index + 1, Text: step.Text, Status: "PASS"}
		if err == nil {
			stepCtx, cancelStep := context.WithTimeout(browserCtx, behatStepTimeout)
			err = runStep(stepCtx, base, step, &result.Message)
			cancelStep()
		}

		if err != nil {
			log.Printf("behat step %d failed: %v", index+1, err)
			result.Status = "ERROR"
			var assertion assertionError
			if errors.As(err, &assertion) {
				result.Status = "FAIL"
			}
			result.Message = err.Error()
			if proxy != nil {
				if blocked := proxy.Blocked(); len(blocked) > 0 {
					result.Message += " (blocked request to private or internal address: " + blocked[len(blocked)-1] + ")"
				}
			}
			results = append(results, result)
			for rest := index + 1; rest < len(steps); rest++ {
				results = append(results, entities.BehatStepResult{
					Index:  rest + 1,
					Text:   steps[rest].Text,
					Status: "SKIPPED",
				})
			}
			return results, result.Message
		}
		results = append(results, result)
	}
	return results, ""
}

// failAll reports an infrastructure error before any step could run.
func failAll(steps []behatStep, message string) ([]entities.BehatStepResult, string) {
	results := make([]entities.BehatStepResult, 0, len(steps))
	for index, step := range steps {
		result := entities.BehatStepResult{Index: index + 1, Text: step.Text, Status: "SKIPPED"}
		if index == 0 {
			result.Status, result.Message = "ERROR", message
		}
		results = append(results, result)
	}
	return results, message
}

// openURL joins the base URL and a path, refusing values such as "@other.host"
// that would move navigation to a different host than the one validated.
func openURL(base, path string) (string, error) {
	baseURL, err := url.Parse(base)
	if err != nil {
		return "", assertionError{"invalid base URL"}
	}
	target, err := url.Parse(base + path)
	if err != nil || target.Host != baseURL.Host || target.User != nil {
		return "", assertionError{"open must stay on the base URL host; use a path such as /login"}
	}
	return target.String(), nil
}

func runStep(ctx context.Context, base string, step behatStep, message *string) error {
	switch step.Action {
	case "open":
		target, err := openURL(base, step.Target)
		if err != nil {
			return err
		}
		return chromedp.Do(ctx, chromedp.Navigate(target))

	case "fill", "press_enter":
		selector := inputXPath(step.Target)
		keys := step.Value
		if step.Action == "press_enter" {
			keys = kb.Enter
		}
		return chromedp.Do(ctx,
			chromedp.WaitVisible(selector),
			chromedp.SendKeys(selector, keys),
		)

	case "click":
		nodes, err := chromedp.Run(ctx, chromedp.Nodes(clickTargets(step.Target)))
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("no visible, enabled click target before timeout")
		}
		if err != nil {
			return err
		}
		if len(nodes) != 1 {
			return fmt.Errorf("ambiguous click: %d matching controls, use a more specific label", len(nodes))
		}
		node := nodes[0]
		node.RLock()
		tag := strings.ToLower(node.NodeName)
		node.RUnlock()
		if err := chromedp.Do(ctx, chromedp.MouseClickNode(node)); err != nil {
			return fmt.Errorf("click <%s>: %w", tag, err)
		}
		*message = "clicked <" + tag + ">"
		return nil

	case "select":
		selector := selectXPath(step.Target)
		if err := chromedp.Do(ctx, chromedp.WaitVisible(selector)); err != nil {
			return err
		}
		outcome, err := chromedp.Run(ctx, chromedp.Evaluate[string](selectOptionJS(selector, step.Value)))
		if err != nil {
			return err
		}
		if outcome != "ok" {
			return assertionError{fmt.Sprintf("option %q not found in dropdown %q", step.Value, step.Target)}
		}
		return nil

	case "check", "uncheck":
		selector := checkboxXPath(step.Target)
		want := step.Action == "check"
		// WaitReady, not WaitVisible: styled checkboxes often hide the real input.
		if err := chromedp.Do(ctx, chromedp.WaitReady(selector)); err != nil {
			return err
		}
		outcome, err := chromedp.Run(ctx, chromedp.Evaluate[string](setCheckedJS(selector, want)))
		if err != nil {
			return err
		}
		if outcome != "ok" {
			return assertionError{fmt.Sprintf("could not %s %q", step.Action, step.Target)}
		}
		return nil

	case "assert_text", "assert_url":
		// Resolve the body and read its rendered text in one evaluation.
		// A redirect can invalidate a node ID between separate DOM calls.
		read := chromedp.Evaluate[string](`document.body?.getClientRects().length ? document.body.innerText : ""`)
		if step.Action == "assert_url" {
			read = chromedp.Location()
		}
		return waitForAssertion(ctx, step, message, func() (string, error) {
			return chromedp.Run(ctx, read)
		})
	}

	return assertionError{"unsupported action: " + step.Action}
}

func isNavigationReadError(err error) bool {
	var protocolErr *cdproto.Error
	if !errors.As(err, &protocolErr) || protocolErr.Code != -32000 {
		return false
	}
	switch protocolErr.Message {
	case "No node with given id found", "Execution context was destroyed.", "Cannot find context with specified id":
		return true
	}
	return false
}

func waitForAssertion(ctx context.Context, step behatStep, message *string, read func() (string, error)) error {
	var last string
	var lastReadErr error
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		value, err := read()
		if err == nil {
			last, lastReadErr = value, nil
			if strings.Contains(value, step.Target) {
				if step.Action == "assert_url" {
					*message = "URL " + diagnosticURL(value)
				}
				return nil
			}
		} else if isNavigationReadError(err) {
			lastReadErr = err
		} else if !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		select {
		case <-ctx.Done():
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return ctx.Err()
			}
			if lastReadErr != nil {
				return lastReadErr
			}
			if step.Action == "assert_url" {
				return assertionError{fmt.Sprintf("URL %q did not match before timeout", diagnosticURL(last))}
			}
			return assertionError{fmt.Sprintf("text %q not found on the page before timeout", step.Target)}
		case <-ticker.C:
		}
	}
}

const asciiUpper = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
const asciiLower = "abcdefghijklmnopqrstuvwxyz"

var labelPrefixes = []string{
	"tombol ", "kolom ", "field ", "button ", "input ", "link ", "tautan ", "menu ",
	"dropdown ", "checkbox ", "select ", "pilihan ", "centang ",
}

var labelSuffixes = []string{
	" field", " button", " input", " link", " menu", " dropdown", " checkbox", " select",
}

// cleanLabel drops common UI prefixes and suffixes so "Tombol Masuk" matches
// the text "Masuk" and "Gender dropdown" matches a select named "gender".
func cleanLabel(label string) string {
	lower := strings.ToLower(label)
	for _, prefix := range labelPrefixes {
		if strings.HasPrefix(lower, prefix) && len(strings.TrimSpace(label[len(prefix):])) > 0 {
			label = strings.TrimSpace(label[len(prefix):])
			lower = strings.ToLower(label)
			break
		}
	}
	for _, suffix := range labelSuffixes {
		if strings.HasSuffix(lower, suffix) && len(strings.TrimSpace(label[:len(label)-len(suffix)])) > 0 {
			return strings.TrimSpace(label[:len(label)-len(suffix)])
		}
	}
	return label
}

func lowerContains(expr, value string) string {
	return fmt.Sprintf("contains(translate(%s,%q,%q),%q)", expr, asciiUpper, asciiLower, strings.ToLower(value))
}

// fieldPredicate matches a form control by placeholder, name, id, aria-label
// or the text of a <label for="...">.
func fieldPredicate(value string) string {
	return strings.Join([]string{
		lowerContains("@placeholder", value),
		lowerContains("@name", value),
		lowerContains("@id", value),
		lowerContains("@aria-label", value),
		fmt.Sprintf("@id = //label[%s]/@for", lowerContains(".", value)),
	}, " or ")
}

func inputXPath(label string) string {
	// A hidden create form can share its input label with the active rename editor.
	return "//input[not(@type='hidden') and not(ancestor-or-self::*[@hidden])][" +
		fieldPredicate(cleanLabel(label)) + "]"
}

func selectXPath(label string) string {
	return "//select[" + fieldPredicate(cleanLabel(label)) + "]"
}

// checkboxXPath finds a checkbox or radio by its attributes or label, a
// checkbox wrapped in its <label>, or a custom role="checkbox" element.
func checkboxXPath(label string) string {
	value := cleanLabel(label)
	box := "(@type='checkbox' or @type='radio')"
	return "//input[" + box + " and (" + fieldPredicate(value) + ")]" +
		" | //label[" + lowerContains(".", value) + "]//input[" + box + "]" +
		" | //*[@role='checkbox' and (" + lowerContains(".", value) + " or " + lowerContains("@aria-label", value) + ")]"
}

// jsString encodes a Go string as a JavaScript string literal.
func jsString(s string) string {
	encoded, _ := json.Marshal(s)
	return string(encoded)
}

const jsFindByXPath = `document.evaluate(%s, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null).singleNodeValue`

// selectOptionJS picks the option whose text or value matches, then fires
// input and change events so framework-controlled selects see the change.
func selectOptionJS(xpath, option string) string {
	return fmt.Sprintf(`(() => {
  const el = `+jsFindByXPath+`;
  if (!el || !el.options) return "missing";
  const want = %s.trim().toLowerCase();
  const options = Array.from(el.options);
  const text = (o) => o.text.trim().toLowerCase();
  const match = options.find((o) => text(o) === want || o.value.toLowerCase() === want)
    || options.find((o) => text(o).includes(want));
  if (!match) return "no-option";
  Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value").set.call(el, match.value);
  el.dispatchEvent(new Event("input", { bubbles: true }));
  el.dispatchEvent(new Event("change", { bubbles: true }));
  return "ok";
})()`, jsString(xpath), jsString(option))
}

// setCheckedJS clicks the checkbox only when its state differs from want,
// so checking an already checked box leaves it checked.
func setCheckedJS(xpath string, want bool) string {
	return fmt.Sprintf(`(() => {
  const el = `+jsFindByXPath+`;
  if (!el) return "missing";
  const state = () => ("checked" in el) ? el.checked : el.getAttribute("aria-checked") === "true";
  if (state() !== %t) el.click();
  return state() === %t ? "ok" : "unchanged";
})()`, jsString(xpath), want, want)
}

// Compare the full browser URL, but never persist credentials, query strings or
// parameterized fragments in the diagnostic. Keep simple in-page anchors.
var pageAnchor = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)

func diagnosticURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "(unavailable)"
	}
	u.User, u.RawQuery, u.ForceQuery = nil, "", false
	if !pageAnchor.MatchString(u.Fragment) {
		u.Fragment, u.RawFragment = "", ""
	}
	return u.String()
}

// Return the best visible matches together so a tie never falls back to DOM order.
// chromedp retries an empty result until the step deadline.
func clickTargets(label string) chromedp.JSPath {
	return chromedp.JSPath(fmt.Sprintf(`(() => {
  const normalize = s => (s || "").trim().replace(/\s+/g, " ").toLowerCase();
  const raw = normalize(%s);
  const want = normalize(%s);
  let best = 0, matches = [];
  for (const el of document.querySelectorAll('button,a,input[type=submit],input[type=button],input[type=reset],[role=button]')) {
    if (el.matches(':disabled') || el.closest('[inert],[aria-disabled="true"]') ||
        !el.getClientRects().length || getComputedStyle(el).visibility !== "visible") continue;
    const names = [el.getAttribute("aria-label"), el.tagName === "INPUT" ? el.value : el.innerText].map(normalize);
    let score = 0;
    for (const name of names) {
      if (!name || !want) continue;
      // A decorative arrow does not change a button's action.
      const plain = name.replace(/\s*[→↗]$/, "");
      if (name === raw || plain === raw) score = 3;
      else if (name === want || plain === want) score = Math.max(score, 2);
      else if (name.includes(want)) score = Math.max(score, 1);
    }
    if (!score) continue;
    // A form submit beats an equally named navigation link.
    score = score * 2 + (el.form && el.type === "submit" ? 1 : 0);
    if (score > best) { best = score; matches = []; }
    if (score === best) matches.push(el);
  }
  return matches;
})()`, jsString(label), jsString(cleanLabel(label))))
}
