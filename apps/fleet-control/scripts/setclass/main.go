// Command setclass sets spec.dataCategory on allowlisted MCP server routes via the fleet v1 API.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"time"
)

const (
	maxBodyBytes    = 1 << 20
	httpTimeout     = 15 * time.Second
	defaultTokenCmd = "az account get-access-token --scope <scope> --query accessToken -o tsv"
	fullSpecNotice  = "Note: fleet v1 cannot update dataCategory alone; it requires the full spec, so this tool reads the current spec and resubmits it with dataCategory added."
)

type routeSpec struct {
	team  string
	name  string
	class string
}

type envTarget struct {
	baseURL string
	v1Env   string
	scope   string
	routes  []routeSpec
}

var targets = map[string]envTarget{
	"dev": {
		baseURL: "https://min-copilot.intern.dev.nav.no",
		v1Env:   "dev-gcp",
		scope:   "api://dev-gcp.copilot.my-copilot/.default",
		routes: []routeSpec{
			{team: "aksel-studio", name: "studio", class: "Intern"},
			{team: "copilot", name: "onboarding", class: "Intern"},
			{team: "copilot", name: "team-catalog", class: "Intern"},
			{team: "copilot", name: "test", class: "Intern"},
			{team: "copilot", name: "kodeverk", class: "Aapen"},
		},
	},
	"prod": {
		baseURL: "https://min-copilot.intern.nav.no",
		v1Env:   "prod-gcp",
		scope:   "api://prod-gcp.copilot.my-copilot/.default",
		routes: []routeSpec{
			{team: "copilot", name: "dolly", class: "Intern"},
			{team: "copilot", name: "onboarding", class: "Intern"},
			{team: "copilot", name: "team-catalog", class: "Intern"},
			{team: "copilot", name: "kodeverk", class: "Aapen"},
		},
	},
}

type config struct {
	env     string
	baseURL string
	v1Env   string
	token   string
	routes  []routeSpec
	apply   bool
	approve bool
	client  *http.Client
}

type v1Envelope struct {
	Items    []v1Item   `json:"items"`
	Data     *v1Server  `json:"data,omitempty"`
	Results  []v1Result `json:"results"`
	Complete bool       `json:"complete"`
}

type v1Item struct {
	Environment string   `json:"environment"`
	Data        v1Server `json:"data"`
}

type v1Result struct {
	State string `json:"state"`
}

type v1Server struct {
	Team         string          `json:"team"`
	Name         string          `json:"name"`
	Spec         json.RawMessage `json:"spec"`
	Status       v1Status        `json:"status"`
	Precondition string          `json:"precondition"`
}

type v1Status struct {
	Pending *v1Pending `json:"pending"`
}

type v1Pending struct {
	Generation  int             `json:"generation"`
	ContentHash string          `json:"contentHash"`
	Spec        json.RawMessage `json:"spec"`
}

type putRequest struct {
	Environment  string                     `json:"environment"`
	Spec         map[string]json.RawMessage `json:"spec"`
	Precondition string                     `json:"precondition"`
}

type approveRequest struct {
	Action      string `json:"action"`
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	Generation  int    `json:"generation"`
	ContentHash string `json:"contentHash"`
}

type apiErrorEnvelope struct {
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
}

func main() {
	var (
		envName  string
		apply    bool
		approve  bool
		tokenCmd string
	)

	fs := flag.NewFlagSet("setclass", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: setclass --env dev|prod [--apply] [--approve] [--token-cmd <cmd>]\n\n")
		fmt.Fprintf(os.Stderr, "%s\n\nFlags:\n", fullSpecNotice)
		fs.PrintDefaults()
	}
	fs.StringVar(&envName, "env", "", "target environment: dev or prod (required)")
	fs.BoolVar(&apply, "apply", false, "apply changes (default: dry run)")
	fs.BoolVar(&approve, "approve", false, "approve pending generation after PUT (requires --apply; prod only)")
	fs.StringVar(&tokenCmd, "token-cmd", defaultTokenCmd, "command to fetch bearer token (<scope> is substituted)")

	if err := fs.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(2)
	}

	target, ok := targets[envName]
	if !ok {
		fmt.Fprintf(os.Stderr, "error: --env must be dev or prod\n")
		fs.Usage()
		os.Exit(2)
	}
	if approve && !apply {
		fmt.Fprintf(os.Stderr, "error: --approve requires --apply\n")
		os.Exit(2)
	}

	parsedBase, err := url.Parse(target.baseURL)
	if err != nil || parsedBase.Scheme != "https" || parsedBase.Host == "" {
		fmt.Fprintf(os.Stderr, "error: base URL must use https\n")
		os.Exit(1)
	}

	ctx := context.Background()
	token, err := fetchToken(ctx, tokenCmd, target.scope)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	cfg := config{
		env:     envName,
		baseURL: target.baseURL,
		v1Env:   target.v1Env,
		token:   token,
		routes:  target.routes,
		apply:   apply,
		approve: approve,
		client:  newHTTPClient(),
	}

	if err := run(ctx, cfg, os.Stdout); err != nil {
		os.Exit(1)
	}
}

func newHTTPClient() *http.Client {
	return &http.Client{
		Timeout: httpTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func fetchToken(ctx context.Context, cmdTemplate, scope string) (string, error) {
	expanded := strings.ReplaceAll(cmdTemplate, "<scope>", scope)
	args := strings.Fields(expanded)
	if len(args) == 0 {
		return "", errors.New("token-cmd is empty")
	}

	// #nosec G204 -- operator-supplied --token-cmd, executed directly without a shell
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("token command failed: %w", err)
	}
	token := strings.TrimSpace(stdout.String())
	if token == "" {
		return "", errors.New("token command returned empty token")
	}
	return token, nil
}

func run(ctx context.Context, cfg config, out io.Writer) error {
	if cfg.client == nil {
		cfg.client = newHTTPClient()
	}
	base := strings.TrimRight(cfg.baseURL, "/")

	fmt.Fprintf(out, "%s\n", fullSpecNotice)

	var setCount, skippedCount, missingCount, failedCount int

	for _, r := range cfg.routes {
		label := fmt.Sprintf("%s %s/%s", cfg.env, r.team, r.name)

		srv, missing, err := getServer(ctx, cfg.client, base, cfg.v1Env, cfg.token, r)
		if err != nil {
			fmt.Fprintf(out, "%s: error: %v\n", label, err)
			failedCount++
			continue
		}
		if missing {
			fmt.Fprintf(out, "%s: missing\n", label)
			missingCount++
			continue
		}

		heldRaw, hasPending := editableSpec(srv)
		held, err := decodeSpecMap(heldRaw)
		if err != nil {
			fmt.Fprintf(out, "%s: error: %v\n", label, err)
			failedCount++
			continue
		}

		if existing := extractDataCategory(held); existing != "" {
			if existing != r.class {
				fmt.Fprintf(out, "%s: skip: already %s (wanted %s)\n", label, existing, r.class)
			} else {
				fmt.Fprintf(out, "%s: skip: already %s\n", label, existing)
			}
			skippedCount++
			continue
		}

		if hasPending {
			fmt.Fprintf(out, "%s: dataCategory: (none) -> %s (has pending generation %d)\n", label, r.class, srv.Status.Pending.Generation)
		} else {
			fmt.Fprintf(out, "%s: dataCategory: (none) -> %s\n", label, r.class)
		}

		if !cfg.apply {
			continue
		}

		if srv.Precondition == "" {
			fmt.Fprintf(out, "%s: no edit handle (not owner team?)\n", label)
			failedCount++
			continue
		}

		updated := maps.Clone(held)
		rawClass, err := json.Marshal(r.class)
		if err != nil {
			fmt.Fprintf(out, "%s: error: %v\n", label, err)
			failedCount++
			continue
		}
		updated["dataCategory"] = rawClass

		putResp, err := putServer(ctx, cfg.client, base, cfg, r, updated, srv.Precondition)
		if err != nil {
			fmt.Fprintf(out, "%s: error: %v\n", label, err)
			failedCount++
			continue
		}

		if putResp.Status.Pending != nil && putResp.Status.Pending.Generation > 0 {
			pending := putResp.Status.Pending
			fmt.Fprintf(out, "%s: pending generation %d waits for approval in /fleet\n", label, pending.Generation)
			if cfg.approve {
				same, cmpErr := specsEqual(updated, pending.Spec)
				if cmpErr != nil || !same {
					fmt.Fprintf(out, "%s: not approved: spec differs\n", label)
					failedCount++
					continue
				}
				if appErr := approveServer(ctx, cfg.client, base, cfg.token, r, pending.Generation, pending.ContentHash); appErr != nil {
					fmt.Fprintf(out, "%s: approve failed: %v\n", label, appErr)
					failedCount++
					continue
				}
				fmt.Fprintf(out, "%s: approved\n", label)
			}
		} else {
			fmt.Fprintf(out, "%s: published\n", label)
		}
		setCount++
	}

	fmt.Fprintf(out, "summary: set=%d skipped=%d missing=%d failed=%d\n", setCount, skippedCount, missingCount, failedCount)
	if failedCount > 0 {
		return fmt.Errorf("%d route(s) failed", failedCount)
	}
	return nil
}

func getServer(ctx context.Context, client *http.Client, base, v1Env, token string, r routeSpec) (*v1Server, bool, error) {
	endpoint := fmt.Sprintf(
		"%s/api/fleet/v1/mcpservers/%s/%s?environment=%s",
		base,
		url.PathEscape(r.team),
		url.PathEscape(r.name),
		url.QueryEscape(v1Env),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	status, body, err := doRequest(client, req)
	if err != nil {
		return nil, false, err
	}
	if status == http.StatusNotFound {
		return nil, true, nil
	}
	if status != http.StatusOK {
		return nil, false, formatHTTPError(status, body)
	}

	var env v1Envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, false, errors.New("invalid JSON response")
	}
	if len(env.Items) == 0 {
		for _, res := range env.Results {
			if res.State == "notFound" {
				return nil, true, nil
			}
		}
		return nil, false, errors.New("no server data in response")
	}
	data := env.Items[0].Data
	return &data, false, nil
}

func putServer(
	ctx context.Context,
	client *http.Client,
	base string,
	cfg config,
	r routeSpec,
	spec map[string]json.RawMessage,
	precondition string,
) (*v1Server, error) {
	endpoint := fmt.Sprintf(
		"%s/api/fleet/v1/mcpservers/%s/%s",
		base,
		url.PathEscape(r.team),
		url.PathEscape(r.name),
	)
	payload, err := json.Marshal(putRequest{
		Environment:  cfg.v1Env,
		Spec:         spec,
		Precondition: precondition,
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", base)
	req.Header.Set("Idempotency-Key", fmt.Sprintf("klasse-3127-%s-%s-%s-%s", cfg.env, r.team, r.name, r.class))

	status, body, err := doRequest(client, req)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return nil, formatHTTPError(status, body)
	}

	var env v1Envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, errors.New("invalid JSON response")
	}
	if len(env.Items) > 0 {
		data := env.Items[0].Data
		return &data, nil
	}
	if env.Data != nil {
		return env.Data, nil
	}
	return nil, errors.New("no server data in PUT response")
}

func approveServer(
	ctx context.Context,
	client *http.Client,
	base, token string,
	r routeSpec,
	generation int,
	contentHash string,
) error {
	payload, err := json.Marshal(approveRequest{
		Action:      "approve",
		Namespace:   r.team,
		Name:        r.name,
		Generation:  generation,
		ContentHash: contentHash,
	})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/fleet", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", base)

	status, _, err := doRequest(client, req)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("HTTP %d", status)
	}
	return nil
}

func doRequest(client *http.Client, req *http.Request) (int, []byte, error) {
	// #nosec G704 -- URL is built from the fixed allowlist (or test server in unit tests)
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, errors.New("HTTP request failed")
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return resp.StatusCode, nil, fmt.Errorf("unexpected redirect: HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return resp.StatusCode, nil, errors.New("failed to read response body")
	}
	if len(body) > maxBodyBytes {
		return resp.StatusCode, nil, errors.New("response body exceeds 1 MiB")
	}
	return resp.StatusCode, body, nil
}

func formatHTTPError(status int, body []byte) error {
	var env apiErrorEnvelope
	if json.Unmarshal(body, &env) == nil && env.Error != nil && env.Error.Code != "" {
		return fmt.Errorf("HTTP %d (%s)", status, env.Error.Code)
	}
	return fmt.Errorf("HTTP %d", status)
}

func editableSpec(srv *v1Server) (json.RawMessage, bool) {
	if srv.Status.Pending != nil {
		trimmed := bytes.TrimSpace(srv.Status.Pending.Spec)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			return srv.Status.Pending.Spec, true
		}
	}
	return srv.Spec, srv.Status.Pending != nil
}

func decodeSpecMap(raw json.RawMessage) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return make(map[string]json.RawMessage), nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return nil, errors.New("spec is not a JSON object")
	}
	if m == nil {
		return make(map[string]json.RawMessage), nil
	}
	return m, nil
}

func extractDataCategory(spec map[string]json.RawMessage) string {
	raw, ok := spec["dataCategory"]
	if !ok {
		return ""
	}
	var cat string
	if err := json.Unmarshal(raw, &cat); err != nil {
		return ""
	}
	return cat
}

func specsEqual(expected map[string]json.RawMessage, gotRaw json.RawMessage) (bool, error) {
	trimmed := bytes.TrimSpace(gotRaw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false, nil
	}
	expBytes, err := json.Marshal(expected)
	if err != nil {
		return false, err
	}
	var expMap, gotMap map[string]any
	if err := json.Unmarshal(expBytes, &expMap); err != nil {
		return false, err
	}
	if err := json.Unmarshal(trimmed, &gotMap); err != nil {
		return false, err
	}
	return reflect.DeepEqual(expMap, gotMap), nil
}
