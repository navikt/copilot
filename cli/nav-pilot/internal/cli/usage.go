package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
)

// defaultCopilotCLIURL is the naisdevice-only ingress for the copilot-cli
// gateway (see apps/copilot-cli). Overridable via the NAV_PILOT_COPILOT_CLI_URL
// environment variable for testing against a different environment (e.g.
// dev-gcp).
const defaultCopilotCLIURL = "https://copilot-cli.intern.nav.no"

// usageResponse mirrors copilot-api's UserMetricsSummary JSON shape
// (see apps/copilot-api/internal/bigquery/bigquery_stats.go), which is what copilot-cli's
// GET /api/v1/usage returns verbatim after proxying
// GET /api/v1/copilot/usage/user/{username}. Keep this in sync with that
// struct — copilot-api is the source of truth for the wire format.
type usageResponse struct {
	UserLogin           string       `json:"user_login"`
	TotalAcceptances    int64        `json:"total_acceptances"`
	TotalInteractions   int64        `json:"total_interactions"`
	TotalGenerations    int64        `json:"total_generations"`
	TotalLinesSuggested int64        `json:"total_lines_suggested"`
	TotalLinesAccepted  int64        `json:"total_lines_accepted"`
	TotalLinesDeleted   int64        `json:"total_lines_deleted"`
	ActiveDays          int64        `json:"active_days"`
	DaysInPeriod        int64        `json:"days_in_period"`
	DaysUsedAgent       int64        `json:"days_used_agent"`
	DaysUsedChat        int64        `json:"days_used_chat"`
	DaysUsedCLI         int64        `json:"days_used_cli"`
	DaysUsedCodeReview  int64        `json:"days_used_code_review"`
	ChatAgentRequests   int64        `json:"chat_agent_requests"`
	ChatAskRequests     int64        `json:"chat_ask_requests"`
	ChatEditRequests    int64        `json:"chat_edit_requests"`
	ChatPlanRequests    int64        `json:"chat_plan_requests"`
	ChatCustomRequests  int64        `json:"chat_custom_requests"`
	ChatModeDataKnown   bool         `json:"chat_mode_data_known"`
	CLITotalRequests    int64        `json:"cli_total_requests"`
	CLIPrompts          int64        `json:"cli_prompts"`
	CLISessions         int64        `json:"cli_sessions"`
	CLIPromptTokens     int64        `json:"cli_prompt_tokens"`
	CLIOutputTokens     int64        `json:"cli_output_tokens"`
	TopModels           []usageModel `json:"top_models"`
	Teams               []string     `json:"teams"`
}

// usageModel mirrors copilot-api's ModelInteractions.
type usageModel struct {
	Model        string `json:"model"`
	Interactions int64  `json:"interactions"`
}

// acceptanceRate returns the accepted-suggestion rate as a percentage,
// or 0 if there were no generations to accept.
func (u *usageResponse) acceptanceRate() float64 {
	if u.TotalGenerations == 0 {
		return 0
	}
	return float64(u.TotalAcceptances) / float64(u.TotalGenerations) * 100
}

// The one line for copilot-cli out of reach, in each command's language
// (#1300, #1199): naisdevice off.
var (
	errUnreachableNB = errors.New("fikk ikke kontakt med copilot-cli (er naisdevice på?)")
	errUnreachableEN = errors.New("could not reach copilot-cli (is naisdevice connected?)")
)

// unreachable reports whether err from an HTTP call means copilot-cli was not
// reached: a timeout, or a failed lookup or connection. A TLS or HTTP fault is
// not, and must not be reported as naisdevice being off.
func unreachable(err error) bool {
	var opErr *net.OpError
	var dnsErr *net.DNSError
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &opErr) || errors.As(err, &dnsErr) ||
		(errors.As(err, &netErr) && netErr.Timeout())
}

// copilotCLIURL resolves the copilot-cli endpoint. NAV_PILOT_COPILOT_CLI_URL
// overrides the default for testing against dev-gcp, but only with one of
// copilot-cli's own hosts over https, or a loopback URL for tests: nav-pilot
// sends the GitHub token there, and an env var a cloned repo's direnv or mise
// sets must not be able to send it to any other nav.no app.
func copilotCLIURL() string {
	if v := os.Getenv("NAV_PILOT_COPILOT_CLI_URL"); v != "" {
		if allowedCopilotCLIOverride(v) {
			return strings.TrimSuffix(v, "/")
		}
		warnIgnoredURL("NAV_PILOT_COPILOT_CLI_URL", "https://copilot-cli.intern.nav.no, https://copilot-cli.intern.dev.nav.no or http on a loopback address")
	}
	return defaultCopilotCLIURL
}

// allowedCopilotCLIOverride is allowedCopilotCLIURL narrowed to the hosts
// copilot-cli runs on.
func allowedCopilotCLIOverride(raw string) bool {
	if !allowedCopilotCLIURL(raw) {
		return false
	}
	u, _ := url.Parse(raw)
	switch u.Hostname() {
	case "copilot-cli.intern.nav.no", "copilot-cli.intern.dev.nav.no":
		return u.Scheme == "https"
	}
	return u.Scheme == "http"
}

// warnedURLs holds the variables warnIgnoredURL has warned about.
var warnedURLs sync.Map

// warnIgnoredURL says once per process that an URL override was ignored:
// startNudgePrep reads the URLs before the session, so the fetches that run
// during it have nothing left to say on the client's terminal.
func warnIgnoredURL(name, allowed string) {
	if _, done := warnedURLs.LoadOrStore(name, true); !done {
		fmt.Fprintf(os.Stderr, "%s %s ignored: only %s\n", yellow("⚠"), name, allowed)
	}
}

func allowedCopilotCLIURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	host := u.Hostname()
	switch u.Scheme {
	case "https":
		return host == "nav.no" || strings.HasSuffix(host, ".nav.no")
	case "http":
		return host == "127.0.0.1" || host == "localhost" || host == "::1"
	}
	return false
}

// cmdUsage fetches the developer's GitHub Copilot usage summary from
// copilot-cli and renders it to the terminal.
func cmdUsage(jsonOutput bool, tmuxFormat bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	token, err := gatewayToken(ctx)
	if err != nil {
		return err
	}

	usage, err := fetchUsage(ctx, copilotCLIURL(), token)
	if errors.Is(err, errUnreachableNB) {
		return err
	}
	if err != nil {
		return fmt.Errorf("kunne ikke hente bruksdata fra copilot-cli: %w", err)
	}

	if jsonOutput {
		data, err := json.MarshalIndent(usage, "", "  ")
		if err != nil {
			return fmt.Errorf("encoding usage: %w", err)
		}
		fmt.Println(string(data))
		return nil
	}

	if tmuxFormat {
		fmt.Println(formatUsageTmux(usage))
		return nil
	}

	fmt.Println(formatUsageTerminal(usage))
	return nil
}

type gatewayLoginError string

func (e gatewayLoginError) Error() string { return string(e) }

func gatewayToken(ctx context.Context) (string, error) {
	token, err := currentToken(ctx)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return "", gatewayLoginError("ikke logget inn: kjør 'nav-pilot auth login' først")
		}
		return "", fmt.Errorf("kunne ikke lese lagret token: %w", err)
	}
	if token.expired() {
		return "", gatewayLoginError(fmt.Sprintf("innloggingen utløp %s: kjør 'nav-pilot auth login' for å logge inn på nytt", token.ExpiresAt.Format("2006-01-02 15:04")))
	}
	return token.AccessToken, nil
}

func fetchUsage(ctx context.Context, baseURL, githubToken string) (*usageResponse, error) {
	var usage usageResponse
	if err := gatewayGET(ctx, baseURL, "/api/v1/usage", githubToken, &usage); err != nil {
		return nil, err
	}
	return &usage, nil
}

func gatewayGET(ctx context.Context, baseURL, path, githubToken string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(baseURL, "/")+path, nil)
	if err != nil {
		return fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+githubToken)

	client := *http.DefaultClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		if unreachable(err) {
			return errUnreachableNB
		}
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("kunne ikke lese svaret: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return usageHTTPError(resp.StatusCode, body)
	}

	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("kunne ikke tolke svaret: %w", err)
	}
	return nil
}

// cliErrorBody captures the error payloads nav-pilot can receive from a
// non-200 response: copilot-cli responds {"error":"..."}, while copilot-api
// (proxied through copilot-cli) uses RFC 7807 problem+json with a "detail"
// field (see apps/copilot-api/handlers.go respondError). Parsing both lets us
// surface the underlying reason regardless of which service produced it.
type cliErrorBody struct {
	Error   string `json:"error"`
	Message string `json:"message"`
	Detail  string `json:"detail"`
}

// detail returns the most specific human-readable reason present, or "".
func (e cliErrorBody) detail() string {
	switch {
	case e.Error != "":
		return e.Error
	case e.Message != "":
		return e.Message
	case e.Detail != "":
		return e.Detail
	default:
		return ""
	}
}

// usageHTTPError maps a non-200 response from copilot-cli into an actionable,
// user-facing Norwegian error. 401 is the common path (a locally-unexpired but
// server-rejected GitHub token), so it gets concrete recovery guidance rather
// than a raw status + JSON body dump.
func usageHTTPError(status int, body []byte) error {
	var parsed cliErrorBody
	_ = json.Unmarshal(body, &parsed)
	reason := parsed.detail()

	switch status {
	case http.StatusUnauthorized:
		return gatewayLoginError("ugyldig eller utløpt GitHub-token — kjør 'nav-pilot auth login' for å logge inn på nytt")
	case http.StatusForbidden:
		return fmt.Errorf("tilgang nektet: GitHub-brukeren din er trolig ikke medlem av navikt-organisasjonen")
	case http.StatusNotFound:
		return fmt.Errorf("ingen bruksdata er registrert ennå — dette er normalt første gang du bruker Copilot, prøv igjen senere")
	default:
		if reason != "" {
			return fmt.Errorf("uventet svar fra copilot-cli (status %d): %s", status, reason)
		}
		return fmt.Errorf("uventet svar fra copilot-cli (status %d)", status)
	}
}
