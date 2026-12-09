package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestClusterTableCheckedFirst(t *testing.T) {
	for name, tc := range map[string]struct{ value, want string }{
		"missing": {"", txtCluster.text},
		"unknown": {"dev-fss", txtCluster.text},
		"case":    {"DEV-GCP", txtCluster.text},
		"prod":    {"prod-gcp", txtProdClosed.text},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, noFleet(t))
			out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), map[string]string{"FLEET_CLUSTER": tc.value})
			if out.code != 1 || len(f.tokens) != 0 || len(f.posts) != 0 {
				t.Fatalf("code %d, tokens %d, posts %d", out.code, len(f.tokens), len(f.posts))
			}
			mustContain(t, out.summary, tc.want)
		})
	}
}

func TestDevHostAndAudience(t *testing.T) {
	f := newFake(t, reply(201, results(res("MCPServer", "team-a", "x", "published", 3))))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if out.code != 0 {
		t.Fatalf("code %d\n%s", out.code, out.summary)
	}
	if f.tokens[0] != "https://fleet-deploy.ekstern.dev.nav.no" {
		t.Errorf("aud %q", f.tokens[0])
	}
	if h := f.posts[0].Host; h != "fleet-deploy.ekstern.dev.nav.no" || f.posts[0].URL.Path != applySetPath {
		t.Errorf("posted to %s%s", h, f.posts[0].URL.Path)
	}
	mustContain(t, out.summary, "Publisert, versjon 3")
	mustContain(t, out.summary, "https://ki-utvikling.ekstern.dev.nav.no/fleet")
}

func TestMissingIDTokenPermission(t *testing.T) {
	f := newFake(t, noFleet(t))
	out := f.run(t, workspace(t, nil), map[string]string{"ACTIONS_ID_TOKEN_REQUEST_URL": ""})
	if out.code != 1 || len(f.tokens) != 0 {
		t.Fatal(out)
	}
	mustContain(t, out.summary, "id-token: write")
}

func TestSymlinksAlongThePathFail(t *testing.T) {
	cases := map[string]func(root string){
		"file":   func(r string) { must(t, os.Symlink("/etc/passwd", filepath.Join(r, ".nais/fleet/x.yaml"))) },
		"readme": func(r string) { must(t, os.Symlink("/etc/passwd", filepath.Join(r, ".nais/fleet/README"))) },
		"fleet": func(r string) {
			must(t, os.RemoveAll(filepath.Join(r, ".nais/fleet")))
			must(t, os.Symlink("/", filepath.Join(r, ".nais/fleet")))
		},
		"nais": func(r string) {
			must(t, os.RemoveAll(filepath.Join(r, ".nais")))
			must(t, os.Symlink("..", filepath.Join(r, ".nais")))
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, noFleet(t))
			ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}, setup)
			out := f.run(t, ws, nil)
			if out.code != 1 || len(f.tokens) != 0 {
				t.Fatalf("code %d tokens %d", out.code, len(f.tokens))
			}
			mustContain(t, out.summary, "symbolsk lenke")
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestStrictFiles(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"dup top":    {obj("MCPServer", "team-a", "x") + "kind: AgentProfile\n", "samme nøkkel"},
		"dup nested": {"apiVersion: fleet.nav.no/v1alpha1\nkind: MCPServer\nmetadata:\n  namespace: a\n  name: x\n  name: y\n", "samme nøkkel"},
		"multi doc":  {obj("MCPServer", "team-a", "x") + "---\n" + obj("MCPServer", "team-a", "y"), "mer enn ett"},
		"empty":      {"", "tom"},
		"bad kind":   {obj("Secret", "team-a", "x"), "kind"},
		"typo key":   {obj("MCPServer", "team-a", "x") + "sepc:\n  y: 2\n", "andre felt øverst"},
		"status key": {obj("MCPServer", "team-a", "x") + "status: {}\n", "andre felt øverst"},
		"source key": {obj("MCPServer", "team-a", "x") + "source: {path: x}\n", "andre felt øverst"},
		"no name":    {"apiVersion: fleet.nav.no/v1alpha1\nkind: MCPServer\nmetadata:\n  namespace: a\n", "metadata.name"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, noFleet(t))
			out := f.run(t, workspace(t, map[string]string{"a.yaml": tc.body}), nil)
			if out.code != 1 || len(f.tokens) != 0 {
				t.Fatalf("code %d tokens %d", out.code, len(f.tokens))
			}
			mustContain(t, out.summary, tc.want)
		})
	}
}

func TestDuplicateIdentityFails(t *testing.T) {
	f := newFake(t, noFleet(t))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x"), "b.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if out.code != 1 || len(f.tokens) != 0 {
		t.Fatal(out)
	}
	mustContain(t, out.summary, "samme kind")
}

func TestYmlIgnoredAndShown(t *testing.T) {
	f := newFake(t, reply(200, results(res("MCPServer", "team-a", "x", "unchanged", 1))))
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x"), "b.yml": obj("MCPServer", "team-a", "y")})
	out := f.run(t, ws, nil)
	if out.code != 0 {
		t.Fatal(out.summary)
	}
	mustContain(t, out.summary, "Ignorerte filer i `.nais/fleet/`")
	mustContain(t, out.summary, "<code>b\\.yml</code>")
	mustNotContain(t, string(f.bodies[0]), `"y"`)
}

func TestBodySnapshotSortedNoHashNoMode(t *testing.T) {
	f := newFake(t, reply(200, results(res("AgentProfile", "team-a", "p", "unchanged", 1), res("MCPServer", "team-a", "x", "unchanged", 1))))
	ws := workspace(t, map[string]string{"z.yaml": obj("AgentProfile", "team-a", "p"), "a.yaml": obj("MCPServer", "team-a", "x")})
	if out := f.run(t, ws, nil); out.code != 0 {
		t.Fatal(out.summary)
	}
	want := `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","spec":{"repositoryID":42,"sha":"` + f.sha + `","objects":[` +
		`{"apiVersion":"fleet.nav.no/v1alpha1","kind":"AgentProfile","metadata":{"name":"p","namespace":"team-a"},"source":{"blob":"` + blob(t, ws, "z.yaml") + `","path":".nais/fleet/z.yaml"},"spec":{"x":1}},` +
		`{"apiVersion":"fleet.nav.no/v1alpha1","kind":"MCPServer","metadata":{"name":"x","namespace":"team-a"},"source":{"blob":"` + blob(t, ws, "a.yaml") + `","path":".nais/fleet/a.yaml"},"spec":{"x":1}}]}}`
	if got := string(f.bodies[0]); got != want {
		t.Errorf("body\n%s\nwant\n%s", got, want)
	}
	if q := f.posts[0].URL.RawQuery; q != "" {
		t.Errorf("query %q", q)
	}
}

func TestEmptyDirSendsEmptyArrayAndRenders422(t *testing.T) {
	f := newFake(t, reply(422, `{"kind":"Status","code":422,"reason":"Invalid","details":{"causes":[{"field":"spec.objects","reason":"Required","message":"x"}]}}`))
	out := f.run(t, workspace(t, nil), nil)
	if out.code != 1 || len(f.bodies) != 1 {
		t.Fatal(out)
	}
	mustContain(t, string(f.bodies[0]), `"objects":[]`)
	mustContain(t, out.summary, "Ugyldig innhold")
	mustContain(t, out.summary, "<code>spec\\.objects</code>: <code>Required</code>")
}

func TestExactlyOneResultPerIdentity(t *testing.T) {
	ws := func(t *testing.T) string {
		return workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x"), "b.yaml": obj("MCPServer", "team-a", "y")})
	}
	x, y := res("MCPServer", "team-a", "x", "published", 1), res("MCPServer", "team-a", "y", "published", 1)
	for name, body := range map[string]string{
		"missing":    results(x),
		"duplicate":  results(x, x, y),
		"unexpected": results(x, y, res("MCPServer", "team-b", "z", "published", 1)),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, reply(201, body))
			out := f.run(t, ws(t), nil)
			if out.code != 1 {
				t.Fatal(out.summary)
			}
			mustContain(t, out.summary, txtUnexpected.text)
		})
	}
}

func TestUnknown2xxIsRed(t *testing.T) {
	x := res("MCPServer", "team-a", "x", "published", 1)
	for name, tc := range map[string]struct {
		code int
		body string
	}{
		"empty object":   {200, `{}`},
		"not json":       {200, `ok`},
		"unknown result": {200, results(res("MCPServer", "team-a", "x", "deleted", 1))},
		"no generation":  {200, results(`{"kind":"MCPServer","namespace":"team-a","name":"x","result":"published"}`)},
		"202":            {202, results(x)},
		"unknown drift":  {201, `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","status":{"results":[` + x + `],"drift":[{"kind":"MCPServer","namespace":"team-a","name":"q","type":"Gone"}]}}`},
		"drift kind":     {201, `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","status":{"results":[` + x + `],"drift":[{"kind":"Secret","namespace":"team-a","name":"q","type":"Extra"}]}}`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, reply(tc.code, tc.body))
			out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
			if out.code != 1 {
				t.Fatal(out.summary)
			}
			mustContain(t, out.summary, txtUnexpected.text)
		})
	}
}

func TestLostResponseIsUnknownAndNotRetried(t *testing.T) {
	f := newFake(t, func(int, http.ResponseWriter, *http.Request) { time.Sleep(3 * time.Second) })
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if out.code != 1 || len(f.posts) != 1 {
		t.Fatalf("code %d posts %d", out.code, len(f.posts))
	}
	mustContain(t, out.summary, "Utfallet er ukjent")
}

func TestRetryOnce503WithFreshToken(t *testing.T) {
	f := newFake(t, reply(503, statusBody(503, "ServiceUnavailable"), "Retry-After", "2"))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if out.code != 1 || len(f.posts) != 2 {
		t.Fatalf("code %d posts %d", out.code, len(f.posts))
	}
	if f.jtis[0] == f.jtis[1] {
		t.Errorf("same jti on retry: %v", f.jtis)
	}
	if len(f.slept) != 1 || f.slept[0] != 2*time.Second {
		t.Errorf("slept %v", f.slept)
	}
	mustContain(t, out.summary, "Fleet er utilgjengelig eller satt på pause. Prøv igjen om 2 sekunder.")
}

func TestRetryThenSuccess(t *testing.T) {
	ok := reply(201, results(res("MCPServer", "team-a", "x", "published", 1)))
	f := newFake(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 0 {
			reply(503, statusBody(503, "ServiceUnavailable"))(n, w, r)
			return
		}
		ok(n, w, r)
	})
	if out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil); out.code != 0 {
		t.Fatal(out.summary)
	}
	if len(f.slept) != 1 || f.slept[0] != 5*time.Second {
		t.Errorf("missing Retry-After should wait 5 s, slept %v", f.slept)
	}
}

func TestRetryOnConnectionErrorBeforeSend(t *testing.T) {
	f := newFake(t, reply(201, results(res("MCPServer", "team-a", "x", "published", 1))))
	f.dialFail.Store(1)
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if out.code != 0 || len(f.tokens) != 2 || len(f.posts) != 1 {
		t.Fatalf("code %d tokens %d posts %d\n%s", out.code, len(f.tokens), len(f.posts), out.summary)
	}
}

func TestRetryAfterOver30NoRetry(t *testing.T) {
	f := newFake(t, reply(503, statusBody(503, "ServiceUnavailable"), "Retry-After", "31"))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if len(f.posts) != 1 || len(f.slept) != 0 {
		t.Fatalf("posts %d slept %v", len(f.posts), f.slept)
	}
	mustContain(t, out.summary, "Prøv igjen om 31 sekunder")
}

func TestRetryAfterParsing(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]int{
		"":                              5,
		"7":                             7,
		"garbage":                       5,
		"-3":                            5,
		"Tue, 08 Dec 2026 12:00:20 GMT": 20,
		"Tue, 08 Dec 2026 11:00:00 GMT": 0,
	} {
		if got := retryAfterSeconds(in, now); got != want {
			t.Errorf("%q: got %d want %d", in, got, want)
		}
	}
}

func Test429NoRetry(t *testing.T) {
	f := newFake(t, reply(429, statusBody(429, "TooManyRequests"), "Retry-After", "12"))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if out.code != 1 || len(f.posts) != 1 {
		t.Fatal(out)
	}
	mustContain(t, out.summary, "For mange forespørsler. Prøv igjen om 12 sekunder.")
}

func TestSanitize(t *testing.T) {
	for _, in := range []string{"a|b", "](http://x)", "<img src=x>", "a\r\nb", "x\u2028y", "www.evil.example", "`code`", "$x$", "a@b.no"} {
		out := sanitize(in)
		// Remove every escaped character; what is left must hold no active syntax.
		bare := regexp.MustCompile(`\\.`).ReplaceAllString(out, "")
		for _, bad := range []string{"<", "\r", "\n", "\u2028", "]", "(", "|", ":", "`", "$", "@", "."} {
			if strings.Contains(bare, bad) {
				t.Errorf("sanitize(%q) = %q leaves %q", in, out, bad)
			}
		}
	}
	long := sanitize(strings.Repeat("a", 1000))
	if !strings.HasSuffix(long, "…") || len([]rune(long)) != maxShown {
		t.Errorf("not capped: %d runes", len([]rune(long)))
	}
}

func TestHostileNamesRenderInert(t *testing.T) {
	name := "x|y](http://evil)<img>"
	f := newFake(t, reply(201, results(res("MCPServer", "team-a", name, "published", 1))))
	ws := workspace(t, map[string]string{"a.yaml": "apiVersion: fleet.nav.no/v1alpha1\nkind: MCPServer\nmetadata:\n  namespace: team-a\n  name: \"x|y](http://evil)<img>\"\n"})
	out := f.run(t, ws, nil)
	if out.code != 0 {
		t.Fatal(out.summary)
	}
	for _, bad := range []string{"x|y", "](http", "<img", "http://evil"} {
		mustNotContain(t, out.summary, bad)
	}
}

func TestNoServerProseRendered(t *testing.T) {
	f := newFake(t, reply(422, `{"kind":"Status","code":422,"reason":"Invalid","message":"SECRET-1","details":{"causes":[{"field":"spec.objects[0].metadata.name","reason":"FieldValueInvalid","message":"SECRET-2"},{"field":"spec.live.token","reason":"X","message":"SECRET-3"}]}}`))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	for _, s := range []string{"SECRET-1", "SECRET-2", "SECRET-3", "spec\\.live"} {
		mustNotContain(t, out.summary+out.log, s)
	}
	mustContain(t, out.summary, "et felt: ugyldig verdi")
	mustContain(t, out.summary, "<code>spec\\.objects\\[0\\]\\.metadata\\.name</code>")

	g := newFake(t, reply(201, `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","status":{"results":[{"kind":"MCPServer","namespace":"team-a","name":"x","result":"published","generation":1,"contentHash":"SECRET-4","extra":"SECRET-5"}],"drift":[{"kind":"MCPServer","namespace":"team-a","name":"q","type":"Changed","liveGeneration":4,"liveContentHash":"SECRET-6"}]}}`))
	out = g.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if out.code != 0 {
		t.Fatal(out.summary)
	}
	for _, s := range []string{"SECRET-4", "SECRET-5", "SECRET-6"} {
		mustNotContain(t, out.summary+out.log, s)
	}
	mustContain(t, out.summary, "Fleet kjører en annen versjon enn Git")
}

func TestTokenMaskedNeverPrinted(t *testing.T) {
	f := newFake(t, reply(401, statusBody(401, "Unauthorized")))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if len(f.masked) != 1 {
		t.Fatalf("masked %d", len(f.masked))
	}
	mustNotContain(t, out.summary+out.log, f.masked[0])
	mustNotContain(t, out.summary+out.log, "req-token")
}

func TestErrorTexts(t *testing.T) {
	for name, tc := range map[string]struct {
		code         int
		reason, want string
	}{
		"forbidden":   {403, "Forbidden", "Hendelsen eller branchen er ikke tillatt"},
		"workflow":    {403, "WorkflowNotAllowed", "Kjør hele workflowen på nytt (ikke bare feilede jobber)"},
		"413":         {413, "RequestEntityTooLarge", "Forespørselen (ApplySet) er over 256 KiB"},
		"404":         {404, "NotFound", "Fant ingen repo-tilgang"},
		"stale":       {409, "StaleRun", "Kjør workflowen fra siste commit på `main`"},
		"op conflict": {409, "OperationConflict", "Kjør workflowen fra siste commit på `main`"},
		"conflict":    {409, "Conflict", "endret i /fleet utenfor Git"},
		"bound":       {409, "RepositoryAlreadyBound", "allerede koblet til en annen repo-tilgang"},
		"other 409":   {409, "X", txtOther.text},
		"decl miss":   {403, "DeclarationMissing", "#feil-403-erklaering"},
		"decl wrong":  {403, "DeclarationMismatch", "peker ikke på en godkjent repo-tilgang"},
		"branch":      {403, "BranchNotProtected", "#feil-403-branch"},
		"namespace":   {403, "NamespaceMismatch", "#feil-403-namespace"},
		"other 403":   {403, "X", txtOther.text},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, reply(tc.code, statusBody(tc.code, tc.reason)))
			out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
			if out.code != 1 {
				t.Fatal(out.summary)
			}
			mustContain(t, out.summary, tc.want)
			mustNotContain(t, out.summary, "server prose")
			if tc.code == 409 && tc.reason != "StaleRun" && tc.reason != "OperationConflict" {
				mustNotContain(t, out.summary, "siste commit")
			}
		})
	}
	f := newFake(t, reply(403, statusBody(403, "Forbidden")))
	if out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil); strings.Contains(out.summary, "ikke godkjent") {
		t.Error("Forbidden shows the WorkflowNotAllowed text")
	}
}

func TestPullRequestIgnoresDrift(t *testing.T) {
	body := `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","status":{"results":[` + preview("x", "awaitingApproval", "") + `],"drift":[{"kind":"MCPServer","namespace":"team-a","name":"q","type":"Extra"}]}}`
	f := newFake(t, reply(200, body))
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x"), "old.yml": "x"})
	out := f.run(t, ws, map[string]string{"GITHUB_EVENT_NAME": "pull_request"})
	if out.code != 0 {
		t.Fatal(out.summary)
	}
	mustContain(t, out.summary, "Fleet: prøvekjøring")
	mustNotContain(t, out.summary, "Sletteforslag")
	mustContain(t, out.summary, "Ignorerte filer")
	mustContain(t, out.summary, "Blir ikke publisert ennå")
	mustNotContain(t, out.summary, "en annen på")
	mustContain(t, out.log, "contract breach")
}

func TestApplyShowsDeletionProposalBesideIgnored(t *testing.T) {
	body := `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","status":{"results":[` + res("MCPServer", "team-a", "x", "awaitingApproval", 1) + `],"drift":[{"kind":"MCPServer","namespace":"team-a","name":"old","type":"Extra"}]}}`
	f := newFake(t, reply(201, body))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x"), "old.yml": "x"}), nil)
	if out.code != 0 {
		t.Fatal(out.summary)
	}
	mustContain(t, out.summary, "Sletteforslag opprettet")
	mustContain(t, out.summary, "Ignorerte filer")
	mustContain(t, out.summary, "Venter på godkjenning. Se https://")
	mustNotContain(t, out.summary, "en annen på")
}

func TestReplayedBanner(t *testing.T) {
	f := newFake(t, reply(200, `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","status":{"replayed":true,"results":[`+res("MCPServer", "team-a", "x", "published", 2)+`]}}`))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	mustContain(t, out.summary, "Lagret resultat fra en tidligere kjøring")
}

func TestEveryErrorCodeIsRed(t *testing.T) {
	for _, c := range []int{400, 401, 403, 404, 409, 413, 415, 422, 429, 500, 503} {
		f := newFake(t, reply(c, statusBody(c, "X"), "Retry-After", "0"))
		if out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil); out.code != 1 {
			t.Errorf("HTTP %d gave exit %d", c, out.code)
		}
	}
	f := newFake(t, reply(400, "not a status"))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	mustContain(t, out.summary, txtUnexpected.text)
}

func TestDeclarationSentSeparatelyNeverAsObject(t *testing.T) {
	f := newFake(t, reply(200, results(res("MCPServer", "team-a", "x", "unchanged", 1))))
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x"), declFile: obj("RepositoryBinding", "team-a", "repo")})
	out := f.run(t, ws, nil)
	if out.code != 0 {
		t.Fatal(out.summary)
	}
	var body struct {
		Spec struct {
			Objects     []map[string]any `json:"objects"`
			Declaration map[string]any   `json:"declaration"`
		} `json:"spec"`
	}
	must(t, json.Unmarshal(f.bodies[0], &body))
	for _, o := range body.Spec.Objects {
		if o["kind"] == "RepositoryBinding" {
			t.Error("RepositoryBinding sent as an object")
		}
	}
	if body.Spec.Declaration["kind"] != "RepositoryBinding" || body.Spec.Declaration["spec"] != nil {
		t.Errorf("declaration %v", body.Spec.Declaration)
	}
	mustContain(t, out.summary, "Erklæring: <code>team-a</code>/<code>repo</code>")
	mustNotContain(t, out.summary, "Ignorerte")
}

func TestRepositoryBindingOnlyInDeclarationFile(t *testing.T) {
	f := newFake(t, noFleet(t))
	out := f.run(t, workspace(t, map[string]string{"b.yaml": obj("RepositoryBinding", "team-a", "repo")}), nil)
	if out.code != 1 || len(f.tokens) != 0 {
		t.Fatal(out.summary)
	}
}

func TestLimitsBeforeToken(t *testing.T) {
	big := obj("MCPServer", "team-a", "x") + "  blob: " + strings.Repeat("a", 64<<10) + "\n"
	many := map[string]string{}
	for i := 0; i < 51; i++ {
		many[fmt.Sprintf("f%02d.yaml", i)] = "x"
	}
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"file over 64 KiB": {map[string]string{"a.yaml": big}, "over 64 KiB"},
		"over 50 files":    {many, "flere enn 50 objektfiler"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, noFleet(t))
			out := f.run(t, workspace(t, tc.files), nil)
			if out.code != 1 || len(f.tokens) != 0 {
				t.Fatalf("code %d tokens %d", out.code, len(f.tokens))
			}
			mustContain(t, out.summary, tc.want)
		})
	}
}

func TestBodyOver256KiBIsRedWithoutPost(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < 5; i++ {
		n := fmt.Sprintf("s%d", i)
		files[n+".yaml"] = obj("MCPServer", "team-a", n) + "  blob: " + strings.Repeat("a", 60<<10) + "\n"
	}
	f := newFake(t, noFleet(t))
	out := f.run(t, workspace(t, files), nil)
	if out.code != 1 || len(f.posts) != 0 || len(f.tokens) != 0 {
		t.Fatalf("code %d posts %d tokens %d", out.code, len(f.posts), len(f.tokens))
	}
	mustContain(t, out.summary, "Forespørselen (ApplySet) er over 256 KiB")
}

func TestReadsCommittedBlobsNotWorkingTree(t *testing.T) {
	f := newFake(t, reply(200, results(res("MCPServer", "team-a", "x", "unchanged", 1))))
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}, func(r string) {
		must(t, os.WriteFile(filepath.Join(r, ".gitattributes"), []byte("*.yaml text eol=crlf filter=x\n"), 0o600))
	})
	// What a filter or attribute could leave in the working tree.
	must(t, os.WriteFile(filepath.Join(ws, ".nais/fleet/a.yaml"), []byte(obj("MCPServer", "team-a", "y")), 0o600))
	must(t, os.WriteFile(filepath.Join(ws, ".nais/fleet/b.yaml"), []byte(obj("MCPServer", "team-a", "z")), 0o600))
	out := f.run(t, ws, nil)
	if out.code != 0 {
		t.Fatal(out.summary)
	}
	mustContain(t, string(f.bodies[0]), `"name":"x"`)
	mustNotContain(t, string(f.bodies[0]), `"name":"y"`)
	mustNotContain(t, string(f.bodies[0]), `"name":"z"`)
}

func TestCheckoutMustBeGitHubSHA(t *testing.T) {
	f := newFake(t, noFleet(t))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), map[string]string{"GITHUB_SHA": strings.Repeat("a", 40)})
	if out.code != 1 || len(f.tokens) != 0 {
		t.Fatalf("code %d tokens %d", out.code, len(f.tokens))
	}
	mustContain(t, out.summary, "checkout er ikke commiten")
}

func TestTokenSHAMustMatchCheckout(t *testing.T) {
	f := newFake(t, noFleet(t))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), map[string]string{"TOKEN_SHA": strings.Repeat("b", 40)})
	if out.code != 1 || len(f.posts) != 0 {
		t.Fatalf("code %d posts %d", out.code, len(f.posts))
	}
}

func TestRedirectsNotFollowed(t *testing.T) {
	f := newFake(t, func(_ int, w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://other.test/x", http.StatusTemporaryRedirect)
	})
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if out.code != 1 || len(f.posts) != 1 {
		t.Fatalf("code %d posts %d", out.code, len(f.posts))
	}
	g := newFake(t, noFleet(t))
	g.tokRedir = true
	out = g.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if out.code != 1 || len(g.tokens) != 1 {
		t.Fatalf("token redirect: code %d token requests %d", out.code, len(g.tokens))
	}
}

func TestAliasesAndMetadataRefused(t *testing.T) {
	head := "apiVersion: fleet.nav.no/v1alpha1\nkind: MCPServer\n"
	for name, tc := range map[string]struct{ body, want string }{
		"anchor+alias": {head + "metadata:\n  namespace: a\n  name: x\nspec:\n  a: &a [1, 2]\n  b: *a\n", "anker"},
		"merge key":    {head + "metadata:\n  namespace: a\n  name: x\nspec:\n  base: {k: 1}\n  <<: {k: 2}\n", "anker"},
		"laughs":       {head + "metadata:\n  namespace: a\n  name: x\nspec:\n  a: &a [x,x,x,x,x,x,x,x,x]\n  b: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a]\n  c: [*b,*b,*b,*b,*b,*b,*b,*b,*b]\n", "anker"},
		"int name":     {head + "metadata:\n  namespace: a\n  name: 123\n", "tekst"},
		"bool ns":      {head + "metadata:\n  namespace: true\n  name: x\n", "tekst"},
		"extra meta":   {head + "metadata:\n  namespace: a\n  name: x\n  uid: abc\n", "andre felt i metadata"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, noFleet(t))
			out := f.run(t, workspace(t, map[string]string{"a.yaml": tc.body}), nil)
			if out.code != 1 || len(f.tokens) != 0 {
				t.Fatalf("code %d tokens %d\n%s", out.code, len(f.tokens), out.summary)
			}
			mustContain(t, out.summary, tc.want)
		})
	}
}

func TestDirectoryNamedYamlFails(t *testing.T) {
	f := newFake(t, noFleet(t))
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}, func(r string) {
		must(t, os.MkdirAll(filepath.Join(r, ".nais/fleet/b.yaml"), 0o750))
		must(t, os.WriteFile(filepath.Join(r, ".nais/fleet/b.yaml/inner"), []byte("x"), 0o600))
	})
	out := f.run(t, ws, nil)
	if out.code != 1 || len(f.tokens) != 0 {
		t.Fatalf("code %d tokens %d", out.code, len(f.tokens))
	}
	mustContain(t, out.summary, "ikke en vanlig fil")
}

func TestDuplicateFilenamesRenderInert(t *testing.T) {
	f := newFake(t, noFleet(t))
	out := f.run(t, workspace(t, map[string]string{"a[x](http:evil).yaml": obj("MCPServer", "team-a", "x"), "b.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if out.code != 1 {
		t.Fatal(out.summary)
	}
	mustContain(t, out.summary, "samme kind")
	mustNotContain(t, out.summary, "](http")
	mustNotContain(t, out.summary, "[x]")
}

func TestIdentityKeysDoNotCollideOnSlash(t *testing.T) {
	f := newFake(t, reply(200, results(res("MCPServer", "a/b", "c", "unchanged", 1), res("MCPServer", "a", "b/c", "unchanged", 1))))
	out := f.run(t, workspace(t, map[string]string{"p.yaml": obj("MCPServer", "a/b", "c"), "q.yaml": obj("MCPServer", "a", "b/c")}), nil)
	if out.code != 0 {
		t.Fatal(out.summary)
	}
}

// blob is the blob sha git ls-tree reports for a file at HEAD.
func blob(t *testing.T, ws, name string) string {
	t.Helper()
	out, err := testGit(ws, "rev-parse", "HEAD:.nais/fleet/"+name)
	if err != nil {
		t.Fatal(out)
	}
	return strings.TrimSpace(out)
}

func TestDeclarationCarriesSource(t *testing.T) {
	f := newFake(t, reply(200, results(res("MCPServer", "team-a", "x", "unchanged", 1))))
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x"), declFile: obj("RepositoryBinding", "team-a", "repo")})
	if out := f.run(t, ws, nil); out.code != 0 {
		t.Fatal(out.summary)
	}
	mustContain(t, string(f.bodies[0]), `"declaration":{"apiVersion":"fleet.nav.no/v1alpha1","kind":"RepositoryBinding","metadata":{"name":"repo","namespace":"team-a"},"source":{"blob":"`+blob(t, ws, declFile)+`","path":".nais/fleet/`+declFile+`"}}`)
}

func TestMergeValueAllowed(t *testing.T) {
	f := newFake(t, reply(200, results(res("MCPServer", "team-a", "x", "unchanged", 1))))
	out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x") + "  operator: <<\n"}), nil)
	if out.code != 0 {
		t.Fatal(out.summary)
	}
	mustContain(t, string(f.bodies[0]), `"operator":"\u003c\u003c"`)
}

func TestNonUTF8FileNameFails(t *testing.T) {
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")})
	oid, err := testGit(ws, "rev-parse", "HEAD:.nais/fleet/a.yaml")
	if err != nil {
		t.Fatal(oid)
	}
	for _, args := range [][]string{
		{"update-index", "--add", "--cacheinfo", "100644," + strings.TrimSpace(oid) + ",.nais/fleet/b\xff.yaml"},
		{"commit", "-q", "-m", "y"},
	} {
		if out, err := testGit(ws, args...); err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	f := newFake(t, noFleet(t))
	out := f.run(t, ws, nil)
	if out.code != 1 || len(f.tokens) != 0 {
		t.Fatalf("code %d tokens %d\n%s", out.code, len(f.tokens), out.summary)
	}
	mustContain(t, out.summary, "UTF-8")
}

// The core's validation-only dry-run answer, from the fixture fleet-control's handler test also asserts.
func TestValidationOnlyDryRun(t *testing.T) {
	body, err := os.ReadFile("../../../fleet-control/internal/api/testdata/applyset-validated.json")
	if err != nil {
		t.Fatal(err)
	}
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")})
	out := newFake(t, reply(200, string(body))).run(t, ws, map[string]string{"GITHUB_EVENT_NAME": "pull_request"})
	if out.code != 0 {
		t.Fatal(out.summary)
	}
	mustContain(t, out.summary, "Sjekket, ingen endring publisert")
	// The same answer on a push is not a result.
	out = newFake(t, reply(200, string(body))).run(t, ws, nil)
	if out.code == 0 {
		t.Fatal("a push run accepted a validation-only answer")
	}
}

// A dry-run preview lists each object without a generation; an apply result without one is refused.
func TestDryRunResultsWithoutGeneration(t *testing.T) {
	body := `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","status":{"results":[{"kind":"MCPServer","namespace":"team-a","name":"x","result":"published","contentHash":"h"}]}}`
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")})
	out := newFake(t, reply(200, body)).run(t, ws, map[string]string{"GITHUB_EVENT_NAME": "pull_request"})
	if out.code != 0 {
		t.Fatal(out.summary)
	}
	mustContain(t, out.summary, "Blir publisert")
	if out = newFake(t, reply(201, body)).run(t, ws, nil); out.code == 0 {
		t.Fatal("an apply result without a generation was accepted")
	}
}

// The core's preview against a verified binding, from the fixture fleet-control's TestRealPostgresApplySetPreview
// also asserts. A refused object fails the check.
func TestDryRunPreview(t *testing.T) {
	body, err := os.ReadFile("../../../fleet-control/internal/api/testdata/applyset-preview.json")
	if err != nil {
		t.Fatal(err)
	}
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "svc")})
	pr := map[string]string{"GITHUB_EVENT_NAME": "pull_request"}
	out := newFake(t, reply(200, string(body))).run(t, ws, pr)
	if out.code != 0 {
		t.Fatal(out.summary)
	}
	mustContain(t, out.summary, "Venter på godkjenning fra team copilot")
	mustNotContain(t, out.summary, "sha256")
	// #3818: approvals is not echoed, the text is fixed and the run stays green.
	odd := strings.Replace(string(body), `"Operator"`, `"SENTINEL-9"`, 1)
	if out = newFake(t, reply(200, odd)).run(t, ws, pr); out.code != 0 {
		t.Fatal(out.summary)
	}
	mustContain(t, out.summary, "Etter merge: Venter på godkjenning |")
	mustNotContain(t, out.summary, "SENTINEL")
	same := strings.Replace(string(body), `"result":"awaitingApproval"`, `"result":"unchanged"`, 1)
	out = newFake(t, reply(200, same)).run(t, ws, pr)
	mustContain(t, out.summary, "Ingen endring")
	mustNotContain(t, out.summary, "team copilot")
	plain := strings.Replace(string(body), `"requiresApproval":true`, `"requiresApproval":false`, 1)
	out = newFake(t, reply(200, plain)).run(t, ws, pr)
	// requiresApproval is the only source of an approval text on pull_request.
	mustContain(t, out.summary, "Blir ikke publisert ennå")
	mustNotContain(t, out.summary, "godkjenning")
	refused := `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","status":{"results":[],"causes":[{"field":"spec.objects[0]","reason":"ContentBlocked"}]}}`
	if out = newFake(t, reply(200, refused)).run(t, ws, pr); out.code == 0 {
		t.Fatal("a refused object passed the dry run")
	}
	mustContain(t, out.summary, "Innholdet er blokkert")
	mustNotContain(t, out.summary, "| Kind |")
	sentinel := `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","status":{"replayed":true,"results":[],"causes":[{"field":"spec.objects[0]","reason":"SENTINEL-7"}]}}`
	out = newFake(t, reply(200, sentinel)).run(t, ws, pr)
	mustContain(t, out.summary, "Blir avvist")
	mustNotContain(t, out.summary, "SENTINEL")
	mustNotContain(t, out.summary, "Lagret resultat")
}

func TestBuiltFromMustBeSHA(t *testing.T) {
	for name, v := range map[string]string{"empty": "", "not hex": strings.Repeat("g", 40), "short": "abc"} {
		t.Run(name, func(t *testing.T) {
			old := builtFrom
			builtFrom = v
			t.Cleanup(func() { builtFrom = old })
			f := newFake(t, noFleet(t))
			f.wfSHA = v
			out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
			if out.code != 1 || len(f.tokens) != 0 || len(f.posts) != 0 {
				t.Fatalf("code %d tokens %d posts %d", out.code, len(f.tokens), len(f.posts))
			}
			mustContain(t, out.summary, txtClient.text)
		})
	}
}

func TestTokenWorkflowMustMatchBuild(t *testing.T) {
	for name, tc := range map[string]struct{ sha, ref string }{
		"sha":          {sha: strings.Repeat("d", 40)},
		"ref":          {ref: "navikt/other/.github/workflows/fleet-deploy.yaml@refs/tags/v1"},
		"ref workflow": {ref: "navikt/copilot/.github/workflows/evil.yaml@refs/tags/v1"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, noFleet(t))
			f.wfSHA, f.wfRef = tc.sha, tc.ref
			out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
			if out.code != 1 || len(f.tokens) != 1 || len(f.posts) != 0 {
				t.Fatalf("code %d tokens %d posts %d", out.code, len(f.tokens), len(f.posts))
			}
			mustContain(t, out.summary, txtClient.text)
		})
	}
}

// The core's 50 is on objects: the declaration and ignored files do not count against it.
func TestFiftyObjectsPlusDeclarationAndIgnored(t *testing.T) {
	files := map[string]string{declFile: obj("RepositoryBinding", "team-a", "repo"), "README": "x", "a.yml": "x"}
	var rs []string
	for i := 0; i < 50; i++ {
		n := fmt.Sprintf("s%02d", i)
		files[n+".yaml"] = obj("MCPServer", "team-a", n)
		rs = append(rs, res("MCPServer", "team-a", n, "unchanged", 1))
	}
	f := newFake(t, reply(200, results(rs...)))
	if out := f.run(t, workspace(t, files), nil); out.code != 0 || len(f.bodies) != 1 {
		t.Fatal(out.summary)
	}
}

// The declaration's spec is not sent (the core does not read it), but the summary says so.
func TestDeclarationSpecDroppedIsShown(t *testing.T) {
	for name, tc := range map[string]struct {
		decl string
		warn bool
	}{
		"with spec":    {obj("RepositoryBinding", "team-a", "repo"), true},
		"without spec": {"apiVersion: fleet.nav.no/v1alpha1\nkind: RepositoryBinding\nmetadata:\n  namespace: team-a\n  name: repo\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, reply(200, results(res("MCPServer", "team-a", "x", "unchanged", 1))))
			out := f.run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x"), declFile: tc.decl}), nil)
			if out.code != 0 || strings.Contains(out.summary, "blir ikke sendt") != tc.warn {
				t.Fatal(out.summary)
			}
		})
	}
}

func preview(name, result, extra string) string {
	return `{"kind":"MCPServer","namespace":"team-a","name":"` + name + `","result":"` + result + `","contentHash":"v1:sha256:aa"` + extra + `}`
}

// 409 Conflict causes get the same fixed recovery texts as the preview, never the English code.
func Test409CausesUseCauseTexts(t *testing.T) {
	body := `{"apiVersion":"v1","kind":"Status","code":409,"reason":"Conflict","details":{"causes":[{"field":"spec.objects[0]","reason":"ChangedOutsideGit"},{"field":"spec.objects[1]","reason":"ExistsOutsideGit"},{"field":"spec.objects[2]","reason":"PersonDraftPending"}]}}`
	out := newFake(t, reply(409, body)).run(t, workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")}), nil)
	if out.code != 1 {
		t.Fatal(out.summary)
	}
	for _, r := range []string{"ChangedOutsideGit", "ExistsOutsideGit", "PersonDraftPending"} {
		mustContain(t, out.summary, causeTexts[r])
		mustNotContain(t, out.summary, r)
	}
}

// Approval texts come from fixed codes; a server name only when it is one of the request's own objects.
func TestApprovalTexts(t *testing.T) {
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")})
	pr := map[string]string{"GITHUB_EVENT_NAME": "pull_request"}
	for name, tc := range map[string]struct{ approvals, want, bad string }{
		"operator":     {`["Operator"]`, "Venter på godkjenning fra team copilot", "Operator"},
		"own server":   {`["Grant:team-a/x"]`, "Venter på godkjenning fra teamet som eier <code>team-a/x</code>", "Grant"},
		"foreign":      {`["Grant:team-b/SECRET-8"]`, "Venter på godkjenning fra teamet som eier en server objektet bruker", "SECRET-8"},
		"unknown":      {`["SECRET-9"]`, "Etter merge: Venter på godkjenning |", "SECRET-9"},
		"no approvals": {`[]`, "Etter merge: Venter på godkjenning |", "en annen"},
		"duplicates":   {`["Grant:team-b/a","Grant:team-b/b"]`, "objektet bruker |", "; "},
	} {
		t.Run(name, func(t *testing.T) {
			body := results(preview("x", "unchanged", `,"requiresApproval":true,"approvals":`+tc.approvals))
			body = strings.Replace(body, `"unchanged"`, `"awaitingApproval"`, 1)
			out := newFake(t, reply(200, body)).run(t, ws, pr)
			if out.code != 0 {
				t.Fatal(out.summary)
			}
			mustContain(t, out.summary, tc.want)
			mustNotContain(t, out.summary, tc.bad)
		})
	}
	// requiresApproval on a published preview result also shows the text; on unchanged it does not.
	body := results(preview("x", "published", `,"requiresApproval":true,"approvals":["Operator"]`))
	mustContain(t, newFake(t, reply(200, body)).run(t, ws, pr).summary, "team copilot")
	body = results(preview("x", "unchanged", `,"requiresApproval":true,"approvals":["Operator"]`))
	mustNotContain(t, newFake(t, reply(200, body)).run(t, ws, pr).summary, "team copilot")
}

// A success must be the §4 shape for its mode, or the run is red.
func TestStrictSuccessDecoding(t *testing.T) {
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")})
	pr := map[string]string{"GITHUB_EVENT_NAME": "pull_request"}
	x := res("MCPServer", "team-a", "x", "published", 1)
	for name, tc := range map[string]struct {
		code int
		body string
		env  map[string]string
		want string
	}{
		"no kind":            {201, strings.Replace(results(x), `"kind":"ApplySet",`, "", 1), nil, txtUnexpected.text},
		"wrong apiVersion":   {201, strings.Replace(results(x), `"apiVersion":"fleet.nav.no/v1alpha1"`, `"apiVersion":"v1"`, 1), nil, txtUnexpected.text},
		"no contentHash":     {201, results(strings.Replace(x, `,"contentHash":"v1:sha256:aa"`, "", 1)), nil, txtUnexpected.text},
		"pr no contentHash":  {200, results(strings.Replace(preview("x", "published", ""), `,"contentHash":"v1:sha256:aa"`, "", 1)), pr, txtUnexpected.text},
		"pr with generation": {200, results(x), pr, txtProtocol.text},
		"pr 201":             {201, results(preview("x", "published", "")), pr, txtProtocol.text},
	} {
		t.Run(name, func(t *testing.T) {
			out := newFake(t, reply(tc.code, tc.body)).run(t, ws, tc.env)
			if out.code != 1 {
				t.Fatal(out.summary)
			}
			mustContain(t, out.summary, tc.want)
		})
	}
}

// Unmapped reason and cause codes are server values: neither the summary nor the log shows them.
func TestUnmappedReasonNotEchoed(t *testing.T) {
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")})
	body := strings.Replace(statusBody(409, "SECRET-R"), `"message"`, `"details":{"causes":[{"field":"spec.objects[0]","reason":"SECRET-C"}]},"message"`, 1)
	out := newFake(t, reply(409, body)).run(t, ws, nil)
	mustNotContain(t, out.summary+out.log, "SECRET")
	mustContain(t, out.summary, "Avvist.")
	mustContain(t, out.log, "ukjent årsak")

	body = strings.Replace(statusBody(422, "Invalid"), `"message"`, `"details":{"causes":[{"field":"spec.objects[0]","reason":"SECRET-K"}]},"message"`, 1)
	out = newFake(t, reply(422, body)).run(t, ws, nil)
	mustNotContain(t, out.summary+out.log, "SECRET")
	mustContain(t, out.summary, "ugyldig verdi")
}

// A request ID is shown only when short and plain.
func TestSafeRequestID(t *testing.T) {
	for in, want := range map[string]string{
		"req-1.A_b":              "req-1.A_b",
		strings.Repeat("a", 128): strings.Repeat("a", 128),
		strings.Repeat("a", 129): "",
		"req\x1b[31m":            "",
		"req\tid":                "",
		"<code>x</code>":         "",
	} {
		if got := safeRequestID(in); got != want {
			t.Errorf("safeRequestID(%q) = %q", in, got)
		}
	}
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")})
	long := strings.Repeat("Z", 200)
	out := newFake(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Request-Id", long)
		w.WriteHeader(201)
		_, _ = io.WriteString(w, results(res("MCPServer", "team-a", "x", "published", 1)))
	}).run(t, ws, nil)
	mustNotContain(t, out.summary+out.log, "ZZZ")
}

// The log names a mapped reason in plain text, never markup, and no reason on 2xx.
func TestLogReason(t *testing.T) {
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")})
	out := newFake(t, reply(404, statusBody(404, "NotFound"))).run(t, ws, nil)
	mustContain(t, out.log, "reason NotFound,")
	mustContain(t, out.summary, "<code>NotFound</code>")
	mustNotContain(t, out.log, "<code>")
	out = newFake(t, reply(201, strings.Replace(results(res("MCPServer", "team-a", "x", "published", 1)), `"status"`, `"reason":"SECRET-2xx","status"`, 1))).run(t, ws, nil)
	mustNotContain(t, out.log+out.summary, "SECRET")
	mustNotContain(t, out.log, "reason")
	mustNotContain(t, out.log, "ukjent")
}

// fleet-control's own reasons get a known code and a fixed text, never "ukjent årsak" or the server message.
func TestFleetControlReasonsKnown(t *testing.T) {
	ws := workspace(t, map[string]string{"a.yaml": obj("MCPServer", "team-a", "x")})
	for c, rs := range map[int][]string{
		409: {"RegistryNameTaken", "OverTeamBudget", "OverSnapshotBudget", "InvalidSnapshot"},
		413: {"RequestTooLarge"}, 422: {"RegistryNameNotYours"}, 429: {"RateLimited"}, 503: {"KillSwitchOn"},
	} {
		for _, r := range rs {
			out := newFake(t, reply(c, statusBody(c, r))).run(t, ws, nil)
			if out.code != 1 {
				t.Fatalf("%d %s: exit %d", c, r, out.code)
			}
			mustContain(t, out.log, "reason "+r)
			mustNotContain(t, out.summary+out.log, "server prose")
			if rt, ok := byReason[c][r]; ok {
				mustContain(t, out.summary, rt.text)
			}
			if rt, ok := byReason422[r]; ok && c == 422 {
				mustContain(t, out.summary, rt.text)
			}
		}
	}
}

// PR previews name the same reasons with fixed texts instead of "Blir avvist.".
func TestPreviewCauseTexts(t *testing.T) {
	for _, r := range []string{"RegistryNameTaken", "OverTeamBudget", "OverSnapshotBudget", "InvalidSnapshot"} {
		if causeText(r) == "Blir avvist." {
			t.Errorf("%s: generic text", r)
		}
	}
}
