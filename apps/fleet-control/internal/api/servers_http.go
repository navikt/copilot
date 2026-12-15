package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// --- handlers ---

func (s *server) listServersNS(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns := r.PathValue("namespace")
	if err := s.teamReader(c, ns); err != nil {
		return err
	}
	return writeServerList(w, r, db, []string{ns})
}

// listMyServers lists the caller's teams' servers. The platform team also
// gets every namespace with a generation awaiting approval, or every
// namespace with ?all=true.
func (s *server) listMyServers(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	teams := c.Teams
	if s.isPlatform(c) {
		q := `SELECT DISTINCT namespace FROM servers WHERE pending_version IS NOT NULL`
		if r.URL.Query().Get("all") == "true" { // every namespace; others' ?all=true is ignored
			q = `SELECT DISTINCT namespace FROM servers`
		}
		rows, err := db.pool.Query(r.Context(), q)
		if err != nil {
			return err
		}
		pending, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		teams = append(slices.Clone(teams), pending...)
	}
	return writeServerList(w, r, db, teams)
}

// isPlatform: the caller is in the platform team. Unset team: nobody.
func (s *server) isPlatform(c caller) bool {
	return s.operatorTeam != "" && c.in(s.operatorTeam)
}

// teamReader lets the owner team and the platform team, which approves
// in every namespace, read a team's MCP servers and agent profiles, with
// their generations and history. It grants no write. Anyone else gets 404.
func (s *server) teamReader(c caller, ns string) error {
	if s.isPlatform(c) {
		return nil
	}
	return memberOf(c, ns)
}

// pageByteBudget keeps a page under the 1 MiB per-response cap of ADR 0002, leaving room for the list envelope.
// One item over the budget is still sent alone, so the caller can name it item_too_large.
const pageByteBudget = 1<<20 - 16<<10

// ADR 0002 sets the default even when limit and continue are omitted.
const (
	defaultServerPageSize = 50
	maxPageSize           = 200
)

// serverCursor is the opaque continue value: the last item's namespace and name, or the last history event's
// id. A keyset, so a page stays stable across inserts and never holds anything the caller cannot list.
type serverCursor struct {
	Namespace string `json:"ns,omitempty"`
	Name      string `json:"name,omitempty"`
	ID        int64  `json:"id,omitempty"`
}

func writeServerList(w http.ResponseWriter, r *http.Request, db *DB, teams []string) error {
	limit, after, err := parseNamespacedPage(r)
	if err != nil {
		return err
	}
	items, err := db.serverObjects(r.Context(), teams, after, limit+1)
	if err != nil {
		return err
	}
	more := len(items) > limit
	writeList(w, "MCPServerList", items[:min(len(items), limit)], more, func(s MCPServer) serverCursor {
		return serverCursor{Namespace: s.Metadata.Namespace, Name: s.Metadata.Name}
	})
	return nil
}

// writeList answers one page: metadata is always there, metadata.continue only when more follow. The byte
// budget may cut the page short, never below one item.
func writeList[T any](w http.ResponseWriter, kind string, items []T, more bool, key func(T) serverCursor) {
	size := 0
	for i, item := range items {
		raw, _ := json.Marshal(item)
		if size += len(raw) + 1; i > 0 && size > pageByteBudget {
			items, more = items[:i], true
			break
		}
	}
	md := map[string]string{}
	if more && len(items) > 0 {
		raw, _ := json.Marshal(key(items[len(items)-1]))
		md["continue"] = base64.RawURLEncoding.EncodeToString(raw)
	}
	writeObject(w, http.StatusOK, map[string]any{"apiVersion": apiGroupVersion, "kind": kind, "metadata": md, "items": emptyIfNil(items)})
}

// writePage pages a list read whole: sorted by namespace and name, the items after the cursor, at most limit.
// shortcut: reads every row the caller may list and pages in memory, fine for team and operator lists of
// hundreds; move the keyset into SQL like serverObjects when one outgrows that.
func writePage[T any](w http.ResponseWriter, r *http.Request, kind string, items []T, key func(T) serverCursor) error {
	limit, after, err := parsePage(r)
	if err != nil {
		return err
	}
	if after.ID != 0 {
		return stErr(http.StatusBadRequest, ReasonBadRequest, "invalid continue")
	}
	order := func(a, b serverCursor) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	}
	slices.SortStableFunc(items, func(a, b T) int { return order(key(a), key(b)) })
	if after != (serverCursor{}) {
		items = slices.DeleteFunc(items, func(t T) bool { return order(key(t), after) <= 0 })
	}
	more := len(items) > limit
	writeList(w, kind, items[:min(len(items), limit)], more, key)
	return nil
}

// parseNamespacedPage is parsePage for a list keyed in SQL by namespace and name: an id or a name without
// a namespace would restart the list silently, so it is 400.
func parseNamespacedPage(r *http.Request) (int, serverCursor, error) {
	limit, after, err := parsePage(r)
	if err == nil && after != (serverCursor{}) && (after.ID != 0 || after.Namespace == "") {
		err = stErr(http.StatusBadRequest, ReasonBadRequest, "invalid continue")
	}
	return limit, after, err
}

func metaKey(m ObjectMeta) serverCursor { return serverCursor{Namespace: m.Namespace, Name: m.Name} }

func (s *server) getServerV1(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if err := s.teamReader(c, ns); err != nil {
		return err
	}
	return writeServer(r.Context(), w, db, ns, name, http.StatusOK)
}

func writeServer(ctx context.Context, w http.ResponseWriter, db *DB, ns, name string, code int) error {
	obj, err := db.serverObject(ctx, ns, name)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", serverETag(obj))
	writeObject(w, code, obj)
	return nil
}

func serverETag(obj MCPServer) string { return `"` + obj.Metadata.ResourceVersion + `"` }

func (s *server) getServerGeneration(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if err := s.teamReader(c, ns); err != nil {
		return err
	}
	n, err := pathGeneration(r)
	if err != nil {
		return err
	}
	obj, err := db.serverObject(r.Context(), ns, name)
	if err != nil {
		return err
	}
	v, err := loadVersion(r.Context(), db.pool, ns, name, n)
	if err != nil {
		return err
	}
	obj.Spec = v.Spec
	obj.Metadata.Generation = int64(n)
	obj.Status = MCPServerStatus{ObservedGeneration: obj.Status.ObservedGeneration, ContentHash: deref(v.Hash), SubmittedBy: v.submitter(r.Context()), ApprovedBy: v.approver(r.Context()), ApprovedAt: v.ApprovedAt}
	writeObject(w, http.StatusOK, obj)
	return nil
}

func (s *server) createServer(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	return s.submitServerHTTP(w, r, c, db, true, http.StatusCreated)
}

func (s *server) putServer(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	return s.submitServerHTTP(w, r, c, db, false, http.StatusOK)
}

// afterSubmitCommit is a test hook between a submit's commit and its answer.
var afterSubmitCommit func()

func (s *server) submitServerHTTP(w http.ResponseWriter, r *http.Request, c caller, db *DB, create bool, status int) error {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if err := memberOf(c, ns); err != nil {
		return err
	}
	idem, err := readIdempotency(r, c, status)
	if err != nil {
		return err
	}
	if idem != nil && create && idem.requestHash != "" {
		// A POST names the resource in the body, so only the receiver's own body hash can bind it.
		return badIdempotencyKey(requestHashHeader + " applies to PUT only")
	}
	if idem != nil && idem.replayOnly {
		return writeIdempotent(w, idem, db.submitIdempotent(r.Context(), idem, ns, name, nil))
	}
	in, err := decodeResource[MCPServerSpec](w, r, "MCPServer", ns, name)
	if err != nil {
		return err
	}
	if idem != nil {
		body, marshalErr := json.Marshal(in)
		if marshalErr != nil {
			return marshalErr
		}
		hash := sha256.Sum256(body)
		idem.bodyHash = hex.EncodeToString(hash[:])
		if _, lookupErr := idem.lookup(r.Context(), db.pool, false); lookupErr != nil {
			return lookupErr
		}
	}
	name = in.Metadata.Name
	spec, sv, err := validateServerSpec(s.cluster, s.operatorTeam, ns, name, in.Spec, c.CI)
	if err != nil {
		return err
	}
	var obj MCPServer
	var dec Decision
	auto, err := db.submitServer(r.Context(), c, s.operatorTeam, in.Metadata, spec, sv, create, idem, func(t *DB) error {
		var readErr error
		if dec, readErr = DecideWrite(r.Context(), t.pool, "mcpservers", ns, name); readErr != nil {
			return readErr
		}
		if idem == nil { // submitIdempotent builds and stores the body itself
			obj, readErr = serverObject(r.Context(), t.pool, ns, name)
		}
		return readErr
	})
	if idem != nil && (idem.replayed || err != nil) {
		return writeIdempotent(w, idem, err)
	}
	if err != nil {
		return err
	}
	if afterSubmitCommit != nil {
		afterSubmitCommit()
	}
	writeDecision(w, dec)
	if auto != nil {
		s.notifyServer(r.Context(), db, "auto", ns, name, "owner", auto...)
	}
	if idem != nil {
		return writeIdempotent(w, idem, nil)
	}
	w.Header().Set("ETag", serverETag(obj))
	writeObject(w, status, obj)
	return nil
}

func writeIdempotent(w http.ResponseWriter, idem *serverIdempotency, err error) error {
	if idem.replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	if err != nil {
		return err
	}
	w.Header().Set("ETag", idem.response.etag)
	writeObject(w, idem.response.status, json.RawMessage(idem.response.body))
	return nil
}

func (s *server) approveServer(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if err := approverGuard(c, s.operatorTeam, ns); err != nil {
		return err
	}
	var body struct {
		Generation  int    `json:"generation"`
		ContentHash string `json:"contentHash"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		return err
	}
	if err := db.approveServer(r.Context(), c, s.operatorTeam, ns, name, body.Generation, body.ContentHash); err != nil {
		return err
	}
	s.notifyServer(r.Context(), db, "approve", ns, name, "platform")
	return writeServer(r.Context(), w, db, ns, name, http.StatusOK)
}

// approverGuard: only the platform team approves MCPServer generations, in
// every namespace (owner decision 2026-11-26, #2634). A member of the owner
// team outside it gets 403, anyone else 404. Unset platform team: nobody.
func approverGuard(c caller, platform, ns string) error {
	switch {
	case platform != "" && c.in(platform):
		return nil
	case c.in(ns):
		return stErr(http.StatusForbidden, ReasonNotPlatformTeam, "only the platform team approves MCP server versions")
	}
	return errV1NotFound
}

// operatorOr lets members of ns, and of the platform team, stop a resource.
// Anyone else gets 404. It returns who acted: "owner" or "platform".
func (s *server) operatorOr(c caller, ns string) (string, error) {
	switch {
	case c.in(ns):
		return "owner", nil
	case s.operatorTeam != "" && c.in(s.operatorTeam):
		return "platform", nil
	}
	return "", errV1NotFound
}

func reasonText(raw string) (string, error) {
	if t := strings.TrimSpace(raw); t != "" && utf8.RuneCountInString(t) <= 500 {
		return t, nil
	}
	return "", stErr(http.StatusBadRequest, ReasonReasonRequired, "reason must be 1 to 500 characters")
}

func (s *server) revokeServer(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	by, err := s.operatorOr(c, ns)
	if err != nil {
		return err
	}
	var body struct {
		Reason string `json:"reason"`
		Block  bool   `json:"block"`
		// Generation is the published generation the caller saw; optional for older callers.
		Generation *int `json:"generation"`
	}
	if err = decodeBody(w, r, &body); err != nil {
		return err
	}
	reason, err := reasonText(body.Reason)
	if err != nil {
		return err
	}
	if err := db.revokeServer(r.Context(), c, by, ns, name, reason, body.Block, body.Generation); err != nil {
		return err
	}
	s.notifyServer(r.Context(), db, "revoke", ns, name, by)
	return writeServerFor(r.Context(), w, db, c, ns, name)
}

func (s *server) rollbackServer(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	// Rollback is the owner team's: it only returns to a generation the
	// platform team already approved, so it needs no approver.
	if err := memberOf(c, ns); err != nil {
		return err
	}
	by := "owner"
	var err error
	var body struct {
		FromGeneration int    `json:"fromGeneration"`
		ToGeneration   *int   `json:"toGeneration"`
		Reason         string `json:"reason"`
	}
	if err = decodeBody(w, r, &body); err != nil {
		return err
	}
	reason, err := reasonText(body.Reason)
	if err != nil {
		return err
	}
	if err := db.rollbackServer(r.Context(), c, s.operatorTeam, by, ns, name, body.FromGeneration, body.ToGeneration, reason); err != nil {
		return err
	}
	s.notifyServer(r.Context(), db, "rollback", ns, name, by)
	return writeServerFor(r.Context(), w, db, c, ns, name)
}

// writeServerFor answers the platform team, which is not in the owner team,
// without the owner-only parts.
func writeServerFor(ctx context.Context, w http.ResponseWriter, db *DB, c caller, ns, name string) error {
	obj, err := db.serverObject(ctx, ns, name)
	if err != nil {
		return err
	}
	if !c.in(ns) {
		obj.Status.Pending, obj.Status.SubmittedBy, obj.Status.ApprovedBy = nil, nil, nil
		obj.Spec.Upstream = nil
	}
	writeObject(w, http.StatusOK, obj)
	return nil
}

// parsePage reads limit (1 to 200, default 50) and continue (ADR 0002 paging). Anything else is 400.
func parsePage(r *http.Request) (int, serverCursor, error) {
	var after serverCursor
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, after, stErr(http.StatusBadRequest, ReasonBadRequest, "invalid query parameters")
	}
	if len(query["limit"]) > 1 || len(query["continue"]) > 1 {
		return 0, after, stErr(http.StatusBadRequest, ReasonBadRequest, "limit and continue may be given once")
	}
	if query.Has("cursor") {
		// The old name: ignoring it would serve the first page forever to a client that still pages with it.
		return 0, after, stErr(http.StatusBadRequest, ReasonBadRequest, "cursor is replaced by continue")
	}
	limit := defaultServerPageSize
	if query.Has("limit") {
		value, parseErr := strconv.ParseUint(query.Get("limit"), 10, 64)
		if parseErr != nil || value < 1 || value > maxPageSize {
			return 0, after, stErr(http.StatusBadRequest, ReasonBadRequest, "limit must be an integer from 1 to 200")
		}
		limit = int(value)
	}
	if query.Has("continue") {
		encoded := query.Get("continue")
		if len(encoded) > 2048 {
			return 0, after, stErr(http.StatusBadRequest, ReasonBadRequest, "invalid continue")
		}
		raw, decodeErr := base64.RawURLEncoding.DecodeString(encoded)
		if decodeErr == nil && base64.RawURLEncoding.EncodeToString(raw) == encoded && json.Unmarshal(raw, &after) == nil {
			byID := after.ID > 0 && after.Namespace == "" && after.Name == ""
			byName := after.ID == 0 && (after.Namespace == "" || dnsLabelRegex.MatchString(after.Namespace)) && dnsLabelRegex.MatchString(after.Name)
			if byID || byName {
				return limit, after, nil
			}
		}
		return 0, after, stErr(http.StatusBadRequest, ReasonBadRequest, "invalid continue")
	}
	return limit, after, nil
}
