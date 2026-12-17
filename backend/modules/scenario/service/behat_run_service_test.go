package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/story2gherkin/database/entities"
)

func TestWaitForAssertionDuringNavigation(t *testing.T) {
	for _, tc := range []struct {
		step    behatStep
		problem string
		value   string
	}{
		{behatStep{Action: "assert_text", Target: "New Collection"}, "No node with given id found", "New Collection"},
		{behatStep{Action: "assert_text", Target: "No test cases yet"}, "Execution context was destroyed.", "No test cases yet."},
		{behatStep{Action: "assert_url", Target: "/console"}, "Cannot find context with specified id", "https://example.com/console"},
	} {
		t.Run(tc.problem, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			reads := 0
			var message string
			err := waitForAssertion(ctx, tc.step, &message, func() (string, error) {
				reads++
				if reads == 1 {
					return "", &cdproto.Error{Code: -32000, Message: tc.problem}
				}
				return tc.value, nil
			})
			if err != nil || reads != 2 {
				t.Fatalf("got %d reads, err %v, want success after two reads", reads, err)
			}
		})
	}
}

func TestWaitForAssertionStopsOnUnrelatedError(t *testing.T) {
	want := &cdproto.Error{Code: -32000, Message: "Target closed"}
	var message string
	reads := 0
	err := waitForAssertion(t.Context(), behatStep{Action: "assert_text", Target: "New Collection"}, &message, func() (string, error) {
		reads++
		if reads > 1 {
			t.Fatal("retried an unrelated protocol error")
		}
		return "", want
	})
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func TestWaitForAssertionReportsPersistentReadError(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	want := &cdproto.Error{Code: -32000, Message: "No node with given id found"}
	var message string
	err := waitForAssertion(ctx, behatStep{Action: "assert_text", Target: "New Collection"}, &message, func() (string, error) {
		return "", want
	})
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) || !errors.Is(err, want) {
		t.Fatalf("got %v (context: %v), want protocol error at deadline", err, ctx.Err())
	}
}

func TestNormalizeBaseURL(t *testing.T) {
	valid := map[string]string{
		"https://staging.example.com":  "https://staging.example.com",
		"https://staging.example.com/": "https://staging.example.com",
		"http://localhost:3000":        "http://localhost:3000",
	}
	for input, want := range valid {
		got, err := normalizeBaseURL(input)
		if err != nil || got != want {
			t.Errorf("normalizeBaseURL(%q) = %q, %v; want %q", input, got, err, want)
		}
	}

	for _, input := range []string{
		"",
		"staging.example.com",
		"ftp://example.com",
		"https://user:pass@example.com",
		"https://example.com?x=1",
	} {
		if _, err := normalizeBaseURL(input); err == nil {
			t.Errorf("normalizeBaseURL(%q) should fail", input)
		}
	}
}

func TestDiagnosticURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://user:pass@example.com/home?token=secret#economic-trend": "https://example.com/home#economic-trend",
		"https://example.com/login#access_token=private":                 "https://example.com/login",
		"data:text/plain,private":                                        "(unavailable)",
		"":                                                               "(unavailable)",
	} {
		if got := diagnosticURL(raw); got != want {
			t.Errorf("diagnosticURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestParseFeature(t *testing.T) {
	gherkin := `Feature: Login

  Scenario: Valid login
    Given I open "/login"
    When I fill "Email" with "<email>"
    And I click "Masuk"
    Then I see "Dashboard"

  Scenario: Wrong password
    Given I open "/login"
    Then I see "Error"
`
	scenarios := parseFeature(gherkin)
	if len(scenarios) != 2 {
		t.Fatalf("scenarios = %d; want 2", len(scenarios))
	}
	if scenarios[0].Name != "Valid login" || len(scenarios[0].Steps) != 4 {
		t.Errorf("first scenario = %+v", scenarios[0])
	}
	if scenarios[1].Name != "Wrong password" || len(scenarios[1].Steps) != 2 {
		t.Errorf("second scenario = %+v", scenarios[1])
	}
}

func TestParseSteps(t *testing.T) {
	steps, err := parseSteps([]string{
		`I open "/login"`,
		`I fill "Email" with "<email>"`,
		`I click "Masuk"`,
		`I see "Dashboard"`,
		`the URL contains "/dashboard"`,
	}, map[string]string{"email": "qa@example.com"})
	if err != nil {
		t.Fatalf("parseSteps() error = %v", err)
	}
	if len(steps) != 5 {
		t.Fatalf("steps = %d; want 5", len(steps))
	}
	if steps[1].Action != "fill" || steps[1].Target != "Email" || steps[1].Value != "qa@example.com" {
		t.Errorf("fill step = %+v", steps[1])
	}
	if steps[1].Text != `I fill "Email" with "<email>"` {
		t.Errorf("original text must be preserved, got %q", steps[1].Text)
	}

	formSteps, err := parseSteps([]string{
		`I select "<gender>" from "Gender dropdown"`,
		`I check "Terms checkbox"`,
		`I uncheck "Newsletter"`,
		`I press Enter in "Collection Name"`,
	}, map[string]string{"gender": "Female"})
	if err != nil {
		t.Fatalf("parseSteps() error = %v", err)
	}
	if s := formSteps[0]; s.Action != "select" || s.Target != "Gender dropdown" || s.Value != "Female" {
		t.Errorf("select step = %+v; want target = dropdown label, value = option", s)
	}
	if s := formSteps[1]; s.Action != "check" || s.Target != "Terms checkbox" {
		t.Errorf("check step = %+v", s)
	}
	if s := formSteps[2]; s.Action != "uncheck" || s.Target != "Newsletter" {
		t.Errorf("uncheck step = %+v", s)
	}

	if s := formSteps[3]; s.Action != "press_enter" || s.Target != "Collection Name" {
		t.Errorf("press enter step = %+v", s)
	}

	if _, err := parseSteps([]string{`I do something else`}, nil); err == nil {
		t.Error("unsupported step should fail")
	}
	if _, err := parseSteps([]string{`I fill "Email" with "<missing>"`}, nil); err == nil {
		t.Error("missing placeholder value should fail")
	}
}

func TestCleanLabel(t *testing.T) {
	cases := map[string]string{
		"Tombol Masuk":         "Masuk",
		"Kolom Email":          "Email",
		"Email":                "Email",
		"Gender dropdown":      "Gender",
		"Terms checkbox":       "Terms",
		"Register button":      "Register",
		"Tombol Simpan button": "Simpan",
		"Button":               "Button",
	}
	for input, want := range cases {
		if got := cleanLabel(input); got != want {
			t.Errorf("cleanLabel(%q) = %q; want %q", input, got, want)
		}
	}
}

func TestOverallStatus(t *testing.T) {
	cases := []struct {
		statuses []string
		want     entities.BehatRunStatus
	}{
		{[]string{"PASS", "PASS"}, entities.BehatRunPass},
		{[]string{"PASS", "FAIL"}, entities.BehatRunFail},
		{[]string{"FAIL", "ERROR"}, entities.BehatRunError},
		{[]string{}, entities.BehatRunPass},
	}
	for _, tc := range cases {
		results := make([]entities.BehatStepResult, 0, len(tc.statuses))
		for _, status := range tc.statuses {
			results = append(results, entities.BehatStepResult{Status: status})
		}
		if got := overallStatus(results); got != tc.want {
			t.Errorf("overallStatus(%v) = %q; want %q", tc.statuses, got, tc.want)
		}
	}
}
