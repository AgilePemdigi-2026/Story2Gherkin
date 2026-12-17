//go:build browser

package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestExecuteStepsReadsTextAcrossLoginRedirect(t *testing.T) {
	for _, target := range []string{"New Collection", "No test cases yet"} {
		t.Run(target, func(t *testing.T) {
			var submissions atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /login", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				io.WriteString(w, `<form method="post">
					<label for="email">Email address</label><input id="email" name="email">
					<label for="password">Password</label><input id="password" name="password" type="password">
					<button>Sign in</button></form>`)
			})
			mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
				submissions.Add(1)
				if r.FormValue("email") != "qa@example.com" || r.FormValue("password") != "test" {
					http.Error(w, "Invalid login", http.StatusUnauthorized)
					return
				}
				http.Redirect(w, r, "/console", http.StatusSeeOther)
			})
			mux.HandleFunc("GET /console", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				io.WriteString(w, `<button>New Collection</button><p>No test cases yet.</p>`)
			})
			server := httptest.NewServer(mux)
			defer server.Close()

			steps, err := parseSteps([]string{
				`I open "/login"`,
				`I fill "Email address" with "<email>"`,
				`I fill "Password" with "<password>"`,
				`I click "Sign in"`,
				`I see "` + target + `"`,
				`the URL contains "/console"`,
			}, map[string]string{"email": "qa@example.com", "password": "test"})
			if err != nil {
				t.Fatal(err)
			}
			results, message := executeSteps(t.Context(), server.URL, steps, nil)
			if len(results) != len(steps) || overallStatus(results) != "PASS" || submissions.Load() != 1 {
				t.Fatalf("login submissions = %d, steps = %+v (%s)", submissions.Load(), results, message)
			}
		})
	}
}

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

func TestExecuteStepsClicksIconButtonByAriaLabel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<button aria-label="Buka detail PDB" disabled
			onclick="history.pushState(null, '', '/indikator/pdb?tanggal=2026-09-30')"></button>
			<script>setTimeout(() => document.querySelector('button').disabled = false, 350)</script>`)
	}))
	defer server.Close()

	steps, err := parseSteps([]string{
		`I open "/"`,
		`I click "Buka detail PDB"`,
		`the URL contains "/indikator/pdb"`,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	results, message := executeSteps(t.Context(), server.URL, steps, nil)
	if len(results) != len(steps) || overallStatus(results) != "PASS" {
		t.Fatalf("icon button navigation: %+v (%s)", results, message)
	}
}

func TestExecuteStepsChoosesLoginSubmitAndReportsNavigation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<a href="/login">Sign in</a>
			<button hidden>Sign in</button>
			<form onsubmit="event.preventDefault(); history.pushState(null, '', '/dashboard?token=secret#access_token=hidden')">
				<input name="password" type="password"><button type="submit">Sign in →</button>
			</form>`)
	}))
	defer server.Close()
	steps, err := parseSteps([]string{
		`I open "/login"`,
		`I fill "Password" with "<password>"`,
		`I click "Sign in"`,
		`the URL contains "/dashboard"`,
	}, map[string]string{"password": "sensitive"})
	if err != nil {
		t.Fatal(err)
	}
	results, _ := executeSteps(t.Context(), server.URL, steps, nil)
	if overallStatus(results) != "PASS" || !strings.Contains(results[2].Message, "button") ||
		!strings.Contains(results[3].Message, "/dashboard") {
		t.Fatalf("login results: %+v", results)
	}
	for _, r := range results {
		for _, secret := range []string{"secret", "hidden", "sensitive"} {
			if strings.Contains(r.Message, secret) {
				t.Fatal("leaked sensitive data in diagnostics")
			}
		}
	}
}

func TestExecuteStepsRejectsAmbiguousClick(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<button>Save</button><button>Save</button>`)
	}))
	defer server.Close()
	steps, err := parseSteps([]string{`I open "/"`, `I click "Save"`, `I see "Saved"`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	results, msg := executeSteps(t.Context(), server.URL, steps, nil)
	if results[1].Status != "ERROR" || !strings.Contains(msg, "ambiguous") || results[2].Status != "SKIPPED" {
		t.Fatalf("ambiguous click: %+v", results)
	}
}

func TestExecuteStepsPressEnterInField(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<label for="name">Collection Name</label>
			<input id="name" onkeydown="if(event.key==='Enter') document.body.innerText='Saved '+this.value">
			<input name="Other">`)
	}))
	defer server.Close()
	steps, err := parseSteps([]string{`I open "/"`, `I fill "Collection Name" with "Checkout"`,
		`I fill "Other" with "x"`, `I press Enter in "Collection Name"`, `I see "Saved Checkout"`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	results, msg := executeSteps(t.Context(), server.URL, steps, nil)
	if overallStatus(results) != "PASS" {
		t.Fatalf("Enter: %+v (%s)", results, msg)
	}
}

func TestExecuteStepsRenamesCollectionWithHiddenCreateForm(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<div hidden><form><input aria-label="Collection Name" name="name"></form></div>
			<button onclick="editor.hidden = false; field.select()">Rename</button>
			<form id="editor" hidden onsubmit="event.preventDefault(); document.body.innerText = 'Saved ' + field.value">
				<input id="field" aria-label="Collection Name" name="name" value="Pengujian Toko Online">
			</form>`)
	}))
	defer server.Close()

	steps, err := parseSteps([]string{
		`I open "/"`,
		`I click "Rename"`,
		`I fill "Collection Name" with "Pengujian Website"`,
		`I press Enter in "Collection Name"`,
		`I see "Saved Pengujian Website"`,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	results, msg := executeSteps(t.Context(), server.URL, steps, nil)
	if overallStatus(results) != "PASS" {
		t.Fatalf("rename: %+v (%s)", results, msg)
	}
}
