package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/navikt/copilot/cli/nav-pilot/internal/agentpakke"
	"github.com/navikt/copilot/cli/nav-pilot/internal/artifacts"
	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	providerpkg "github.com/navikt/copilot/cli/nav-pilot/internal/provider"
	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
)

// tryPakkeLaunch runs the Tier 2 (payload) launch path when — and only when —
// the agentpakke governing the resolved source declares pre-built payloads for
// the client being launched. It reports whether it handled the launch; (false,
// nil) means the caller should launch the legacy way.
//
// The first check is the no-regression gate: with no source selected (the
// default for every user who has never run `config set source` or passed
// --source) it returns immediately, having resolved nothing, read nothing, and
// left the active agentpakke on the built-in default.
//
// Past that gate the launch is a lookup. A pinned revision — written once by
// `nav-pilot install`, or by the first launch of an un-installed payload-only
// source — is verified where it lies and handed to the client. Nothing is
// cloned, copied or staged per launch, and no launch ever reads a moving
// default branch: a new revision arrives through `nav-pilot sync`, or through
// a "Yes" to the release prompt in a terminal (#779), never through launching
// again.
func tryPakkeLaunch(resolved ResolvedConfig) (bool, error) {
	if resolved.Source == "" {
		// No source is navikt/copilot, whose manifest the built-in default is:
		// its approved sandbox access applies as it does with --source.
		source.UseDefaultSourcePakke()
		return false, payloadContextUnsupported(resolved, defaultSourceRepo)
	}

	// The pin answers before anything is resolved. An error here is
	// fail-closed rather than a fall-through: a revision whose manifest this
	// binary cannot use must say "upgrade", never quietly re-clone the moving
	// branch the pin exists to get away from.
	rev, err := pinnedRevision(resolved.Source)
	if err != nil {
		return true, err
	}
	// The claim is dropped when the session ends, whichever revision it ended
	// up on. [pinnedRevision] and [autoPin] each take it the moment they name
	// one, and the release offer below replaces it if it moves the pin.
	defer releaseRevision()

	if rev != nil {
		if err := mixedPakkeRefusal(rev.Pakke, resolved.Client); err != nil {
			return true, err
		}
		if rev.Pakke.Tier(resolved.Client) != agentpakke.TierPayload {
			// The pinned agentpakke declares no payload for this client, so
			// there is nothing pinned to launch from: exactly today's legacy
			// path, and reached without resolving anything.
			return false, payloadContextUnsupported(resolved, resolved.Source)
		}
		// A newer stable release is offered in a terminal only (#779). CI and
		// scripted launches read the pin and nothing else.
		if isInteractive() {
			// This asks a person and can move the pin, so the revision that
			// comes back may not be the one held above.
			rev = offerPakkeRelease(resolved, rev)
			holdRevision(rev.Repo, filepath.Base(rev.Dir))
		}
	} else {
		var handled bool
		rev, handled, err = resolveAndPin(resolved)
		if rev == nil {
			return handled, err
		}
	}

	pakke := rev.Pakke
	context := resolved.PayloadContext
	if context == "" {
		context = pakke.DefaultContext(resolved.Client)
	}
	if _, ok := pakke.Payload(resolved.Client, context); !ok {
		return true, fmt.Errorf("agentpakke %q declares no %q payload for %s (declared contexts: %s)",
			pakke.Name, context, resolved.Client, strings.Join(declaredContexts(pakke, resolved.Client), ", "))
	}

	// The tree has been sitting in ~/.nav-pilot/pakker since the pin was made,
	// so it is verified again here rather than trusted: the exact hash walk
	// checks every manifested file's digest and permission bits, rejects
	// unmanifested extras, and refuses symlinks and non-regular files anywhere
	// in it. Fail-closed — a Tier 2 launch never degrades to the legacy path.
	dir := filepath.Join(rev.Dir, resolved.Client, context)
	if err := agentpakke.VerifyPayloadExact(dir, filepath.Join(dir, agentpakke.PayloadManifestFile)); err != nil {
		// The tree sits on disk for weeks, so drift — a restore, an antivirus
		// quarantine, a half-synced home directory — is the expected failure
		// here, not an exotic one. It names the way out like every other
		// refusal in this file does (#504 U6).
		return true, fmt.Errorf("the pinned %q payload of agentpakke %q for %s does not match its manifest: %w\n\n  Rebuild it:  %s",
			context, pakke.Name, resolved.Client, err, bold("nav-pilot sync --apply"))
	}

	// The only SetActivePakke call site: past the tier gate the manifest is
	// known to declare this client, which is the invariant provider.PrimaryAgent
	// relies on. It is the manifest pinned with the payloads, so persona, model
	// and the compatibility gate all read the revision that is about to run.
	providerpkg.SetActivePakke(pakke)
	// Pins live in user scope, even with a repo install beside them.
	providerpkg.SetActivePakkeUser()
	// Once per pinned revision, or with --verbose: the pin changes rarely.
	if using := fmt.Sprintf("Using agentpakke %s@%s (%s payload).", pakke.Name, rev.SHA, context); artifacts.SeenChanged("staged-pakke-"+resolved.Client, using) || providerpkg.Verbose {
		fmt.Println(dim(using))
	}

	launch, ok := stagedLaunchers[resolved.Client]
	if !ok {
		return true, fmt.Errorf("agentpakke %q declares payloads for %s, but this nav-pilot cannot launch staged payloads for that client\n\n  Upgrade it:  %s",
			pakke.Name, resolved.Client, bold("nav-pilot upgrade"))
	}
	// After the handover gate: the notice announces a session that is about to
	// start, and this is the last point that can still refuse to start one.
	resolved = maybeModelNudge(resolved, providerpkg.PrimaryAgentFor(resolved.Client, context), dir)
	printModelNotice(resolved)
	beginSession(resolved.Client)
	return true, launch(resolved, providerpkg.StagedLaunch{Dir: dir, PakkeName: pakke.Name, Context: context})
}

// stagedLaunchers is the one list of clients this binary can hand a pinned
// payload tree to.
//
// It is a map rather than a switch because it has a second reader: `nav-pilot
// list` annotates the payload clients it cannot launch, and that annotation has
// to mean the same thing as the refusal above. Keying the listing on
// agentpakke.IsKnownClient instead is what let a `pi` payload be listed without
// a warning and then refuse at launch — IsKnownClient is the wider set of
// clients nav-pilot knows at all, and the clients the warning exists for are
// precisely the ones in the gap. A client gaining a launcher must change one
// list, here.
var stagedLaunchers = map[string]func(ResolvedConfig, providerpkg.StagedLaunch) error{
	"copilot":  providerpkg.LaunchCopilotStaged,
	"opencode": providerpkg.LaunchOpenCodeStaged,
	"pi":       providerpkg.LaunchPiStaged,
}

// pinnedRevision returns the revision this user has pinned for a source, or nil
// when there is none. Nil is the ordinary answer for a Tier 1 install, a
// manifest-less source, and a payload-only source nobody has installed yet.
//
// It reads user scope only, which is where every Tier 2 install records its pin
// (guardPakkeScope refuses the others). The recorded repo must match the
// configured one — otherwise a scope installed from one agentpakke would hand
// its revision to a launch configured for another — and the revision directory
// must actually exist, which is what makes an uninstalled or hand-deleted pin
// fall through to a normal resolve rather than failing.
//
// A manifest that will not load is the one hard failure: [attachPakke]'s
// fail-closed rule applies to the pinned manifest exactly as it does to a fresh
// checkout.
func pinnedRevision(sourceRepo string) (*Source, error) {
	if !pinnable(sourceRepo) {
		// A local path is the author's own working tree and is never pinned, so
		// anything left under its placeholder SHA by an older binary is stale
		// by construction: adopting it would hand back whatever the tree held
		// the first time it was launched.
		return nil, nil
	}
	scope, err := ScopeUser()
	if err != nil {
		return nil, nil //nolint:nilerr // no user scope means no pin, not a launch failure
	}
	state, err := readScopedState(scope)
	if err != nil || state == nil {
		return nil, nil //nolint:nilerr // an unreadable state file is the install commands' error to report
	}
	if state.SourceSHA == "" || !sameSourceRepo(state.SourceRepo, sourceRepo) {
		return nil, nil
	}
	dir := pakkeRevisionDir(state.SourceRepo, state.SourceSHA)
	if _, err := os.Stat(dir); err != nil {
		return nil, nil //nolint:nilerr // nothing materialized under this SHA: resolve as usual
	}

	src := &Source{Dir: dir, SHA: state.SourceSHA, Repo: state.SourceRepo}
	// Claimed here rather than by the caller: everything between naming a
	// revision and starting the client — loading the manifest, the release
	// offer, the exact hash walk — is time another process can prune in, and
	// the claim costs nothing to a caller that goes on to refuse.
	holdRevision(src.Repo, filepath.Base(dir))
	if err := attachPakke(src); err != nil {
		return nil, err
	}
	if src.Pakke == nil {
		return nil, nil // a revision directory without a manifest is not a pin
	}
	// A pin written before per-client records existed upgrades in place on the
	// first launch that reads it: the pinned manifest is in hand here, and it
	// is exactly what pinRevision would have recorded (#544). Best effort — a
	// write that fails leaves the old shape, which the offline refusal treats
	// as "payload possible", never as "no payload".
	if state.PinnedClients == nil {
		state.PinnedClients = payloadClients(src.Pakke)
		_ = writeScopedState(scope, state)
	}
	return src, nil
}

// resolveAndPin is the un-pinned half of the launch: it resolves the source the
// way every launch did before the pin existed, and — when what comes back is a
// payload-only agentpakke declaring this client — pins it before running, so
// this is the last launch that clones anything.
//
// A nil revision means this launch produced none. The bool that comes with it
// is tryPakkeLaunch's "handled": false hands the launch to the legacy path
// (with or without an error of its own), true means the Tier 2 path took it and
// failed closed.
func resolveAndPin(resolved ResolvedConfig) (*Source, bool, error) {
	// Resolving a repo-shaped source clones it. A manifest-less source has
	// nothing to pin and nothing to say, so that launch never touched the
	// source at all before Tier 2 existed; without a memory it would clone on
	// every launch to re-learn an answer it already had.
	// Only a remembered *manifest-less* source skips the resolve. The cache was
	// written when a non-payload tier meant "take the legacy path as Nav's
	// default", so remembering the tier was the whole answer. Since #728 a Tier
	// 1 pakke supplies the persona, and the persona lives in the manifest: a
	// cached TierLayout that skipped the resolve left SetActivePakke uncalled,
	// so the first launch used the pakke and every later one silently fell back
	// to nav-pilot.
	//
	// The cost is a resolve per launch for a source whose manifest declares this
	// client as Tier 1. That is the population that deliberately chose a pakke,
	// and getting their own persona is what they chose it for. A manifest-less
	// source, which is everyone else with a custom source, still skips.
	//
	// --payload-context is exempt on purpose: it asks about payloads the
	// manifest declares, which only the manifest can answer.
	if resolved.PayloadContext == "" {
		if tier, ok := cachedTier(resolved.Source, resolved.Client); ok && tier == agentpakke.TierUnknown {
			return nil, false, nil
		}
	}

	// The CLI's source funnel: applies source precedence and attaches the
	// schema-validated manifest.
	//
	// A *fetch* failure lands before the tier gate, so nothing yet says this
	// launch is Tier 2 — the source may well declare no payloads at all. Being
	// offline, or having a stale repo name in config, must therefore not block
	// a launch that worked before Tier 2 staging existed: warn and take the
	// legacy path, as EnsureOpenCodeNavContext has always done.
	//
	// A manifest-validation failure arrives through the same error return but
	// is the opposite case: the source was fetched, and what it ships says this
	// nav-pilot must not run it (attachPakke's fail-closed rule, A3). Degrading
	// there would inject the user's own ~/.copilot into a launch the pakke
	// author never sanctioned, behind a stderr warning the client TUI wipes off
	// the screen — and would silently strand every older binary the day a pakke
	// adopts contract major 2. errUnusableManifest separates the two.
	//
	// The cache decides between them for the third case: a fetch failure over a
	// source an earlier launch already resolved to TierPayload. "Nothing yet
	// says this launch is Tier 2" is true of a source nav-pilot has never seen;
	// it is not true here, because rememberTier wrote TierPayload for exactly
	// this source and client. Warning and taking the legacy path there is the
	// same silent downgrade mixedPakkeRefusal and errUnusableManifest exist to
	// refuse, so it fails closed instead.
	//
	// With a cached manifest to fall back on, the fetch gets a short deadline:
	// an unreachable github.com otherwise holds the launch for git's 75 s
	// connect timeout before the fallback below can answer.
	//
	// A remote source is read from the checkout in ~/.nav-pilot/sources that
	// an earlier launch fetched, and the next one is fetched while the session
	// runs (#1235). The manifest decides the tier and the refusals above, so
	// the copy has an age limit: older than sourceMaxAge, the launch waits for
	// a new one as it did for every launch before.
	cached, hasCache := readSourceCache(resolved.Source)
	src, refresh, err := func() (*Source, func(context.Context), error) {
		if hasCache {
			defer func(d time.Duration) { source.FetchTimeout = d }(source.FetchTimeout)
			source.FetchTimeout = cachedFetchTimeout
		}
		return resolveForLaunch(resolved.Source)
	}()
	refreshSourceDuringSession(refresh)
	if err != nil {
		if errors.Is(err, errUnusableManifest) {
			return nil, true, err
		}
		// The pin state answers first (#544). It is durable — written by
		// install, sync --apply and auto-pin, with no TTL — where the tier
		// cache is a heuristic only a resolving launch ever writes, so gating
		// the refusal on the cache alone left three ordinary offline paths
		// downgrading silently: a pin hand-deleted after the cache expired, an
		// installed source that never launch-resolved, and a second client on
		// a source only the first client had resolved. Per client, because the
		// pin is per source while payloads are per client: a pakke can declare
		// a payload for one client and nothing for another, and for the other
		// the legacy path is the right answer, not a refusal.
		if clients, pinned := pinnedPayloadClients(resolved.Source); pinned {
			if clients == nil {
				// A pin from before per-client records. Whether this client
				// had a payload staged is unknowable offline, and trusting
				// silence would discard the pin — the defect class this exists
				// to remove — so it refuses, and the pin upgrades in place on
				// the first launch or sync that can read the manifest.
				return nil, true, unresolvablePinRefusal(resolved, err)
			}
			if slices.Contains(clients, resolved.Client) {
				return nil, true, unresolvablePayloadRefusal(resolved, err)
			}
			// The pin staged nothing for this client: legacy is correct for
			// it, exactly as it is when the revision is on disk and the pinned
			// manifest declares no payload for it. Fall through to the warning.
		}
		if tier, ok := cachedTier(resolved.Source, resolved.Client); ok && tier == agentpakke.TierPayload {
			// Secondary signal, for a payload source that resolved but never
			// pinned (a mixed pakke, or an auto-pin refused over a foreign
			// install): the pin state has nothing on it, but a launch this
			// recent still knows legacy would be a downgrade.
			return nil, true, unresolvablePayloadRefusal(resolved, err)
		}
		// A Tier 1 source this launch fetched before, and still has the manifest
		// of: run it from that copy. The refusal below exists so a launch never
		// swaps in a *different* pakke (#795); an older revision of the same one
		// is not that, and the Tier 1 content itself is already installed in
		// the scope. The manifest is parsed again, so a copy this binary cannot
		// use falls through to the refusal rather than launching.
		if hasCache {
			if m, perr := agentpakke.Parse(cached.Manifest); perr == nil && m.Tier(resolved.Client) == agentpakke.TierLayout {
				fmt.Fprintf(os.Stderr, "%s %s.\n  Using the copy of %s fetched %s (%s, %s). It updates on the next launch that reaches the network.\n",
					yellow("⚠"), strings.SplitN(err.Error(), "\n", 2)[0], resolved.Source, cached.FetchedAt.Local().Format("2006-01-02 15:04"), ageText(time.Since(cached.FetchedAt)), shortSHA(cached.SHA))
				providerpkg.SetActivePakke(m)
				return nil, false, payloadContextUnsupported(resolved, resolved.Source)
			}
		}
		// A *foreign* Tier 1 source this client has resolved before. Falling
		// through would launch Nav's own persona under a configuration that
		// asked for someone else's, which #779 rules out: "Ingen stille bytte
		// av kilde eller Tier 1-fallback." The user configured a pakke, and a
		// different pakke is not a degraded version of it (#795).
		//
		// The built-in source is excluded on purpose. navikt/copilot declares
		// copilot and opencode as Tier 1, so keying on the tier alone would
		// refuse the default configuration whenever the network is down — and
		// there the fallback is not a substitution: the persona legacy launches
		// is the one that source ships. Refusing it would take away a launch
		// that works, which is the opposite of what #795 asks for.
		if !sameSourceRepo(resolved.Source, defaultSourceRepo) {
			tier, cached := cachedTier(resolved.Source, resolved.Client)
			// The tier cache expires after a few hours and a repo-scope install
			// never writes it, so it cannot carry this alone. The installed
			// state is durable evidence of the same fact: a scope whose
			// recorded source is this one, holding materialized content rather
			// than a pin, was a Tier 1 install of it.
			if (cached && tier == agentpakke.TierLayout) || installedLayoutSource(resolved.Source) {
				return nil, true, unresolvableLayoutRefusal(resolved, err)
			}
		}
		fmt.Fprintf(os.Stderr, "%s Could not resolve source %s: %v — launching without agentpakke context.\n",
			yellow("⚠"), resolved.Source, err)
		return nil, false, payloadContextUnsupported(resolved, resolved.Source)
	}
	defer src.Cleanup()

	tier := agentpakke.TierUnknown
	if src.Pakke != nil {
		tier = src.Pakke.Tier(resolved.Client)
	}
	rememberTier(resolved.Source, resolved.Client, tier)
	// Once per revision: the checkout a launch reads now is usually the one
	// the last launch read, and rewriting would date an old copy today.
	if tier == agentpakke.TierLayout && (!hasCache || cached.SHA != src.SHA) {
		writeSourceCache(resolved.Source, src)
	}
	// --persona is only meaningful for a Tier 1 launch, where the client entry
	// carries the roster. Tier 2 takes its persona from the payload manifest,
	// and a manifest-less source has no roster at all. Both used to ignore the
	// flag silently, which is the failure mode this flag exists to remove: the
	// user asks for one agent and gets another without being told.
	if resolved.Persona != "" && tier != agentpakke.TierLayout {
		return nil, true, fmt.Errorf(
			"--persona %q: %s is not a Tier 1 agentpakke for %s, so it declares no agents to choose between",
			resolved.Persona, resolved.Source, resolved.Client)
	}
	if err := mixedPakkeRefusal(src.Pakke, resolved.Client); err != nil {
		return nil, true, err
	}
	if tier == agentpakke.TierLayout {
		// Tier 1 takes the legacy materialization path, but it must take it as
		// *this* pakke (#728). Before, the manifest was validated, the install
		// succeeded, and then launch ran the built-in default anyway: a team's
		// own primaryAgents were never selectable, and `export opencode`
		// demoted them to subagents. docs/README.agentpakke.md promises the
		// opposite, and the promise is the whole point of declaring a roster.
		//
		// The invariant SetActivePakke carries is that the manifest declares
		// this client, which Tier() establishing TierLayout already means: it
		// is derived from the client's own entry.
		providerpkg.SetActivePakke(src.Pakke)
		// Still the same answer about --payload-context as before: a Tier 1
		// pakke has no pre-built payloads, and asking for one is an error
		// whether or not its persona is now in use.
		return nil, false, payloadContextUnsupported(resolved, resolved.Source)
	}
	if tier != agentpakke.TierPayload {
		// Manifest-less, or Tier 2 for a client this pakke does not declare:
		// exactly today's path, built-in default agentpakke still active.
		return nil, false, payloadContextUnsupported(resolved, resolved.Source)
	}

	// Past the tier gate the launch is Tier 2 and fails closed: it never
	// degrades to the legacy path with the user's own ~/.copilot injected.
	rev, err := autoPin(src, resolved.Client)
	return rev, true, err
}

// autoPin materializes and records a pin for a payload-only source that has
// never been installed, so the launch it is part of is the last one to resolve.
//
// Materializing without recording the pin is not an option: the next launch
// would clone again and the pin would never take. Which is exactly why an
// install already in this scope is refused rather than overwritten — writing
// the pin replaces that state, and [pinRevision] removes the files it tracked
// and the revisions it left. An explicit install is the consent for that; a
// launch has no consent gesture at all, so it stops and names the command that
// does.
//
// client is the client being launched. The tier gate in [resolveAndPin] ran on
// the resolved revision; a first pin can start on a release instead, which is
// held to the same gate before it is pinned.
func autoPin(src *Source, client string) (*Source, error) {
	scope, err := ScopeUser()
	if err != nil {
		return nil, fmt.Errorf("locating your user scope to pin agentpakke %q: %w", src.Pakke.Name, err)
	}

	// A local path is never pinned: it is re-materialized every launch, so an
	// edit to the working tree shows up on the next one. Nothing is recorded,
	// so nothing in this scope is replaced and the guard below does not apply.
	//
	// The prune is not optional here. A git-backed working tree resolves to its
	// short HEAD, so every commit its author launches from lands under a new
	// revision directory — and nothing else would ever remove them: the prune's
	// other caller is [pinRevision], which a local source never reaches, and
	// uninstall keys on a state entry a local source never writes. Only the
	// revision this launch is about to hand over survives.
	//
	// A running session can be reading the revision this one is about to
	// rebuild — a local source is rebuilt in place on every launch, and its
	// payload directory is a live session's OPENCODE_CONFIG_DIR — which is why
	// [materializeRevision] renames the old tree aside instead of removing it.
	//
	// That covers a rebuild of the same SHA. It does not cover a moved one, and
	// a local source resolves to the working tree's HEAD, so an author who
	// commits between two launches gets a second SHA and a prune that used to
	// keep only the new one (#703). The previous revision is kept too, which is
	// the rule pinned sources already have: a session survives one update, and
	// only a second one pulls the tree out from under a very old session.
	if !pinnable(src.Repo) {
		previous := previousRevision(src.Repo, src.SHA)
		revDir, err := materializeRevision(src)
		if err != nil {
			return nil, err
		}
		// Before the prune, not after: this one names the new revision itself,
		// but a prune in another process running in the same moment does not.
		holdRevision(src.Repo, filepath.Base(revDir))
		prunePakkeRevisions(src.Repo, filepath.Base(revDir), previous)
		return &Source{Dir: revDir, SHA: src.SHA, Repo: src.Repo, Pakke: src.Pakke}, nil
	}

	// First launch: nothing is pinned in user scope yet. A pin that exists with
	// its revision gone is not a first launch, and keeps today's handling below.
	firstPin := true
	if state, err := readScopedState(scope); err == nil && state != nil {
		firstPin = state.SourceSHA == ""
		// Files would be orphaned by the zero-item pin that replaces them, and
		// a recorded pin on another source has whole materialized revision
		// trees behind it that pinRevision removes. Either way a launch would
		// be deleting content it was never asked to delete.
		//
		// This is len(Files) and not [installsContent], and the difference is
		// deliberate: the two are answering different questions. pinnedState
		// asks whether a state *is* a pin, and an ignore marker leaves it one.
		// This asks whether writing a pin here would destroy something the user
		// chose, and an ignore marker is exactly that — a deliberate choice,
		// recorded nowhere else. The sequence is reachable: pin, `nav-pilot
		// ignore <item> --user`, then the revision directory goes (hand-deleted,
		// or a pakker/ wipe). The next launch finds no pin and lands here, and
		// under the looser test it would materialize, write a fresh zero-item
		// state and drop the markers without a word. So it refuses and names
		// `install`, which discards them too — but only because the user asked.
		foreign := !sameSourceRepo(state.SourceRepo, src.Repo)
		if len(state.Files) > 0 || (foreign && state.SourceSHA != "") {
			return nil, fmt.Errorf(
				"launching from agentpakke %q means pinning it for your user, but %s is already installed from %s.\n"+
					"nav-pilot will not remove another agentpakke's files or pinned revisions as a side effect of a launch.\n\n"+
					"  Switch to it deliberately:  %s",
				src.Pakke.Name, bold(state.Collection), bold(sourceLabelForRepo(state.SourceRepo)),
				bold("nav-pilot install --user "+src.Pakke.Name))
		}

		// A pin that follows stable releases moves only to a release (#779). A
		// launch resolves the default branch, so re-pinning here — the
		// revision directory gone, say — swapped the release for HEAD and
		// dropped the subscription without a word. sync restores the release.
		if _, follows := releaseClaim(state); follows && !foreign && !sameSHA(state.SourceSHA, src.SHA) {
			return nil, fmt.Errorf(
				"%s follows stable releases and is pinned at %s, but this launch resolved the default branch at %s.\n"+
					"nav-pilot will not replace a release pin with the default branch as a side effect of a launch.\n\n"+
					"  Restore the pinned release:  %s",
				bold(state.Collection), shortSHA(state.SourceSHA), shortSHA(src.SHA),
				bold("nav-pilot sync --user --apply"))
		}
	}

	// The first pin starts on the newest stable release, like install (#779).
	var release *pakkeRelease
	if firstPin {
		relSrc, rel, err := releaseStart(src, false) // a first pin replaces no pin
		if err != nil {
			return nil, err
		}
		if relSrc != src {
			defer relSrc.Cleanup()
		}
		src, release = relSrc, rel
		if release != nil && src.Pakke.Tier(client) != agentpakke.TierPayload {
			return nil, fmt.Errorf(
				"%s %s (%s) ships no pre-built payload for %s, which this launch needs; nothing was pinned.\n\n"+
					"  Pin a revision deliberately:  %s",
				src.Pakke.Name, release.Version, release.Tag, client,
				bold("nav-pilot install --user --ref <branch|sha> "+src.Pakke.Name))
		}
	}

	// A launch has no JSON mode: everything it prints is for a person.
	revDir, err := pinRevision(scope, src, release, false, false)
	if err != nil {
		return nil, err
	}
	// Claimed the moment the pin names a directory, for the same reason the
	// local branch above claims before pruning: everything after this point is
	// time another process can prune in.
	holdRevision(src.Repo, filepath.Base(revDir))
	pinned := src.SHA
	if release != nil {
		pinned = release.label(src.SHA)
	}
	fmt.Printf("%s Pinned %s at %s — future launches use the local copy; %s updates it.\n",
		green("✓"), bold(src.Pakke.Name), pinned, bold("nav-pilot sync"))
	return &Source{Dir: revDir, SHA: src.SHA, Repo: src.Repo, Pakke: src.Pakke}, nil
}

// unresolvablePayloadRefusal refuses a launch of a source a previous launch
// already learned declares pre-built payloads for this client, when this launch
// cannot resolve it and has no pinned revision to fall back on: offline with
// the revision directory gone, but equally a repo that was renamed or deleted,
// a source identifier that no longer parses, or credentials that stopped
// working. The branch keys on the resolve failing, not on why, so the message
// says that and hands the resolve error's own text straight through — for
// anything but the offline case that text is the only thing naming the real
// problem, and the legacy fallback this replaces at least printed it.
//
// The legacy path is not an option here for the same reason it is not one past
// the tier gate: it would materialize the user's own ~/.copilot into a launch
// the manifest reserves for a verified payload tree, and say so only in a
// stderr warning the client TUI wipes off the screen. The remembered tier is
// what makes this knowable before the resolve succeeds.
//
// The two commands named recover this differently. sync rebuilds the missing
// revision behind a pin that is still recorded, and can only do that once the
// source resolves — which is a condition on the source, not on the network, and
// is worded that way. Clearing the source is a local config write with no
// condition at all: it empties resolved.Source, which tryPakkeLaunch
// short-circuits on before resolving anything, so the next launch takes the
// built-in default immediately, offline or not.
// unresolvableLayoutRefusal is the Tier 1 half of the same rule the payload
// refusal enforces: what cannot be resolved is not silently replaced. The
// remedies differ because a Tier 1 scope has already materialized its files —
// the agents are on disk, only the manifest that names the persona is out of
// reach — so retrying and dropping the source are both real answers, while
// rebuilding a revision is not.
func unresolvableLayoutRefusal(resolved ResolvedConfig, cause error) error {
	return fmt.Errorf(
		"source %s is an agentpakke for %s, and nav-pilot could not resolve it: %w.\n"+
			"Nothing was launched — running it as before would start the built-in agent under a configuration that asked for this one.\n\n"+
			"  Retry once the source resolves, or if you are offline, reconnect.\n"+
			"  Or go back to the built-in agentpakke:  %s",
		bold(resolved.Source), resolved.Client, cause,
		bold(`nav-pilot config set source ""`))
}

func unresolvablePayloadRefusal(resolved ResolvedConfig, cause error) error {
	return fmt.Errorf(
		"source %s declares pre-built payloads for %s, and nav-pilot could not resolve it: %w.\n"+
			"Nothing was launched — running it as before instead would materialize your own ~/.copilot into a launch the agentpakke reserves for a verified payload tree.\n\n"+
			"  Rebuild the pinned revision, once the source resolves:  %s\n"+
			"  Or go back to the built-in agentpakke:                  %s",
		bold(resolved.Source), resolved.Client, cause,
		bold("nav-pilot sync --apply"),
		bold(`nav-pilot config set source ""`))
}

// pinnedPayloadClients is the per-client half of the pin state: the clients
// the pinned revision staged payloads for, and whether this user's scope pins
// the source at all. A nil slice under pinned=true is a pin written before
// per-client records existed (#544) — callers must treat it as "payload
// possible", never as "no payload".
//
// It mirrors pinnedRevision's reads (user scope, matching repo) but keys on
// [pinnedState] rather than on the revision directory: it exists precisely for
// the launches where that directory is gone, and a Tier 1 install — which also
// records a source and a SHA — must not trip it, because its content is in the
// user's own ~/.copilot and the legacy path is its correct launch.
func pinnedPayloadClients(sourceRepo string) ([]string, bool) {
	if !pinnable(sourceRepo) {
		return nil, false
	}
	scope, err := ScopeUser()
	if err != nil {
		return nil, false //nolint:nilerr // no user scope means no pin, not a launch failure
	}
	state, err := readScopedState(scope)
	if err != nil {
		return nil, false //nolint:nilerr // an unreadable state file is the install commands' error to report
	}
	if !pinnedState(state) || !sameSourceRepo(state.SourceRepo, sourceRepo) {
		return nil, false
	}
	return state.PinnedClients, true
}

// unresolvablePinRefusal is [unresolvablePayloadRefusal] for a pin that
// predates per-client records: the state says a revision was pinned for this
// source and the revision is gone, but not which clients it staged payloads
// for, so the message claims exactly what is known and no more. The way out is
// the same pair of commands, for the same reasons.
func unresolvablePinRefusal(resolved ResolvedConfig, cause error) error {
	return fmt.Errorf(
		"your user scope pins a revision of source %s, the pinned revision is missing from disk, and nav-pilot could not resolve the source to learn whether it staged payloads for %s: %w.\n"+
			"Nothing was launched — running it as before instead could materialize your own ~/.copilot into a launch the agentpakke reserves for a verified payload tree.\n\n"+
			"  Rebuild the pinned revision, once the source resolves:  %s\n"+
			"  Or go back to the built-in agentpakke:                  %s",
		bold(resolved.Source), resolved.Client, cause,
		bold("nav-pilot sync --apply"),
		bold(`nav-pilot config set source ""`))
}

// sourceLabelForRepo names a recorded source repo in user-facing messages,
// falling back to the default source for an install that predates source
// tracking — which is where it must have come from.
func sourceLabelForRepo(repo string) string {
	if repo == "" {
		return defaultSourceRepo
	}
	return repo
}

// mixedPakkeRefusal refuses a launch of a payload-bearing client belonging to a
// pakke that also ships a layout, and returns nil for every other shape.
//
// Pinning does not cover mixed pakker this release: a pin replaces the scope's
// state with a zero-item entry, which would throw away the record of the Tier 1
// files that same pakke's install wrote. The alternative — quietly taking the
// legacy path — is worse than refusing: the client's manifest declares a
// verified payload, and materializing Tier 1 content into its config instead is
// a downgrade the user never sees. So this fails closed, like every other Tier
// 2 refusal.
func mixedPakkeRefusal(pakke *agentpakke.Manifest, client string) error {
	if pakke == nil || pakke.Layout == nil || pakke.Tier(client) != agentpakke.TierPayload {
		return nil
	}
	return fmt.Errorf(
		"agentpakke %q declares pre-built payloads for %s and a Tier 1 layout, and nav-pilot cannot pin a revision of a pakke that ships both.\n"+
			"Nothing was launched — running it as Tier 1 instead would silently materialize layout content into %s's config in place of the payload the manifest declares.\n\n"+
			"  Launch a client the pakke declares no payload for, which uses the layout:  %s\n"+
			"  Or ask the agentpakke to split the payloads out, and tell us you need this: %s",
		pakke.Name, client, client,
		bold("nav-pilot --client <other>"),
		bold("https://github.com/navikt/copilot/issues"))
}

// payloadContextUnsupported turns an explicit --payload-context into an error
// when the launch resolves to the legacy path. Ignoring the flag silently would
// mask what the user asked for, the same policy unknown config keys get.
func payloadContextUnsupported(resolved ResolvedConfig, label string) error {
	if resolved.PayloadContext == "" {
		return nil
	}
	return fmt.Errorf("--payload-context requires an agentpakke with pre-built payloads; source %s declares none for client %s",
		label, resolved.Client)
}

// declaredContexts lists a client's payload context ids, sorted.
func declaredContexts(m *agentpakke.Manifest, client string) []string {
	entry, ok := m.Client(client)
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(entry.Payloads))
	for id := range entry.Payloads {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// ─── tier memory ─────────────────────────────────────────────────────────────
//
// The launch path caches a *decision* — which tier a source declares for a
// client, and when that was learned — never content. A miss, a stale entry, an
// unreadable or corrupt file all mean "resolve the source as usual"; none of
// them may be read as "assume legacy".

// Since the pin landed, the path this cache serves on the happy day is a custom
// source that resolves to Tier 1 or ships no manifest. tryPakkeLaunch still
// runs for it — the gate above is an empty-source check, not a tier check —
// purely to learn a tier it will not act on, and without the cache that is a
// `git clone --depth 1` on every launch. Everything payload-shaped is normally
// answered by the pin before the cache is consulted, and a first launch pins
// rather than caching an answer it will not need again.
//
// The remembered TierPayload answer is not dead weight, though. It is the only
// thing left saying "this is Tier 2" on the one launch where the pin is gone
// and the source cannot be reached, and [unresolvablePayloadRefusal] reads it
// there to refuse instead of degrading to legacy.
//
// There are therefore two read sites, and they ask opposite questions: the gate
// in resolveAndPin skips the resolve on a remembered non-payload answer, and
// the fetch-failure branch below it refuses on a remembered payload answer.
//
// Deletion trigger: when Tier 1 installs pin too (the default agentpakke
// becoming navikt/copilot), the last caller goes and this file goes with it.
//
// tierCacheTTL bounds how long a remembered tier is trusted. A pakke that
// changes tier — Tier 1 adopting payloads, or dropping them — must be picked up
// without the user knowing a cache exists, and six hours means at worst one
// working day's delay while a burst of launches costs a single clone.
//
// ponytail: an arbitrary-but-bounded number, not a measured one. Nothing was
// timed to pick it; it is short enough that a stale answer self-corrects the
// same day and long enough that a normal day's launches do not re-clone.
// Shorten it if tier changes turn out to need faster pickup.
const tierCacheTTL = 6 * time.Hour

// tierCachePath is ~/.nav-pilot/tier-cache.json, a sibling of config.toml and
// of pakkerRoot(). It is nav-pilot's own state, not an OS cache directory that
// may be swept between launches; NAV_PILOT_CONFIG relocates it too.
func tierCachePath() string {
	return filepath.Join(filepath.Dir(configPath()), "tier-cache.json")
}

type tierCacheEntry struct {
	Tier      int       `json:"tier"`
	LearnedAt time.Time `json:"learnedAt"`
}

// tierCacheKey names the source as well as the client, so changing `source`
// asks a question this cache has never been asked before rather than inheriting
// the old source's answer.
func tierCacheKey(source, client string) string { return source + "\x00" + client }

// tierCacheable reports whether a source is worth remembering. Only repo-shaped
// sources are: an absolute path resolves with a stat and no clone, so there is
// nothing to save, and a developer editing the manifest in their own checkout
// must see the change on the next launch.
func tierCacheable(source string) bool {
	return source != "" && !filepath.IsAbs(source)
}

// cachedTier returns a remembered tier and whether it may be trusted.
func cachedTier(source, client string) (int, bool) {
	if !tierCacheable(source) {
		return agentpakke.TierUnknown, false
	}
	data, err := os.ReadFile(tierCachePath())
	if err != nil {
		return agentpakke.TierUnknown, false
	}
	var cache map[string]tierCacheEntry
	if err := json.Unmarshal(data, &cache); err != nil {
		return agentpakke.TierUnknown, false
	}
	entry, ok := cache[tierCacheKey(source, client)]
	if !ok {
		return agentpakke.TierUnknown, false
	}
	// Well-formed JSON is not a trustworthy answer. A tier no nav-pilot writes
	// (a hand-edited file, or a future binary with other tier semantics) would
	// be neither TierPayload nor a known legacy tier, and the launch would skip
	// the resolve and run legacy for a source that declares a payload. A
	// learnedAt in the future — clock stepped back, or skew when it was written
	// — makes the age negative, so the entry would outlive the TTL until
	// wall-clock catches up. Both resolve normally, exactly like a corrupt file.
	switch entry.Tier {
	case agentpakke.TierUnknown, agentpakke.TierLayout, agentpakke.TierPayload:
	default:
		return agentpakke.TierUnknown, false
	}
	if age := time.Since(entry.LearnedAt); age < 0 || age > tierCacheTTL {
		return agentpakke.TierUnknown, false
	}
	return entry.Tier, true
}

// rememberTier records what a resolve just learned. Every failure is silent: a
// cache that cannot be written costs a clone next launch and nothing else.
func rememberTier(source, client string, tier int) {
	if !tierCacheable(source) {
		return
	}
	cache := map[string]tierCacheEntry{}
	if data, err := os.ReadFile(tierCachePath()); err == nil {
		if err := json.Unmarshal(data, &cache); err != nil {
			cache = map[string]tierCacheEntry{}
		}
	}
	cache[tierCacheKey(source, client)] = tierCacheEntry{Tier: tier, LearnedAt: time.Now()}
	data, err := json.Marshal(cache)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(tierCachePath()), 0o755); err != nil {
		return
	}
	_ = os.WriteFile(tierCachePath(), data, 0o644)
}

// printModelNotice names the model this launch resolved to and where it came
// from. A user could otherwise start a session with no idea which model was
// about to bill them, since the model can come from a config file, a flag or an
// agentpakke declaration and nothing said so.
//
// Two call sites rather than one, because the funnel has two exits: Tier 2
// launches from inside tryPakkeLaunch, and its notice has to come after
// SetActivePakke or it would read the wrong pakke's declaration, and after the
// handover gate or it would announce a launch that is then refused. Tier 1
// prints from launchClient, just before the client starts.
//
// One line, on stderr, and only with a terminal, so scripted and piped runs are
// byte-identical to what they were.
func printModelNotice(resolved ResolvedConfig) {
	if !isInteractive() {
		return
	}
	const retirementKey = "retired-copilot-model"
	if model := domain.ReplaceRetiredCopilotModel(resolved.Model); model != resolved.Model {
		id := strings.TrimPrefix(model, domain.OpenCodeProviderPrefix)
		command := "nav-pilot config set model " + id
		if resolved.ModelFromFlag {
			command = "nav-pilot --model " + id
		}
		notice := fmt.Sprintf("Nav-pilot bruker %s i stedet for %s. Oppdater modellvalget: %s", id, strings.TrimPrefix(resolved.Model, domain.OpenCodeProviderPrefix), command)
		if providerpkg.SeenChanged(retirementKey, notice) {
			fmt.Fprintln(os.Stderr, dim(notice))
		}
		return
	}
	providerpkg.SeenChanged(retirementKey, "")
	// Once per model and origin, or with --verbose: the model is said when
	// it changes, not before every session.
	if notice := providerpkg.ResolvedModelNotice(resolved.Client, resolved); notice != "" &&
		(providerpkg.SeenChanged("session-model-"+resolved.Client, notice) || providerpkg.Verbose) {
		fmt.Fprintln(os.Stderr, dim(notice))
	}
}

// installedLayoutSource reports whether some installed scope records this source
// as a Tier 1 install — content materialized into the scope rather than a
// payload pin. It is the durable half of the offline check: the tier cache
// expires and a repo-scope install never populates it, so a refusal keyed on
// the cache alone reverts to substituting the built-in agent (#795).
func installedLayoutSource(sourceRepo string) bool {
	if sourceRepo == "" {
		return false
	}
	var scopes []*InstallScope
	if s, err := ScopeUser(); err == nil {
		scopes = append(scopes, s)
	}
	if wd, err := os.Getwd(); err == nil {
		scopes = append(scopes, ScopeRepo(wd))
	}
	for _, scope := range scopes {
		state, err := readScopedState(scope)
		if err != nil || state == nil {
			continue
		}
		if sameSourceRepo(state.SourceRepo, sourceRepo) && !pinnedState(state) {
			return true
		}
	}
	return false
}

// sourceMaxAge is how old the cached checkout of a source may be before a
// launch waits for a new one instead of fetching it in the background.
const sourceMaxAge = 24 * time.Hour

// resolveForLaunch is resolveSource for a launch: a remote source comes from
// the cached checkout ([source.ResolveForLaunchWithin]). refresh is never nil.
// Without a cache directory (unit tests) it is resolveSource.
var resolveForLaunch = func(sourceRepo string) (src *Source, refresh func(context.Context), err error) {
	refresh = func(context.Context) {}
	if source.CacheDir == "" {
		src, err = resolveSource("", sourceRepo)
		return src, refresh, err
	}
	effective, err := sourceRepoFor(sourceRepo)
	if err != nil {
		return nil, refresh, err
	}
	src, refresh, err = source.ResolveForLaunchWithin(effective, Version, sourceMaxAge)
	if err != nil {
		return nil, refresh, err
	}
	return src, refresh, attachPakkeOrCleanup(src)
}

// stopSourceRefresh ends the fetch resolveAndPin started; the launch calls it
// when the session is over. A fetch cut short leaves the cache as it was.
var stopSourceRefresh = func() {}

func refreshSourceDuringSession(refresh func(context.Context)) {
	stopSourceRefresh()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		refresh(ctx)
	}()
	stopSourceRefresh = func() {
		cancel()
		<-done
	}
}

// cachedFetchTimeout is how long a launch waits on the fetch when it has a
// cached manifest to fall back on. Long enough for a shallow fetch on a slow
// link, short enough that being offline is not a wait.
const cachedFetchTimeout = 15 * time.Second

// sourceCacheEntry is the last manifest a launch fetched for a Tier 1 source.
// The manifest is all a Tier 1 launch reads from the source — the agents and
// skills are already installed in the scope — so it is all that is kept.
type sourceCacheEntry struct {
	SHA       string          `json:"sha"`
	FetchedAt time.Time       `json:"fetchedAt"`
	Manifest  json.RawMessage `json:"manifest"`
}

// sourceCachePath is ~/.nav-pilot/source-cache/<owner>-<repo>.json, beside the
// tier cache and named like the revision directories under pakker/.
func sourceCachePath(sourceRepo string) string {
	return filepath.Join(filepath.Dir(configPath()), "source-cache",
		strings.ToLower(strings.ReplaceAll(sourceRepo, "/", "-"))+".json")
}

func readSourceCache(sourceRepo string) (sourceCacheEntry, bool) {
	var e sourceCacheEntry
	if !tierCacheable(sourceRepo) {
		return e, false
	}
	data, err := os.ReadFile(sourceCachePath(sourceRepo))
	if err != nil || json.Unmarshal(data, &e) != nil || len(e.Manifest) == 0 {
		return e, false
	}
	return e, true
}

// writeSourceCache records the manifest a launch just fetched. Best effort, and
// written through a rename so a concurrent launch never reads half a file.
func writeSourceCache(sourceRepo string, src *Source) {
	if !tierCacheable(sourceRepo) {
		return
	}
	manifest, err := os.ReadFile(filepath.Join(src.Dir, agentpakke.ManifestPath))
	if err != nil {
		return
	}
	data, err := json.Marshal(sourceCacheEntry{SHA: src.SHA, FetchedAt: time.Now(), Manifest: manifest})
	if err != nil {
		return
	}
	path := sourceCachePath(sourceRepo)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return
	}
	_, werr := tmp.Write(data)
	if cerr := tmp.Close(); werr != nil || cerr != nil || os.Rename(tmp.Name(), path) != nil {
		os.Remove(tmp.Name())
	}
}

// ageText renders how long ago a copy was fetched, coarsely.
func ageText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	}
}
