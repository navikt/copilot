package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

const docsURL = "https://github.com/navikt/copilot/blob/main/docs/fleet/team-workflow.md"

// Fixed text per reason. Server prose (message, causes[].message) is never shown.
type reasonText struct {
	anchor string
	text   string
}

var (
	txtCluster     = reasonText{"feil-cluster", "Ukjent `cluster`. Bruk `dev-gcp`."}
	txtProdClosed  = reasonText{"feil-prod", "Fleet-ci er ikke åpnet i prod ennå. Bruk `cluster: dev-gcp`."}
	txtPermissions = reasonText{"feil-id-token", "Jobben har ikke lov til å hente et OIDC-token. Legg til dette på jobben som kaller fleet-deploy:\n\n```yaml\npermissions:\n  id-token: write\n  contents: read\n```"}
	txtToken       = reasonText{"feil-id-token", "Fikk ikke token fra GitHub. Kjør jobben på nytt."}
	txtInventory   = reasonText{"feil-filer", "En fil i `.nais/fleet/` kan ikke brukes. Ingenting er sendt."}
	txtUnexpected  = reasonText{"feil-uventet", "Uventet svar fra fleet. Ingenting er bekreftet."}
	txtLost        = reasonText{"feil-ukjent", "Utfallet er ukjent. Sjekk /fleet, og kjør jobben på nytt."}
	txtUnavailable = reasonText{"feil-503", "Fleet er utilgjengelig eller satt på pause. Prøv igjen om %d sekunder."}
	txtRateLimited = reasonText{"feil-429", "For mange forespørsler. Prøv igjen om %d sekunder."}
	txtClient      = reasonText{"feil-klient", "Fleet-klienten er ikke bygd fra workflowen som kjører. Ingenting er sendt. Meld fra i #ki-produktutvikling-diskusjon."}
	txtOther       = reasonText{"", "Fleet avviste forespørselen. Ingenting er bekreftet."}
)

var byCode = map[int]reasonText{
	400: {"feil-400", "Plattform-workflowen sendte ugyldig JSON. Meld fra i #ki-produktutvikling-diskusjon."},
	401: {"feil-401", "Tokenet ble ikke godtatt. Kjør jobben på nytt. Sjekk `permissions: id-token: write`."},
	404: {"feil-404", "Fant ingen repo-tilgang for dette repoet. Se /fleet."},
	413: {"feil-413", "Forespørselen (ApplySet) er over 256 KiB. Del opp eller fjern objekter i `.nais/fleet/`."},
	415: {"feil-415", "Plattform-workflowen sendte feil innholdstype. Meld fra i #ki-produktutvikling-diskusjon."},
	422: {"feil-422", "Ugyldig innhold."},
}

var txtProtocol = reasonText{"feil-uventet", "Fleet svarte som om noe ble publisert, men dette er en prøvekjøring. Ingenting er bekreftet. Meld fra i #ki-produktutvikling-diskusjon."}

// Fixed text per 403 and 409 reason. A 409 is not always fixed by a rerun, so each reason says what is.
var byReason = map[int]map[string]reasonText{
	403: {
		"Forbidden":           {"feil-403", "Hendelsen eller branchen er ikke tillatt, eller repo-tilgangen er trukket tilbake (se /fleet). Fleet kjører på `pull_request`, og på `push` og `workflow_dispatch` på standardbranchen."},
		"WorkflowNotAllowed":  {"feil-403-workflow", "Workflowen eller versjonen er ikke godkjent. Bruk `navikt/copilot/.github/workflows/fleet-deploy.yaml@v1`. Kjør hele workflowen på nytt (ikke bare feilede jobber)."},
		"DeclarationMissing":  {"feil-403-erklaering", "Repoet mangler erklæring. Legg til `.nais/fleet/repositorybinding.yaml` med namespace og navn på repo-tilgangen."},
		"DeclarationMismatch": {"feil-403-erklaering", "Erklæringen i `.nais/fleet/repositorybinding.yaml` peker ikke på en godkjent repo-tilgang for dette repoet. Sjekk namespace og navn i /fleet."},
		"BranchNotProtected":  {"feil-403-branch", "Publisering kjører bare fra standardbranchen repo-tilgangen gjelder, og den branchen må være beskyttet (branch protection eller ruleset). Har standardbranchen endret seg, må repo-tilgangen endres i /fleet."},
		"NamespaceMismatch":   {"feil-403-namespace", "Et objekt ligger i et annet namespace enn repo-tilgangen. Bruk namespace fra erklæringen i alle filer i `.nais/fleet/`."},
	},
	409: {
		"StaleRun":               {"feil-409", "En nyere commit er allerede publisert. Kjør workflowen fra siste commit på `main`."},
		"OperationConflict":      {"feil-409", "Denne commiten ble sendt før med annet innhold. Kjør workflowen fra siste commit på `main`."},
		"Conflict":               {"feil-409-konflikt", "Et objekt er endret i /fleet utenfor Git. Ingenting er publisert. Gjør det som står under, og kjør workflowen på nytt."},
		"RepositoryAlreadyBound": {"feil-409-bundet", "Repoet er allerede koblet til en annen repo-tilgang i fleet. Ingenting er publisert. Se /fleet."},
		"RegistryNameTaken":      {"feil-409-registernavn", "Registernavnet (`spec.registry.name`) brukes av en annen server. Ingenting er publisert. Velg et annet navn."},
		"OverTeamBudget":         {"feil-409-storrelse", "Teamets servere blir for store til å publiseres samlet. Ingenting er publisert. Fjern eller krymp servere i `.nais/fleet/`."},
		"OverSnapshotBudget":     {"feil-409-storrelse", "Fleet har ikke plass til flere ruter nå. Ingenting er publisert. Meld fra i #ki-produktutvikling-diskusjon."},
		"InvalidSnapshot":        {"feil-409-ruter", "Endringen ville gitt et ugyldig rutesett i fleet. Ingenting er publisert. Meld fra i #ki-produktutvikling-diskusjon."},
	},
}

// byReason422 gives a 422 its own text only for these reasons; any other 422 keeps "Ugyldig innhold.".
var byReason422 = map[string]reasonText{
	"RegistryNameNotYours": {"feil-422-registernavn", "Teamet kan ikke bruke dette registernavnet. Bruk `no.nav.<namespace>/<navn>` eller `io.github.navikt/<namespace>`."},
}

// standardReasons are the Kubernetes StatusReasons fleet-ci and fleet-control send outside the 403/409 tables.
var standardReasons = map[string]bool{
	"BadRequest": true, "Unauthorized": true, "NotFound": true, "RequestEntityTooLarge": true,
	"UnsupportedMediaType": true, "Invalid": true, "TooManyRequests": true, "ServiceUnavailable": true,
	"MethodNotAllowed": true, "InternalError": true,
	// fleet-control's own names for 429, 413 and the 503 pause; the status code already picks the text.
	"RateLimited": true, "RequestTooLarge": true, "KillSwitchOn": true,
}

// knownReason returns the reason only when the client maps it, so no server value is echoed; "" otherwise.
func knownReason(httpCode int, reason string) string {
	if _, ok := byReason[httpCode][reason]; ok || standardReasons[reason] {
		return reason
	}
	if _, ok := causeTexts[reason]; ok {
		return reason
	}
	if _, ok := byReason422[reason]; ok && httpCode == 422 {
		return reason
	}
	return ""
}

func knownCode(httpCode int, reason string) string {
	if r := knownReason(httpCode, reason); r != "" {
		return code(r)
	}
	return "ukjent årsak"
}

// k8sCauses are the Kubernetes StatusCause types (metav1.CauseType) plus the short field-error forms.
var k8sCauses = map[string]bool{
	"FieldValueNotFound": true, "FieldValueRequired": true, "FieldValueDuplicate": true, "FieldValueInvalid": true,
	"FieldValueNotSupported": true, "FieldValueForbidden": true, "FieldValueTooLong": true, "FieldValueTooMany": true,
	"FieldValueTypeInvalid": true, "InternalError": true, "UnexpectedServerResponse": true, "FieldManagerConflict": true,
	"ResourceVersionTooLarge": true, "Required": true, "Invalid": true, "NotSupported": true, "Duplicate": true,
	"Forbidden": true, "TooLong": true, "TooMany": true, "NotFound": true,
}

// k8sCause shows a known cause type; anything else is a server value and gets a generic text.
func k8sCause(reason string) string {
	if k8sCauses[reason] {
		return code(reason)
	}
	return "ugyldig verdi"
}

// reasonFor picks the fixed text. An unmapped 403 or 409 reason gets the generic text, never a guess.
func reasonFor(code int, reason string) reasonText {
	if t, ok := byReason422[reason]; code == 422 && ok {
		return t
	}
	if m, ok := byReason[code]; ok {
		if t, ok := m[reason]; ok {
			return t
		}
		return txtOther
	}
	if t, ok := byCode[code]; ok {
		return t
	}
	return txtOther
}

// Escaped so names render as plain text: HTML, Markdown tables, links, code,
// emphasis, autolinks (: @ .), strikethrough and math.
var mdEscape = strings.NewReplacer(
	"&", "&amp;", "<", "&lt;", ">", "&gt;",
	`\`, `\\`, "|", `\|`, "[", `\[`, "]", `\]`, "(", `\(`, ")", `\)`,
	"`", "\\`", "*", `\*`, "_", `\_`, "~", `\~`, "$", `\$`,
	":", `\:`, "@", `\@`, ".", `\.`, "!", `\!`, "#", `\#`,
)

const maxShown = 200

// sanitize is the one function every dynamic string passes through.
func sanitize(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == ' ' || r == ' ' || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > maxShown {
		s = string(r[:maxShown-1]) + "…"
	}
	return mdEscape.Replace(s)
}

func code(s string) string { return "<code>" + sanitize(s) + "</code>" }

// Field paths the core names (applysets*.go, servers_validate.go, servers_lifecycle.go); anything else is "et felt".
var knownField = regexp.MustCompile(`^(apiVersion|kind|spec|metadata\.name|metadata\.namespace|` +
	`spec\.(repositoryID|sha|objects|declaration|rosRef|registry|registry\.name|allowedTools|dataCategory|defaultRisk|readme|toolRisk|tools|tools\.description|upstream|upstream\.app)|` +
	`spec\.objects\[[0-9]+\](\.(kind|metadata|metadata\.name|metadata\.namespace))?)$`)

func fieldLabel(f string) string {
	if knownField.MatchString(f) {
		return code(f)
	}
	return "et felt"
}

type status struct {
	Kind    string `json:"kind"`
	Code    int    `json:"code"`
	Reason  string `json:"reason"`
	Details *struct {
		Causes []struct {
			Field  string `json:"field"`
			Reason string `json:"reason"`
		} `json:"causes"`
	} `json:"details"`
}

type ident struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

type applyResult struct {
	ident
	Result      string `json:"result"`
	Generation  *int64 `json:"generation"`
	ContentHash string `json:"contentHash"`
	// Dry run only (#3818). Approvals are read as fixed codes and never echoed.
	RequiresApproval bool     `json:"requiresApproval"`
	Approvals        []string `json:"approvals"`
}

type drift struct {
	ident
	Type           string `json:"type"`
	LiveGeneration *int64 `json:"liveGeneration"`
}

type applyStatus struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Status     *struct {
		Results  []applyResult `json:"results"`
		Drift    []drift       `json:"drift"`
		Replayed bool          `json:"replayed"`
		// Causes without results is a validation-only dry run: the core checked the set, nothing is live.
		// With results, each cause is an object the apply would refuse.
		Causes *[]struct {
			Field  string `json:"field"`
			Reason string `json:"reason"`
		} `json:"causes"`
	} `json:"status"`
}

var validResult = map[string]bool{"published": true, "unchanged": true, "awaitingApproval": true}
var validDrift = map[string]bool{"Missing": true, "Extra": true, "Changed": true}

// view is everything the summary needs. Only allow-listed fields reach it.
type view struct {
	cluster   cluster
	dryRun    bool
	sha       string
	requestID string
	ignored   []string
	decl      *object
	now       time.Time
}

type summary struct {
	b  strings.Builder
	ok bool
}

func (s *summary) title(v view) {
	if v.dryRun {
		s.b.WriteString("## Fleet: prøvekjøring\n\n")
	} else {
		s.b.WriteString("## Fleet: publisering\n\n")
	}
}

func (s *summary) footer(v view) {
	s.b.WriteString("\n---\n")
	if v.sha != "" {
		s.b.WriteString("Commit: " + code(v.sha) + "  \n")
	}
	if v.requestID != "" {
		s.b.WriteString("Forespørsel: " + code(v.requestID) + "  \n")
	}
	if v.cluster.fleetURL != "" {
		s.b.WriteString("Se fleet: " + v.cluster.fleetURL + "\n")
	}
}

func docsLink(anchor string) string {
	if anchor == "" {
		return docsURL
	}
	return docsURL + "#" + anchor
}

// fail renders a red summary with fixed text and optional extra lines.
func fail(v view, t reasonText, text string, extra ...string) summary {
	var s summary
	s.title(v)
	s.b.WriteString("**Feil:** " + text + "\n\n")
	for _, e := range extra {
		s.b.WriteString(e + "\n")
	}
	s.b.WriteString("\nLes mer: " + docsLink(t.anchor) + "\n")
	ignoredList(&s, v)
	s.footer(v)
	return s
}

func ignoredList(s *summary, v view) {
	if d := v.decl; d != nil {
		s.b.WriteString("\nErklæring: " + code(d.Metadata.Namespace) + "/" + code(d.Metadata.Name) + "\n")
		if d.specDropped {
			s.b.WriteString("\n> `spec` i `" + declFile + "` blir ikke sendt. Fleet leser bare `metadata.namespace` og `metadata.name` i erklæringen.\n")
		}
	}
	if len(v.ignored) == 0 {
		return
	}
	s.b.WriteString("\n### Ignorerte filer i `.nais/fleet/`\n\nBare `.yaml`-filer leses.\n\n")
	for _, f := range v.ignored {
		s.b.WriteString("- " + code(f) + "\n")
	}
}

// renderResult turns the outcome of apply into the summary.
func renderResult(v view, r result, submitted []object) summary {
	if r.clientErr {
		return fail(v, txtClient, txtClient.text)
	}
	if r.tokenErr != nil {
		return fail(v, txtToken, txtToken.text)
	}
	if r.lost {
		return fail(v, txtLost, txtLost.text)
	}
	if r.unavailable {
		return fail(v, txtUnavailable, fmt.Sprintf(txtUnavailable.text, r.waitSeconds))
	}
	resp := r.resp
	// pull_request never stores anything, so a 201 there is a protocol error, not a green run.
	if v.dryRun && resp.code == 201 {
		return fail(v, txtProtocol, txtProtocol.text)
	}
	if resp.code == 200 || resp.code == 201 {
		return renderSuccess(v, resp, submitted)
	}
	if resp.code >= 200 && resp.code < 300 {
		return fail(v, txtUnexpected, txtUnexpected.text)
	}
	if resp.code == 429 {
		return fail(v, txtRateLimited, fmt.Sprintf(txtRateLimited.text, retryAfterSeconds(resp.retryAfter, v.now)))
	}
	if resp.code == 413 && resp.body == nil {
		return fail(v, byCode[413], byCode[413].text)
	}
	var st status
	if json.Unmarshal(resp.body, &st) != nil || st.Kind != "Status" {
		return fail(v, txtUnexpected, txtUnexpected.text, fmt.Sprintf("HTTP %d.", resp.code))
	}
	t := reasonFor(resp.code, st.Reason)
	extra := []string{fmt.Sprintf("HTTP %d, %s.", resp.code, knownCode(resp.code, st.Reason))}
	if st.Details != nil {
		for _, c := range st.Details.Causes {
			// 409 causes are object conflicts with fixed recovery texts; the English code is never shown.
			if _, known := causeTexts[c.Reason]; resp.code == 409 && !known {
				extra = append(extra, "- "+fieldLabel(c.Field)+": Avvist.")
			} else if resp.code == 409 {
				extra = append(extra, "- "+fieldLabel(c.Field)+": "+causeText(c.Reason))
			} else {
				extra = append(extra, "- "+fieldLabel(c.Field)+": "+k8sCause(c.Reason))
			}
		}
	}
	return fail(v, t, t.text, extra...)
}

// txtTeamCopilot is the Operator approval: new app or client ID and Autonomous profiles. The run stays green.
const txtTeamCopilot = "Venter på godkjenning fra team copilot"

var resultText = map[string][2]string{ // [apply, dry run]
	"published":        {"Publisert, versjon %d", "Blir publisert"},
	"unchanged":        {"Ingen endring", "Ingen endring"},
	"awaitingApproval": {"Venter på godkjenning", "Blir ikke publisert ennå"},
}

// Approval texts come from fixed codes (owner decision 2026-12-08: team copilot, or the team that owns a
// granted server). A server name is shown only when it is one of the request's own objects.
const (
	txtApproveOwner  = "Venter på godkjenning fra teamet som eier %s"
	txtApproveServer = "Venter på godkjenning fra teamet som eier en server objektet bruker"
	txtApprove       = "Venter på godkjenning"
)

func approvalText(codes []string, submitted []object) string {
	var out []string
	for _, a := range codes {
		srv, grant := strings.CutPrefix(a, "Grant:")
		switch {
		case a == "Operator":
			out = append(out, txtTeamCopilot)
		case grant && ownServer(srv, submitted):
			out = append(out, fmt.Sprintf(txtApproveOwner, code(srv)))
		case grant:
			out = append(out, txtApproveServer)
		default:
			out = append(out, txtApprove)
		}
	}
	if len(out) == 0 {
		return txtApprove
	}
	slices.Sort(out)
	return strings.Join(slices.Compact(out), "; ")
}

func ownServer(srv string, submitted []object) bool {
	for _, o := range submitted {
		if o.Kind == "MCPServer" && o.Metadata.Namespace+"/"+o.Metadata.Name == srv {
			return true
		}
	}
	return false
}

func renderSuccess(v view, resp *response, submitted []object) summary {
	var as applyStatus
	if json.Unmarshal(resp.body, &as) != nil || as.Status == nil || as.Kind != "ApplySet" || as.APIVersion != apiVersion {
		return fail(v, txtUnexpected, txtUnexpected.text)
	}
	if v.dryRun && as.Status.Results == nil && as.Status.Causes != nil && len(*as.Status.Causes) == 0 {
		s := summary{ok: true}
		s.title(v)
		s.b.WriteString("Sjekket, ingen endring publisert.\n")
		ignoredList(&s, v)
		s.footer(v)
		return s
	}
	want := map[ident]bool{}
	for _, o := range submitted {
		want[o.id()] = true
	}
	got := map[ident]bool{}
	refused := 0
	if v.dryRun && as.Status.Causes != nil {
		refused = len(*as.Status.Causes)
	}
	for _, r := range as.Status.Results {
		// A dry-run preview has no generation; an apply result must.
		if !validResult[r.Result] || !v.dryRun && r.Generation == nil || r.ContentHash == "" || !want[r.ident] || got[r.ident] {
			return fail(v, txtUnexpected, txtUnexpected.text)
		}
		if v.dryRun && r.Generation != nil {
			return fail(v, txtProtocol, txtProtocol.text)
		}
		got[r.ident] = true
	}
	if len(got)+refused != len(want) {
		return fail(v, txtUnexpected, txtUnexpected.text)
	}
	if !v.dryRun {
		for _, d := range as.Status.Drift {
			if !validDrift[d.Type] || !allowedKinds[d.Kind] {
				return fail(v, txtUnexpected, txtUnexpected.text)
			}
		}
	}

	s := summary{ok: true}
	s.title(v)
	// A dry run is never stored, so a replay flag on it is not believed.
	if as.Status.Replayed && !v.dryRun {
		s.b.WriteString("> Lagret resultat fra en tidligere kjøring av samme commit. Det viser ikke dagens tilstand.\n\n")
	}
	if len(as.Status.Results) > 0 {
		s.b.WriteString("| Kind | Namespace | Navn | Resultat |\n|---|---|---|---|\n")
	}
	for _, r := range as.Status.Results {
		s.b.WriteString("| " + code(r.Kind) + " | " + code(r.Namespace) + " | " + code(r.Name) + " | " + resultLine(v, r, submitted) + " |\n")
	}
	if refused > 0 {
		s.ok = false
		s.b.WriteString("\n### Blir avvist\n\n")
		for _, c := range *as.Status.Causes {
			s.b.WriteString("- " + fieldLabel(c.Field) + ": " + causeText(c.Reason) + "\n")
		}
	}
	if !v.dryRun {
		driftList(&s, as.Status.Drift, "Extra", "Sletteforslag opprettet")
		driftList(&s, as.Status.Drift, "Changed", "Fleet kjører en annen versjon enn Git")
		driftList(&s, as.Status.Drift, "Missing", "Finnes i Git, ikke i fleet")
	}
	ignoredList(&s, v)
	s.footer(v)
	return s
}

func resultLine(v view, r applyResult, submitted []object) string {
	t := resultText[r.Result]
	switch {
	case r.Result == "published" && !v.dryRun:
		return fmt.Sprintf(t[0], *r.Generation)
	case r.Result == "awaitingApproval" && !v.dryRun:
		return t[0] + ". Se " + v.cluster.fleetURL
	// unchanged wins: DecideWrite does not know that a person's draft has expired (#3833).
	case v.dryRun && r.RequiresApproval && r.Result != "unchanged":
		return "Etter merge: " + approvalText(r.Approvals, submitted)
	case v.dryRun:
		return t[1]
	default:
		return t[0]
	}
}

func driftList(s *summary, ds []drift, typ, heading string) {
	var lines []string
	for _, d := range ds {
		if d.Type != typ {
			continue
		}
		line := "- " + code(d.Kind) + " " + code(d.Namespace) + "/" + code(d.Name)
		if d.LiveGeneration != nil {
			line += fmt.Sprintf(", versjon %d i fleet", *d.LiveGeneration)
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return
	}
	s.b.WriteString("\n### " + heading + "\n\n" + strings.Join(lines, "\n") + "\n")
}

func hasDrift(body []byte) bool {
	var as applyStatus
	return json.Unmarshal(body, &as) == nil && as.Status != nil && len(as.Status.Drift) > 0
}

// Fixed text per cause reason in a dry run; the core's reason string itself is never shown.
var causeTexts = map[string]string{
	"ContentBlocked":     "Innholdet er blokkert i fleet.",
	"RosRequired":        "Krever ROS (`spec.rosRef`).",
	"ChangedOutsideGit":  "Endret i /fleet etter siste publisering. Gjør repoet likt /fleet, eller angre endringen i /fleet.",
	"ExistsOutsideGit":   "Finnes allerede i /fleet. Slett den i /fleet eller gi den nytt navn i repoet.",
	"PersonDraftPending": "En person har en endring som venter på godkjenning i /fleet.",
	"RegistryNameTaken":  "Registernavnet (`spec.registry.name`) brukes av en annen server. Velg et annet navn.",
	"OverTeamBudget":     "Teamets servere blir for store. Fjern eller krymp servere i `.nais/fleet/`.",
	"OverSnapshotBudget": "Fleet har ikke plass til flere ruter nå. Meld fra i #ki-produktutvikling-diskusjon.",
	"InvalidSnapshot":    "Ville gitt et ugyldig rutesett i fleet. Meld fra i #ki-produktutvikling-diskusjon.",
}

func causeText(reason string) string {
	if t, ok := causeTexts[reason]; ok {
		return t
	}
	return "Blir avvist."
}
