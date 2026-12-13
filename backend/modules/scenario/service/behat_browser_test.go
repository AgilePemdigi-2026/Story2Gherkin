//go:build browser

package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestExecuteStepsKeepsBrowserAcrossLoginSteps(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<form onsubmit="event.preventDefault(); if (this.email.value === 'qa@example.com' && this.password.value === 'test') setTimeout(() => { history.pushState(null, '', '/generate'); setTimeout(() => this.replaceWith('Dashboard'), 350) }, 350)">
			<input name="email"><input name="password" type="password"><button>Login</button>
		</form>`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	steps, err := parseSteps([]string{
		`I open "/login"`,
		`I fill "Email" with "<email>"`,
		`I fill "Password" with "<password>"`,
		`I click "Login"`,
		`the URL contains "/generate"`,
		`I see "Dashboard"`,
	}, map[string]string{"email": "qa@example.com", "password": "test"})
	if err != nil {
		t.Fatal(err)
	}
	// nil policy: this checks the step runner against a local server, not the network guard.
	results, message := executeSteps(t.Context(), server.URL, steps, nil)
	if len(results) != len(steps) {
		t.Fatalf("got %d step results, want %d: %s", len(results), len(steps), message)
	}
	for _, result := range results {
		if result.Status != "PASS" {
			t.Fatalf("step %d (%s): %s: %s", result.Index, result.Text, result.Status, result.Message)
		}
	}
}

func TestExecuteStepsHandlesDropdownAndCheckbox(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /register", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<form onsubmit="event.preventDefault(); const ok = this.gender.value === 'f' && this.terms.checked && !this.newsletter.checked && document.getElementById('changed').textContent === 'yes'; this.replaceWith(ok ? 'Registered' : 'Rejected')">
			<label for="gender">Gender</label>
			<select id="gender" name="gender" onchange="document.getElementById('changed').textContent = 'yes'">
				<option value="">Choose</option><option value="m">Male</option><option value="f">Female</option>
			</select>
			<span id="changed">no</span>
			<label><input type="checkbox" name="terms" style="opacity:0"> I accept the terms</label>
			<label for="nl">Newsletter</label><input type="checkbox" id="nl" name="newsletter" checked>
			<button>Register</button>
		</form>`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	steps, err := parseSteps([]string{
		`I open "/register"`,
		`I select "<gender>" from "Gender dropdown"`,
		`I check "Terms"`,
		`I check "Terms"`, // already checked: must stay checked
		`I uncheck "Newsletter checkbox"`,
		`I click "Register button"`,
		`I see "Registered"`,
	}, map[string]string{"gender": "Female"})
	if err != nil {
		t.Fatal(err)
	}
	results, message := executeSteps(t.Context(), server.URL, steps, nil)
	if len(results) != len(steps) {
		t.Fatalf("got %d step results, want %d: %s", len(results), len(steps), message)
	}
	for _, result := range results {
		if result.Status != "PASS" {
			t.Fatalf("step %d (%s): %s: %s", result.Index, result.Text, result.Status, result.Message)
		}
	}
}

func TestExecuteStepsFailsOnMissingDropdownOption(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /form", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<select name="country"><option>Indonesia</option></select>`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	steps, err := parseSteps([]string{`I open "/form"`, `I select "Japan" from "Country"`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	results, _ := executeSteps(t.Context(), server.URL, steps, nil)
	if got := results[1].Status; got != "FAIL" {
		t.Fatalf("missing option status = %s (%s); want FAIL", got, results[1].Message)
	}
}
