package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/navikt/copilot/cli/nav-pilot/internal/agentpakke"
)

// Tier 2 revision pinning (WP4′).
//
// A payload-only agentpakke ships no Tier 1 content, so "installing" it is not
// a matter of copying agents and skills into a scope. What it ships is payload
// trees, and what an install of one produces is a *pinned revision*: every
// declared context of every payload-bearing client, verified and materialized
// once, under a directory named after the source SHA.
//
//	~/.nav-pilot/pakker/<owner>-<repo>/<sha>/
//	├── .nav-pilot/agentpakke.json   the pinned agentpakke manifest
//	├── copilot/full/                a verified payload tree per client × context
//	└── copilot/focused/
//
// Content-addressed naming is what makes the tree safe to keep: a new revision
// is a new directory, so nothing is ever rewritten under a session already
// reading one. It is also why per-launch staging is gone — the launch verifies
// the pinned tree and points the client at it, without cloning or copying
// anything.
//
// The state entry that records the pin carries no files at all: SourceRepo and
// SourceSHA are the whole install. Everything downstream reads that fine —
// `nav-pilot list --installed` prints "Files: 0", and uninstall removes nothing
// before removing the state file.

// pakkerRoot is where pinned revisions live: ~/.nav-pilot/pakker, a sibling of
// config.toml. It follows configPath(), so NAV_PILOT_CONFIG relocates it too.
func pakkerRoot() string {
	return filepath.Join(filepath.Dir(configPath()), "pakker")
}

// pakkeSourceDir holds every kept revision of one source.
//
// The repo id is flattened with "/" → "-", which means a/b-c and a-b/c share a
// directory. Accepted: a collision additionally requires the same SHA, and the
// state entry records the repo the pin was made from, so a launch configured
// for the other source does not read it.
//
// It is also lower-cased, because [sameSourceRepo] folds case for repo ids —
// they are case-insensitive on GitHub — and every guard in the pin path is
// built on that. Naming the directory byte-exact instead makes the two
// disagree: re-casing the configured source id leaves the identity checks
// saying "same install" while the install materializes under a second
// directory, and the first one is then named by nothing — not by the launch or
// uninstall (which key off the state's now re-cased repo), not by the prune
// (which reads the new directory). A local path is left alone: sameSourceRepo
// compares those as the checkout they resolve to, not by folding.
func pakkeSourceDir(repo string) string {
	name := strings.ReplaceAll(repo, "/", "-")
	if !filepath.IsAbs(repo) {
		name = strings.ToLower(name)
	}
	return filepath.Join(pakkerRoot(), name)
}

// pakkeRevisionDir names one immutable revision of one source.
func pakkeRevisionDir(repo, sha string) string {
	return filepath.Join(pakkeSourceDir(repo), sha)
}

// revisionTmpPrefix names an unpublished revision. It is a prefix rather than a
// suffix so the staging tree sorts away from the SHA directories beside it, and
// it is checked in two places: [os.MkdirTemp] writes it, and the prune leaves
// anything wearing it alone.
const revisionTmpPrefix = ".tmp-"

// hasRevisionTmpPrefix reports whether a name wears that prefix.
func hasRevisionTmpPrefix(name string) bool {
	return strings.HasPrefix(name, revisionTmpPrefix)
}

// pinnable reports whether a source can be pinned at all. Only repo-shaped
// sources can.
//
// An absolute path is the agentpakke author's own working tree: it resolves
// with a stat and no clone, and for a non-git directory its "SHA" is the
// literal "unknown". Pinning that would freeze the tree at whatever it held the
// first time it was launched — every later launch would read the stale
// revision, and sync would compare "unknown" against "unknown" and report it up
// to date forever. So a local source is re-materialized every launch instead,
// which is the loop it had before revisions were pinned.
//
// This mirrors tierCacheable's carve-out, for the same reason: a developer
// editing their own checkout must see the change on the next launch.
func pinnable(sourceRepo string) bool {
	return sourceRepo != "" && !filepath.IsAbs(sourceRepo)
}

// materializeRevision builds the revision for src, if a usable one is not
// already there, and returns its directory.
//
// It stages into a sibling temporary directory and publishes with a single
// [os.Rename], so a revision directory either holds every context, verified, or
// does not exist. A crash between the rename and the file data reaching disk is
// the gap that leaves one that exists but is broken, which is why an existing
// revision is verified before it is adopted and rebuilt when it does not hold
// up. Without that a single bad publish wedges every launch of that SHA
// forever: sync reports "up to date", a re-install of the same SHA hands back
// the same broken tree, and only uninstall recovers.
//
// Two processes materializing the same SHA at once is safe: both build their
// own tmp tree, one rename wins, and the loser finds the winner's revision in
// place and adopts it. Both then verify it independently before use.
func materializeRevision(src *Source) (string, error) {
	revDir := pakkeRevisionDir(src.Repo, src.SHA)
	// A pinned revision is adopted if it still verifies. A local source is
	// never pinned and never adopted: its SHA says nothing about the working
	// tree that produced the directory sitting there.
	replace := false
	if pinnable(src.Repo) {
		if _, err := os.Stat(revDir); err == nil {
			if verifyRevision(src, revDir) == nil {
				return revDir, nil
			}
			replace = true
		}
	}

	sourceDir := pakkeSourceDir(src.Repo)
	if err := os.MkdirAll(sourceDir, 0o700); err != nil {
		return "", fmt.Errorf("creating the agentpakke revision root %s: %v", sourceDir, err)
	}
	tmp, err := os.MkdirTemp(sourceDir, revisionTmpPrefix)
	if err != nil {
		return "", fmt.Errorf("creating a staging directory under %s: %v", sourceDir, err)
	}
	if !pinnable(src.Repo) {
		// A local source's SHA is not a tree identity. The working tree is
		// re-staged on every launch, so two launches at the same HEAD — and
		// every launch at all of a non-git directory, whose "SHA" is the
		// literal "unknown" — produce two different trees that used to be
		// published at one path, the second replacing the first. A session
		// reading the first was then holding a directory whose name belonged
		// to somebody else's tree, which is a claim no marker can make good
		// (review of #834).
		//
		// So each materialization is published under its own name, and the
		// directory name becomes the identity: what a session claims, and what
		// the prune deletes by, are then the same thing. The staging tree's
		// own suffix is the unique part, already proven unused by MkdirTemp.
		// Nothing looks a local revision up by SHA — only [pinnedRevision]
		// does that, and it refuses a local source outright.
		revDir = filepath.Join(sourceDir, src.SHA+"-"+strings.TrimPrefix(filepath.Base(tmp), revisionTmpPrefix))
	}

	if err := stageRevision(src, tmp); err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	// Replacing only ever happens now to a pinned revision that failed
	// verification, and the outgoing tree is moved aside rather than removed so
	// that every state the path is observed in is a complete tree: the old
	// revision, then the new one. It is not gone at once — one rename separates
	// them, since exchanging two directories atomically is not portable — but
	// "absent" is a state a reader can retry, and "there but half empty" is one
	// it cannot tell from a broken pakke. os.Rename onto a non-empty directory
	// fails, which is why the old tree has to go somewhere rather than be
	// renamed over.
	//
	// A local source no longer reaches this at all: it publishes each tree
	// under its own name above, so there is nothing at the target to replace.
	// That is what retired the case this aside was first written for (#703),
	// where a second window rebuilt the directory the first was reading.
	//
	// The aside name wears revisionTmpPrefix, so the prune leaves it alone and
	// a hard kill between the two renames leaks it exactly the way a staging
	// tree leaks — the same bounded leak, not a new one.
	//
	// Only a directory this call already found unusable is touched, so the
	// ordinary "not there yet" case cannot disturb a revision another process
	// published while this one was staging.
	aside := tmp + "-old"
	if replace {
		if err := os.Rename(revDir, aside); err != nil {
			os.RemoveAll(tmp)
			return "", fmt.Errorf("moving the outgoing agentpakke revision %s aside: %v", src.SHA, err)
		}
	}
	if err := os.Rename(tmp, revDir); err != nil {
		os.RemoveAll(tmp)
		if verifyRevision(src, revDir) == nil {
			if replace {
				os.RemoveAll(aside) // another process published it first
			}
			return revDir, nil
		}
		// Publishing failed, so the old tree goes back. If putting it back
		// fails too, the revision path is left with nothing at it at all, which
		// is worse than either the state before this call or the one it was
		// aiming for — and it is the one outcome U9 exists to prevent. Nothing
		// here can repair that: both renames are within one directory, so a
		// failure means that directory itself is no longer writable, and a copy
		// would fail for the same reason. So it is reported instead, naming the
		// path that holds the only complete copy left, which is all a user
		// needs to move it back by hand.
		if replace {
			if rollbackErr := os.Rename(aside, revDir); rollbackErr != nil {
				return "", fmt.Errorf(
					"publishing agentpakke revision %s failed (%v), and putting the previous revision back failed too (%v).\n"+
						"%s no longer exists; the previous revision is intact and can be moved back to that path from %s",
					src.SHA, err, rollbackErr, revDir, aside)
			}
		}
		return "", fmt.Errorf("publishing agentpakke revision %s: %v", src.SHA, err)
	}
	if replace {
		os.RemoveAll(aside)
	}
	return revDir, nil
}

// verifyRevision reports whether a revision directory holds everything the
// manifest declares, verified: the pinned agentpakke manifest, and every
// declared context of every payload-bearing client passing the exact hash walk.
//
// It is the same check the launch runs on the one context it is about to hand
// over, applied to the whole revision — which is what lets an install adopt an
// existing revision without lying about having repaired it.
func verifyRevision(src *Source, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, agentpakke.ManifestDir, agentpakke.ManifestFile)); err != nil {
		return fmt.Errorf("the revision carries no pinned agentpakke manifest: %v", err)
	}
	pakke := src.Pakke
	for _, client := range pakke.ClientIDs() {
		if pakke.Tier(client) != agentpakke.TierPayload {
			continue
		}
		for _, context := range declaredContexts(pakke, client) {
			d := filepath.Join(dir, client, context)
			if err := agentpakke.VerifyPayloadExact(d, filepath.Join(d, agentpakke.PayloadManifestFile)); err != nil {
				return fmt.Errorf("the %q payload for %s does not match its manifest: %w", context, client, err)
			}
		}
	}
	return nil
}

// stageRevision fills an unpublished revision directory: the agentpakke
// manifest, then every declared context of every payload-bearing client.
//
// The manifest is pinned with the payloads, at the conventional path, so the
// revision is self-describing once the checkout is gone — attachPakke loads it
// straight off the revision directory, and the launch reads persona, model and
// the compatibility gate from the manifest the payloads were built with rather
// than from whatever the default branch says today.
//
// Every payload-bearing client is materialized, including ones this binary
// cannot launch. Filtering to the launchable ones would be a second client list
// to keep in step with the launch switch, which already errors for a client it
// cannot stage.
func stageRevision(src *Source, dest string) error {
	pakke := src.Pakke
	manifestData, err := os.ReadFile(filepath.Join(src.Dir, agentpakke.ManifestDir, agentpakke.ManifestFile))
	if err != nil {
		return fmt.Errorf("reading the agentpakke manifest to pin it: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dest, agentpakke.ManifestDir), 0o700); err != nil {
		return fmt.Errorf("creating %s in the revision: %v", agentpakke.ManifestDir, err)
	}
	if err := os.WriteFile(filepath.Join(dest, agentpakke.ManifestDir, agentpakke.ManifestFile), manifestData, 0o644); err != nil {
		return fmt.Errorf("pinning the agentpakke manifest: %v", err)
	}

	// ponytail: contexts are materialized independently, so shared bytes are
	// stored once per context; hardlink by digest if the size ever matters.
	for _, client := range pakke.ClientIDs() {
		if pakke.Tier(client) != agentpakke.TierPayload {
			continue
		}
		for _, context := range declaredContexts(pakke, client) {
			payload, ok := pakke.Payload(client, context)
			if !ok {
				continue // unreachable: declaredContexts lists the payload keys
			}
			if _, err := agentpakke.StagePayload(
				filepath.Join(src.Dir, filepath.FromSlash(payload.Path)),
				filepath.Join(src.Dir, filepath.FromSlash(payload.ManifestPath())),
				filepath.Join(dest, client, context),
			); err != nil {
				return fmt.Errorf("staging the %q payload of agentpakke %q for %s: %w",
					context, pakke.Name, client, err)
			}
		}
	}
	return nil
}

// previousRevision names the most recently published revision of a source other
// than current, or "" when there is none.
//
// The pinned path knows what it replaced: it reads the outgoing pin out of
// state and hands both SHAs to [prunePakkeRevisions]. A local source is never
// pinned and writes no state, so the only record of what came before is the
// directory itself, and mtime is the only ordering it carries.
//
// That mtime comes from staging, not from publishing: [os.Rename] moves a
// directory without touching its own mtime (it updates the parent's). Staging
// writes the tree and the rename follows immediately, so the two orders agree
// for every sequence this cares about — a launch, later another launch. They
// would disagree only if a tree were staged long before it was published, which
// nothing here does.
//
// Without this the local path kept exactly one revision, and every launch after
// a commit removed the tree the previous launch is still reading (#703). The
// two-revision rule is not a nicety there; it is the whole of what lets a
// running opencode session survive its author committing.
//
// Ties do not matter: two revisions published in the same mtime tick are both
// old enough that either is a defensible thing to keep.
func previousRevision(repo, current string) string {
	entries, err := os.ReadDir(pakkeSourceDir(repo))
	if err != nil {
		return ""
	}
	var newest string
	var newestAt time.Time
	for _, e := range entries {
		if !e.IsDir() || e.Name() == current || !isRevisionName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if newest == "" || info.ModTime().After(newestAt) {
			newest, newestAt = e.Name(), info.ModTime()
		}
	}
	return newest
}

// prunePakkeRevisions removes every revision of a source except the named ones
// and the ones a live session is reading, which is how two survive by default:
// the current pin and the one it replaced.
//
// The named two are a retention rule and stay at two, because no number fixes
// the problem a number caused: a session lives for hours and both tools release
// several times a day, so any count is one update short of the session that
// outlasts it (#784). What keeps a third revision is evidence instead —
// [heldRevisions] names the ones a nav-pilot process is still holding open for
// a client, and nothing else. Disk is therefore bounded by two revisions per
// source plus one per live session, and a session that dies without releasing
// stops counting at the next prune.
//
// Nothing is deleted unless the hold set is both known and stable: the lock is
// held across the scan and the removals, and an unreadable hold directory
// stops the prune rather than reading as "nothing is running".
//
// It never touches a .tmp-* directory. Those are the staging trees of
// materializations happening right now — a launch racing `sync --apply`, or two
// first launches at different SHAs — and deleting one mid-write either fails
// the other process outright or, if the timing lands between staging and the
// rename, publishes a half-deleted tree as a revision. [materializeRevision]
// removes its own staging tree on every error path, so only a hard kill leaks
// one, and a bounded leak of trees nothing will ever name is strictly cheaper
// than that. Sweeping them on an age rule instead is the TTL this design
// deliberately does not have.
//
// Best effort: pruning is housekeeping, and a revision that will not delete
// must not fail an install that has already succeeded.
func prunePakkeRevisions(repo string, keep ...string) {
	dir := pakkeSourceDir(repo)
	// Held across the scan and the removals. Without it the set of markers is
	// sampled and then acted on, and a launch that publishes its marker in
	// between loses the tree it just chose anyway. A prune that cannot take
	// the lock deletes nothing: reclaiming disk is what is being given up, and
	// the alternative is deleting on evidence that may already be stale.
	unlock, locked := lockSource(repo)
	if !locked {
		return
	}
	defer unlock()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	held, known := heldRevisions(repo)
	if !known {
		return
	}
	keep = append(keep, held...)
	if pruneScannedHook != nil {
		pruneScannedHook()
	}
	for _, e := range entries {
		if !isRevisionName(e.Name()) || slices.Contains(keep, e.Name()) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(dir, e.Name()))
	}
}

// pruneScannedHook runs between the scan and the removals, inside the lock. It
// is a test seam, nil in production, and it exists because the window it sits
// in is the one that has to be proven closed.
var pruneScannedHook func()

// releasePin removes the revisions behind a scope's pin at the one moment they
// stop being reachable: a state that is a pin is about to be replaced by one
// recording installed Tier 1 content.
//
// A pin tracks no files, so its state entry is the only record that the trees
// under ~/.nav-pilot/pakker exist at all. An ordinary Tier 1 install writes
// over it through paths that know nothing about pins, and uninstall — the one
// thing that would otherwise remove them — is gated on the state still being a
// pin. The leak is reached by following nav-pilot's own advice: every Tier 2
// refusal that cannot be resolved automatically names `nav-pilot install
// --user <name>`, and that command takes the ordinary Tier 1 path.
//
// An ignore marker is deliberately not installed content, which is the same
// answer [pinnedState] gives: `nav-pilot ignore` appends a zero-hash entry, and
// a pin carrying one is still a pin to every command that maintains it. Nothing
// has been installed over it, so there is nothing to release — and deleting the
// payload trees a working install launches from would be far worse than leaving
// them, since the launch would then refuse and auto-pin cannot rebuild over a
// state that tracks files at all (see [autoPin], which is stricter here on
// purpose).
func releasePin(scope *InstallScope, next *StateFile) {
	if scope == nil || !scope.IsUser() || !installsContent(next) {
		return
	}
	existing, err := readScopedState(scope)
	if err != nil || !pinnedState(existing) {
		return
	}
	// pinnedState guarantees a non-empty SourceRepo, so this is never
	// pakkeSourceDir(""), the root holding every source's revisions.
	_ = os.RemoveAll(pakkeSourceDir(existing.SourceRepo))
}

// installsContent reports whether a state records at least one file that was
// actually installed, as opposed to an ignore marker.
func installsContent(state *StateFile) bool {
	if state == nil {
		return false
	}
	for _, f := range state.Files {
		if f.Status != fileStatusIgnored {
			return true
		}
	}
	return false
}

// removeStateFiles removes the files a scope's state records, printing one
// line each, and returns how many it removed (or would remove, on a dry run)
// and how many it left behind.
//
// It removes only what nav-pilot still owns. A file whose bytes have changed
// since nav-pilot wrote them is the user's, and taking it with the collection
// it no longer resembles is a silent data loss they never asked for — the same
// rule [removeOrphans] has applied since #615, applied here after the review of
// #729 found this loop removing everything the state named. force is the way
// past it, the flag that already means "overwrite files that differ from
// source".
//
// This is cmdUninstall's removal loop, extracted so the Tier 1 → Tier 2 source
// switch can remove the outgoing install's orphaned files through exactly the
// path uninstall uses. That switch passes force=false: it is a consequence of
// an install, not a removal the user asked for, so a file it cannot claim stays
// on disk as a leftover rather than being lost.
//
// quiet is for a caller writing a JSON document to stdout: the per-file lines
// are suppressed, and a removal that failed goes to stderr rather than being
// lost — it is the one thing here the user cannot afford to miss, and stderr is
// not the stream being parsed.
func removeStateFiles(scope *InstallScope, state *StateFile, dryRun, quiet, force bool) (removed, kept int) {
	warn := func(path string, err error) {
		out := os.Stdout
		if quiet {
			out = os.Stderr
		}
		fmt.Fprintf(out, "  %s Could not remove %s: %v\n", yellow("⚠"), path, err)
	}
	for _, f := range state.Files {
		path := filepath.Join(scope.RootDir, f.Path)

		if !force && !safeToRemove(scope.RootDir, f) {
			kept++
			if !quiet {
				fmt.Printf("  %s %s (differs from what nav-pilot installed, kept)\n", dim("⊘"), f.Path)
			}
			continue
		}

		if dryRun {
			if !quiet {
				fmt.Printf("  %s %s\n", dim("×"), f.Path)
			}
			removed++
			continue
		}

		if strings.HasSuffix(f.Path, "/") {
			if err := removeAllButOrig(path); err != nil && !os.IsNotExist(err) {
				warn(f.Path, err)
				continue
			}
		} else {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				warn(f.Path, err)
				continue
			}
		}
		if !quiet {
			fmt.Printf("  %s %s\n", red("×"), f.Path)
		}
		removed++
	}
	return removed, kept
}

// pinRevision is the whole of a Tier 2 install, without any of its output: it
// validates the source, materializes the revision, records the pin in the
// scope's state and prunes what the pin replaced. It returns the revision
// directory.
//
// The order is load-bearing. State is written only after the rename has
// published a complete revision, so a crash mid-install leaves the previous pin
// intact; every removal — the outgoing install's files, its revision trees,
// the prune — runs only after the state names the new pin (#504 U7). A state
// write that fails therefore loses nothing: the outgoing install is still on
// disk and still recorded. The window that remains is a kill between the write
// and the removals, which leaves the outgoing files behind unrecorded —
// leftovers, not loss, where the old delete-first order made the same
// interruption delete a working install and keep a state that still named it.
//
// [installPakkePin] and the launch path's auto-pin both go through here — there
// is exactly one place payload bytes are written.
//
// It prints one thing of its own — the files an outgoing install leaves behind
// — and takes jsonOutput for it, because two of its three callers can be asked
// for a JSON document on stdout.
//
// release is the stable release src was resolved from, or nil for a pin that
// does not follow releases (#779). A nil release over the same revision keeps
// what the state already said about it: re-materializing a pinned SHA does not
// change which release it is. explicit is an explicit `sync --ref`, a pinning
// choice that clears the claim even over the same revision.
func pinRevision(scope *InstallScope, src *Source, release *pakkeRelease, explicit, jsonOutput bool) (string, error) {
	if err := checkPakkeInstallable(scope, src); err != nil {
		return "", err
	}

	existing, err := readScopedState(scope)
	if err != nil {
		return "", fmt.Errorf("reading state: %w", err)
	}

	revDir, err := materializeRevision(src)
	if err != nil {
		return "", err
	}

	previousPin := ""
	outgoingRevisions := ""
	if existing != nil {
		if sameSourceRepo(existing.SourceRepo, src.Repo) {
			previousPin = existing.SourceSHA
		} else if outgoing := pakkeSourceDir(existing.SourceRepo); existing.SourceRepo != "" && outgoing != pakkeSourceDir(src.Repo) {
			// Switching this scope to a different source: the outgoing
			// revisions go too. A Tier 2 install tracks no files at all, so
			// whole materialized payload trees are what it leaves behind, and
			// neither prune (which only reads the incoming source's directory)
			// nor uninstall (whose state now names the incoming source) would
			// ever reach them again.
			//
			// The empty check is load-bearing: an install predating source
			// tracking records no repo, and pakkeSourceDir("") is the root
			// holding every source's revisions, the new one included. So is the
			// directory comparison: under the accepted "/" → "-" flattening
			// (a/b-c and a-b/c) two different repos share one directory, and
			// removing the outgoing one there would delete the revision this
			// call just materialized.
			outgoingRevisions = outgoing
		}
	}

	state := &StateFile{
		Collection: src.Pakke.Name,
		Version:    src.Version,
		Scope:      scope.Name,
		SourceRepo: src.Repo,
		SourceSHA:  src.SHA,
		// The per-client record is written by the pin itself — install, sync
		// --apply and auto-pin all pass through here — never first by a
		// resolving launch, which is exactly how the tier cache missed the
		// installed-but-never-launched path (#544).
		PinnedClients: payloadClients(src.Pakke),
		InstalledAt:   timeNow().UTC().Format("2006-01-02T15:04:05Z07:00"),
	}
	// #588: the pin replaces the state, not the keys it carried — but only
	// when the state still describes the same source. Switching a scope from
	// repo A to repo B makes A's keys describe nothing: they were written
	// about A's install, and a newer binary reading them off B's state would
	// trust a claim nobody made about B.
	if existing != nil && sameSourceRepo(existing.SourceRepo, src.Repo) {
		state.PreserveUnknownFrom(existing)
	}
	recordRelease(state, existing, src, release, explicit)

	// Lost update (#779). Materializing takes long enough for another install,
	// sync or launch to move this scope's pin, and writing now would put an
	// older revision back over it. No lock: read again, and refuse if it moved.
	if pinWriteHook != nil {
		pinWriteHook()
	}
	current, err := readScopedState(scope)
	if err != nil {
		return "", fmt.Errorf("reading state: %w", err)
	}
	if pinMoved(existing, current) {
		return "", fmt.Errorf("the %s scope's pin changed to %s while %s was being prepared; nothing was recorded. Run the command again",
			scope.Name, pinLabel(current), shortSHA(src.SHA))
	}
	// The durable update choice is about the package, not the revision it was
	// made on, so it outlives every pin this scope writes for that package — an
	// explicit --ref included, which is one revision and not a change of mind
	// about the next release (#781). It is taken from this re-read and not from
	// `existing`: [pinMoved] does not compare it, so a choice made while the
	// revision was being materialized would otherwise be written back to what it
	// was when the command started.
	if current != nil && sameSourceRepo(current.SourceRepo, src.Repo) {
		state.UpdateChoice = current.UpdateChoice
	}
	if err := writeScopedState(scope, state); err != nil {
		return "", fmt.Errorf("writing state: %w", err)
	}
	warnAgentsSkillShadows(os.Stderr, scope, state, jsonOutput)

	// The state this pin replaced was the only record of the files below, so
	// they are removed only now that the pin is safely on disk (#504 U7).
	// That is true whatever source they came from: the same repo dropping its
	// layout and going payload-only orphans them exactly as a switch to
	// another repo does, and a shape change like that must be picked up
	// without a migration. An explicit install (or `sync --apply`) is the
	// consent gesture for removing them; the launch path refuses instead, see
	// [autoPin].
	if existing != nil && len(existing.Files) > 0 {
		// jsonOutput is not cosmetic here: `install --json` and `sync
		// --apply --json` write one JSON document to stdout, and these
		// lines land in front of it.
		if !jsonOutput {
			fmt.Printf("\n%s Removing the files installed from %s:\n", dim("ℹ"), bold(sourceLabelForRepo(existing.SourceRepo)))
		}
		removeStateFiles(scope, existing, false, jsonOutput, false)
		if !jsonOutput {
			fmt.Println()
		}
	}
	if outgoingRevisions != "" {
		_ = os.RemoveAll(outgoingRevisions)
	}

	prunePakkeRevisions(src.Repo, src.SHA, previousPin)
	return revDir, nil
}

// recordRelease writes what a state says about stable releases: the release
// this revision was resolved from, or — when this run resolved none over the
// revision already recorded — what the state said before (#779, #794).
//
// It clears all three fields otherwise, which is what makes it safe over a
// state being updated in place rather than replaced: a claim is about one
// revision, and the revision it was recorded for is about to be another.
// explicit is an explicit --ref, a pinning choice that stops following even
// over the same revision.
//
// Call it before the caller updates SourceSHA: the middle case asks whether
// this run landed on the revision the state already records.
func recordRelease(state, existing *StateFile, src *Source, release *pakkeRelease, explicit bool) {
	switch {
	case release != nil:
		state.PakkeVersion, state.FollowsReleases, state.PakkeVersionSHA = release.Version, true, release.SHA
	case !explicit && existing != nil && sameSourceRepo(existing.SourceRepo, src.Repo) && sameSHA(existing.SourceSHA, src.SHA):
		state.PakkeVersion, state.FollowsReleases, state.PakkeVersionSHA = existing.PakkeVersion, existing.FollowsReleases, existing.PakkeVersionSHA
	default:
		state.PakkeVersion, state.FollowsReleases, state.PakkeVersionSHA = "", false, ""
	}
}

// pinWriteHook is a test seam: when non-nil it runs in [pinRevision] between
// materializing and re-reading the state, the window a concurrent pin lands in.
var pinWriteHook func()

// pinMoved reports whether the pin a state records differs between two reads.
func pinMoved(before, after *StateFile) bool {
	if before == nil || after == nil {
		return (before == nil) != (after == nil)
	}
	return before.SourceRepo != after.SourceRepo || before.SourceSHA != after.SourceSHA ||
		before.FollowsReleases != after.FollowsReleases || before.PakkeVersion != after.PakkeVersion
}

func pinLabel(state *StateFile) string {
	if state == nil {
		return "nothing (the state was removed)"
	}
	return sourceLabelForRepo(state.SourceRepo) + "@" + shortSHA(state.SourceSHA)
}

// payloadClients lists the clients a manifest declares pre-built payloads for,
// sorted. It is what a pin records per client (#544): stageRevision materializes
// exactly these clients, so the list is a faithful record of what was staged —
// not a claim about what the source declares today.
func payloadClients(pakke *agentpakke.Manifest) []string {
	var ids []string
	for _, client := range pakke.ClientIDs() {
		if pakke.Tier(client) == agentpakke.TierPayload {
			ids = append(ids, client)
		}
	}
	slices.Sort(ids)
	return ids
}

// checkPakkeInstallable is everything that must hold before a Tier 2 install
// writes anything: the scope can hold a pin, and the source conforms to its own
// manifest. validatePakkeSource digest-verifies every declared payload, which
// is why nothing downstream needs verification code of its own.
//
// It writes nothing, so a dry run runs it too — a dry run that answers "would
// install" for a source the real install refuses is worse than no dry run.
func checkPakkeInstallable(scope *InstallScope, src *Source) error {
	if err := guardPakkeScope(scope, src); err != nil {
		return err
	}
	if !pinnable(src.Repo) {
		return fmt.Errorf(
			"agentpakke %q is read from the local path %s, which has no immutable revision to pin.\n"+
				"Nothing was installed — a launch re-materializes a local source every time, so your edits are picked up without an install.\n\n"+
				"  Pin it by installing from the repo it is published to:  %s",
			src.Pakke.Name, sourceLabelFor(src),
			bold("nav-pilot install --user --source <owner>/<repo> "+src.Pakke.Name))
	}
	return validatePakkeSource(src)
}

// installRef carries install's explicit --ref for one invocation, the way
// installFrozen carries --frozen: every install entry point reaches
// installPakkePin, and only some of them take the ref.
var installRef string

// installPakkePin installs a payload-only agentpakke: it pins a revision, and
// says so. It is what every install entry point routes a Tier 2 source to.
//
// Without an explicit --ref, a user-scope install of a repo starts on the
// newest stable release when the source publishes one (#779). --frozen, path
// sources and repo scope keep today's behaviour; the last two are refused by
// checkPakkeInstallable before anything is pinned.
func installPakkePin(scope *InstallScope, src *Source, dryRun, jsonOutput bool) error {
	// Here rather than on each path in, for the reason the Tier 1 narrowing
	// sits in [composedContentsFor]: the guard hung on `install <navn>` alone,
	// so `install --all` and the picker took a repo's committed item list past
	// it without a word (#869). Before the switch prompt, because a refusal
	// that arrives after a question is a question that should not have been
	// asked.
	items, err := declaredItemsFor(scope)
	if err != nil {
		return err
	}
	if err := guardDeclaredItems(src, items); err != nil {
		return err
	}

	// The same gate the Tier 1 paths run, here because not every caller comes
	// through them: the user-scope picker routes a payload-only pakke straight
	// here, and [pinRevision] removes the outgoing install's files.
	if !confirmSourceSwitch(scope, src, dryRun, jsonOutput) {
		return errInstallCancelled
	}
	existing, _ := readScopedState(scope) // an unreadable state is pinRevision's error to report
	switchedFrom := sourceSwitch(existing, src.Repo)

	var release *pakkeRelease
	if installRef == "" && !installFrozen && scope.IsUser() && pinnable(src.Repo) {
		_, follows := releaseClaim(existing)
		relSrc, rel, err := releaseStart(src, follows && sameSourceRepo(existing.SourceRepo, src.Repo))
		if err != nil {
			return err
		}
		if relSrc != src {
			defer relSrc.Cleanup()
		}
		src, release = relSrc, rel
	}
	pakke := src.Pakke

	result := func() error {
		doc := withPakkeName(map[string]interface{}{
			"command":    "install",
			"scope":      scope.Name,
			"source_sha": src.SHA,
			"version":    src.Version,
			"installed":  0,
			"dry_run":    dryRun,
		}, pakke.Name)
		if release != nil {
			doc["pakke_version"], doc["follows_releases"] = release.Version, true
		}
		if switchedFrom != "" {
			doc["switched_from"] = switchedFrom
		}
		return outputJSON(doc)
	}

	if dryRun {
		if err := checkPakkeInstallable(scope, src); err != nil {
			return err
		}
		if jsonOutput {
			return result()
		}
		fmt.Printf("%s Would install %s, pinned at %s.\n", dim("→"), bold(pakke.Name), release.label(src.SHA))
		return nil
	}

	if _, err := pinRevision(scope, src, release, installRef != "", jsonOutput); err != nil {
		return err
	}

	// After the pin, so the question is only put for an install that happened
	// (#858). checkPakkeInstallable runs inside pinRevision and refuses a
	// repo-scope pin outright; asking before it would record an answer for a
	// scope that ends up holding nothing.
	noteProposalConsent(scope, src, dryRun, jsonOutput)

	if jsonOutput {
		return result()
	}
	fmt.Printf("%s Installed %s, pinned at %s.\n", green("✓"), bold(pakke.Name), release.label(src.SHA))
	if switchedFrom != "" {
		fmt.Printf("  %s Put %s back with: %s\n", dim("→"), switchedFrom, bold(reinstallCommand(scope, existing)))
	}
	fmt.Println()
	fmt.Println(dim("It ships pre-built payloads rather than files, so nothing was written to ~/.copilot."))
	fmt.Printf("%s %s %s\n", dim("Launches read the pinned revision;"), bold("nav-pilot sync"), dim("updates it."))
	printMCPServerNotice(src)
	return nil
}
