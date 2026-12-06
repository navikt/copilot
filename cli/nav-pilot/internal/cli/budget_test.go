package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func TestBudgetOpensLink(t *testing.T) {
	isolatedRun(t)
	var opened string
	orig := openBrowserFn
	openBrowserFn = func(u string) error { opened = u; return nil }
	t.Cleanup(func() { openBrowserFn = orig })

	out, _ := captureRun(t, func() {
		if err := run([]string{"budget", "--open"}); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, budgetURL) || opened != budgetURL {
		t.Errorf("want link printed and opened, got opened=%q out=%q", opened, out)
	}
}

func TestBudgetPrintsLinkWithoutOpening(t *testing.T) {
	isolatedRun(t)
	keyring.MockInit()
	opened := false
	orig := openBrowserFn
	openBrowserFn = func(string) error { opened = true; return nil }
	t.Cleanup(func() { openBrowserFn = orig })

	out, _ := captureRun(t, func() {
		if err := run([]string{"budget"}); err != nil {
			t.Error(err)
		}
	})
	if strings.Count(out, "ukjent") != 4 || !strings.Contains(out, "kjør 'nav-pilot auth login'") || !strings.Contains(out, budgetURL) || opened {
		t.Errorf("want unknown numbers, login guidance and link without opening browser, got opened=%v out=%q", opened, out)
	}
}

func TestBudgetSummaryNumbers(t *testing.T) {
	isolatedRun(t)
	keyring.MockInit()
	if err := saveToken(storedToken{AccessToken: "budget-test"}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ name, response, want string }{
		{"known", `{"budgetAmount":300,"consumedAmount":42.5,"raisesLeft":0}`, "Budsjett: 300,00 USD\nBrukt: 42,50 USD\nIgjen: 257,50 USD\nPåfyll igjen denne måneden: 0"},
		{"null and zero", `{"budgetAmount":null,"consumedAmount":0,"raisesLeft":null}`, "Budsjett: ukjent\nBrukt: 0,00 USD\nIgjen: ukjent\nPåfyll igjen denne måneden: ukjent"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/budget" || r.Header.Get("Authorization") != "Bearer budget-test" {
					t.Error("budget was not requested with the stored token")
				}
				_, _ = io.WriteString(w, tt.response)
			}))
			defer srv.Close()
			t.Setenv("NAV_PILOT_COPILOT_CLI_URL", srv.URL)
			out, _ := captureRun(t, func() {
				if err := run([]string{"budget"}); err != nil {
					t.Error(err)
				}
			})
			if want := tt.want + "\n\n" + budgetURL + "\n"; out != want {
				t.Errorf("budget output = %q, want %q", out, want)
			}
		})
	}
}

func TestBudgetUnavailable(t *testing.T) {
	isolatedRun(t)
	keyring.MockInit()
	if err := saveToken(storedToken{AccessToken: "budget-test"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"budgetAmount":300,"consumedAmount":42.5,"raisesLeft":0}`)
	}))
	defer srv.Close()
	t.Setenv("NAV_PILOT_COPILOT_CLI_URL", srv.URL)
	for _, tt := range []struct{ state, reason string }{
		{"non-2xx", "kjør 'nav-pilot auth login'"},
		{"offline", "Fikk ikke kontakt med copilot-cli."},
	} {
		t.Run(tt.state, func(t *testing.T) {
			if tt.state == "offline" {
				srv.Close()
			}
			out, _ := captureRun(t, func() {
				if err := run([]string{"budget"}); err != nil {
					t.Error(err)
				}
			})
			if strings.Count(out, "ukjent") != 4 || strings.Contains(out, "USD") || !strings.Contains(out, tt.reason) || !strings.Contains(out, budgetURL) {
				t.Errorf("expected unknown values, %q and link, got %q", tt.reason, out)
			}
		})
	}
}

func TestBudgetSummaryDiscardsPartiallyDecodedNumbers(t *testing.T) {
	isolatedRun(t)
	keyring.MockInit()
	if err := saveToken(storedToken{AccessToken: "budget-test"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// The type error leaves all three pointers populated by the decoder.
		_, _ = io.WriteString(w, `{"budgetAmount":300,"consumedAmount":42.5,"raisesLeft":2,"raisesLeft":"invalid"}`)
	}))
	defer srv.Close()
	t.Setenv("NAV_PILOT_COPILOT_CLI_URL", srv.URL)
	out, _ := captureRun(t, func() {
		if err := run([]string{"budget"}); err != nil {
			t.Error(err)
		}
	})
	want := "Budsjett: ukjent\nBrukt: ukjent\nIgjen: ukjent\nPåfyll igjen denne måneden: ukjent\n"
	if !strings.HasPrefix(out, want) {
		t.Errorf("want all four numbers to be unknown, got %q", out)
	}
}

func TestBudgetLogUnavailable(t *testing.T) {
	isolatedRun(t)
	keyring.MockInit()
	if err := saveToken(storedToken{AccessToken: "budget-test"}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	for _, tt := range []struct{ name, body string }{
		{"decode error", `{"raises":[{"amountUsd":"invalid"}]}`},
		{"missing history", `{"raises":null}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			t.Setenv("NAV_PILOT_COPILOT_CLI_URL", srv.URL)
			out, _ := captureRun(t, func() {
				if err := cmdBudgetLog(now); err != nil {
					t.Error(err)
				}
			})
			if !strings.Contains(out, "Påfyllshistorikk: ukjent") || strings.Contains(out, "Ingen påfyll i 2026") {
				t.Errorf("want unknown history, got %q", out)
			}
		})
	}
}

func TestBudgetLogShowsOnlyThisYearWithoutFreeText(t *testing.T) {
	isolatedRun(t)
	keyring.MockInit()
	if err := saveToken(storedToken{AccessToken: "budget-test"}); err != nil {
		t.Fatal(err)
	}
	newYear := time.Date(time.Now().Year(), time.January, 1, 0, 0, 0, 0, time.Local)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/budget/raises" || r.Header.Get("Authorization") != "Bearer budget-test" {
			t.Error("history was not requested with the stored token")
		}
		fmt.Fprintf(w, `{"raises":[
			{"createdAt":%q,"amountUsd":150,"category":"feilsoking","status":"pending","freeText":"privat notat"},
			{"createdAt":%q,"amountUsd":600,"category":"koding","status":"applied"}
		]}`, newYear.UTC().Format(time.RFC3339), newYear.Add(-time.Second).UTC().Format(time.RFC3339))
	}))
	defer srv.Close()
	t.Setenv("NAV_PILOT_COPILOT_CLI_URL", srv.URL)
	out, _ := captureRun(t, func() {
		if err := run([]string{"budget", "log"}); err != nil {
			t.Error(err)
		}
	})
	for _, want := range []string{"Tidspunkt", "Beløp", "Kategori", "Status", newYear.Format("02.01.2006 15:04"), "+150 USD", "Feilsøking", "Venter"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	if strings.Contains(out, "privat notat") || strings.Contains(out, "+600 USD") {
		t.Errorf("history includes free text or last year's raise: %q", out)
	}
}
