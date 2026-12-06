// Command setclass sets spec.dataCategory on allowlisted MCP server routes via the fleet v1 API.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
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
	"regexp"
	"slices"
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
	PublishedGeneration int        `json:"publishedGeneration"`
	Pending             *v1Pending `json:"pending"`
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

var errorCode = regexp.MustCompile(`^[a-z_]{1,40}$`)

type apiErrorEnvelope struct {
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
}

func main() {
	var (
		envName  string
		apply    bool
		tokenCmd string
	)

	fs := flag.NewFlagSet("setclass", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: setclass --env dev|prod [--apply] [--token-cmd <cmd>]\n\n")
		fmt.Fprintf(os.Stderr, "%s\n\nFlags:\n", fullSpecNotice)
		fs.PrintDefaults()
	}
	fs.StringVar(&envName, "env", "", "target environment: dev or prod (required)")
	fs.BoolVar(&apply, "apply", false, "apply changes (default: dry run)")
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
		client:  newHTTPClient(),
	}

	if err := run(ctx, cfg, os.Stdout); err != nil {
		os.Exit(1)
	}
}

func newHTTPClient() *http.Client {
	// HTTP/1.1 only: Go's HTTP/2 debug tracing can log header values, the bearer token included.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ForceAttemptHTTP2 = false
	transport.TLSClientConfig = &tls.Config{NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12}
	transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	return &http.Client{
		Transport: transport,
		Timeout:   httpTimeout,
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

		existing, err := extractDataCategory(held)
		if err != nil {
			fmt.Fprintf(out, "%s: error: %v\n", label, err)
			failedCount++
			continue
		}
		if existing != "" {
			note := ""
			if hasPending {
				note = ", pending approval in /fleet"
			}
			if existing != r.class {
				fmt.Fprintf(out, "%s: skip: already %s (wanted %s%s)\n", label, existing, r.class, note)
			} else {
				fmt.Fprintf(out, "%s: skip: already %s%s\n", label, existing, note)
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

		stored := putResp.Spec
		if putResp.Status.Pending != nil {
			stored = putResp.Status.Pending.Spec
		}
		storedSpec, _ := decodeSpecMap(stored)
		storedClass, _ := extractDataCategory(storedSpec)
		switch {
		case putResp.Team != r.team || putResp.Name != r.name || storedClass != r.class:
			fmt.Fprintf(out, "%s: error: unexpected PUT response\n", label)
			failedCount++
			continue
		case putResp.Status.Pending != nil && putResp.Status.Pending.Generation > 0:
			fmt.Fprintf(out, "%s: pending generation %d waits for approval in /fleet\n", label, putResp.Status.Pending.Generation)
		case putResp.Status.PublishedGeneration > 0:
			fmt.Fprintf(out, "%s: published\n", label)
		default:
			fmt.Fprintf(out, "%s: error: unexpected PUT response\n", label)
			failedCount++
			continue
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
		var env v1Envelope
		if json.Unmarshal(body, &env) == nil && slices.ContainsFunc(env.Results, func(r v1Result) bool { return r.State == "notFound" }) {
			return nil, true, nil
		}
		return nil, false, formatHTTPError(status, body)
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
	handle := sha256.Sum256([]byte(precondition))
	req.Header.Set("Idempotency-Key", fmt.Sprintf("klasse-3127-%s-%s-%s-%s-%x", cfg.env, r.team, r.name, r.class, handle[:8]))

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
	if json.Unmarshal(body, &env) == nil && env.Error != nil && errorCode.MatchString(env.Error.Code) {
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

func extractDataCategory(spec map[string]json.RawMessage) (string, error) {
	raw, ok := spec["dataCategory"]
	if !ok {
		return "", nil
	}
	var cat string
	if err := json.Unmarshal(raw, &cat); err != nil {
		return "", errors.New("dataCategory is not a string")
	}
	if cat != "" && !slices.Contains([]string{"Aapen", "Intern", "Fortrolig"}, cat) {
		return "", errors.New("unknown dataCategory in response")
	}
	return cat, nil
}
