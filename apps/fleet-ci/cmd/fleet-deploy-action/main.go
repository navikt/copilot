// Command fleet-deploy-action is the one platform step in
// .github/workflows/fleet-deploy.yaml. It reads .nais/fleet/*.yaml as data,
// sends an ApplySet to fleet-ci and writes the job summary.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

func main() {
	d := deps{
		http:    newHTTPClient(http.DefaultTransport),
		timeout: postTimeout,
		sleep:   time.Sleep,
		now:     time.Now,
		mask:    func(t string) { fmt.Printf("::add-mask::%s\n", t) },
	}
	os.Exit(run(context.Background(), os.Getenv, d, os.Stdout))
}

// builtFrom is the navikt/copilot commit the binary was built from, set with -ldflags -X.
var builtFrom string

const workflowRefPrefix = "navikt/copilot/.github/workflows/fleet-deploy.yaml@"

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// newHTTPClient is the client for both credentialed requests.
func newHTTPClient(tr http.RoundTripper) *http.Client {
	return &http.Client{Transport: tr, Timeout: postTimeout + 5*time.Second, CheckRedirect: noRedirect}
}

// noRedirect stops both credentialed requests from following a redirect.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// run returns the exit code: 0 green, 1 red.
func run(ctx context.Context, getenv func(string) string, d deps, log io.Writer) int {
	v := view{dryRun: getenv("GITHUB_EVENT_NAME") == "pull_request", now: d.now(), sha: getenv("GITHUB_SHA")}
	s := decide(ctx, getenv, d, log, &v)
	write(getenv, log, s.b.String())
	if s.ok {
		return 0
	}
	return 1
}

func decide(ctx context.Context, getenv func(string) string, d deps, log io.Writer, v *view) summary {
	c, ok := clusters[getenv("FLEET_CLUSTER")]
	if !ok {
		return fail(*v, txtCluster, txtCluster.text)
	}
	if !c.open {
		return fail(*v, txtProdClosed, txtProdClosed.text)
	}
	v.cluster = c
	if !shaRe.MatchString(builtFrom) {
		return fail(*v, txtClient, txtClient.text)
	}
	reqURL, reqToken := getenv("ACTIONS_ID_TOKEN_REQUEST_URL"), getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN")
	if reqURL == "" || reqToken == "" {
		return fail(*v, txtPermissions, txtPermissions.text)
	}
	root := getenv("GITHUB_WORKSPACE")
	if root == "" || !filepath.IsAbs(root) {
		return fail(*v, txtInventory, txtInventory.text)
	}
	sha := getenv("GITHUB_SHA")
	if !shaRe.MatchString(sha) {
		return fail(*v, txtInventory, txtInventory.text)
	}
	err := checkHead(root, sha)
	var objects []object
	var ignored []string
	var decl *object
	if err == nil {
		objects, ignored, decl, err = readInventory(root, sha)
	}
	v.ignored = ignored
	v.decl = decl
	if err != nil {
		ie, _ := err.(*inventoryError)
		line := ""
		if ie != nil {
			line = code(ie.file) + ": " + ie.text // ie.text is fixed text
			if ie.other != "" {
				line += " " + code(ie.other)
			}
			line += "."
		}
		return fail(*v, txtInventory, txtInventory.text, line)
	}
	r, _ := apply(ctx, d, c, reqURL, reqToken, sha, objects, decl)
	if r.resp != nil {
		v.requestID = r.resp.requestID
		var st status
		_ = json.Unmarshal(r.resp.body, &st)
		reason := knownReason(r.resp.code, st.Reason)
		switch {
		case r.resp.code >= 200 && r.resp.code < 300:
			_, _ = fmt.Fprintf(log, "fleet: HTTP %d, X-Request-Id %q\n", r.resp.code, r.resp.requestID)
		case reason == "":
			_, _ = fmt.Fprintf(log, "fleet: HTTP %d, ukjent årsak, X-Request-Id %q\n", r.resp.code, r.resp.requestID)
		default:
			_, _ = fmt.Fprintf(log, "fleet: HTTP %d, reason %s, X-Request-Id %q\n", r.resp.code, reason, r.resp.requestID)
		}
	}
	if v.dryRun && r.resp != nil && hasDrift(r.resp.body) {
		_, _ = fmt.Fprintln(log, "fleet: contract breach: status.drift on pull_request, ignored")
	}
	return renderResult(*v, r, objects)
}

func write(getenv func(string) string, log io.Writer, md string) {
	p := getenv("GITHUB_STEP_SUMMARY")
	if p == "" {
		_, _ = io.WriteString(log, md) // #nosec G705 -- Markdown for the job summary, every dynamic string is sanitised
		return
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600) // #nosec G304 -- path from the runner
	if err != nil {
		_, _ = fmt.Fprintln(log, "fleet: could not write the job summary")
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = io.WriteString(f, md) // #nosec G705 -- as above
}
