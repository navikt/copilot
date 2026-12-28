#!/usr/bin/env bats
#
# The alert step in pricing-sync.yaml opens, comments on and closes a real
# issue. The script is lifted out of the workflow verbatim, as in
# sync-pr-body.bats, and run against a fake `gh` that applies the real jq
# filters to fixture JSON and logs every write.

WORKFLOW="${BATS_TEST_DIRNAME}/../.github/workflows/pricing-sync.yaml"
TITLE="Synk av modeller og priser trenger oppmerksomhet"

setup() {
  export RUNNER_TEMP="$BATS_TEST_TMPDIR" GH_LOG="$BATS_TEST_TMPDIR/gh.log"
  export RUN_URL="https://example.test/run/1" RESULTS="success success success"
  export PRS="[]" ISSUES FAIL=""
  ISSUES=$(issue 7 "$TITLE" app/github-actions)
  : >"$GH_LOG"
  sed -n '/# alert-script-start/,/# alert-script-end/p' "$WORKFLOW" | sed 's/^          //' >"$BATS_TEST_TMPDIR/alert.sh"
  [ -s "$BATS_TEST_TMPDIR/alert.sh" ]

  mkdir -p "$BATS_TEST_TMPDIR/bin"
  cat >"$BATS_TEST_TMPDIR/bin/gh" <<'GH'
#!/usr/bin/env bash
cmd="$1 $2"
[ "$cmd" != "$FAIL" ] || { echo "HTTP 502" >&2; exit 1; }
case "$cmd" in
  "pr list") data=$PRS ;;
  "issue list") data=$ISSUES ;;
  "label create") exit 0 ;;
  *) printf '%s\n' "$*" >>"$GH_LOG"; exit 0 ;;
esac
while [ $# -gt 0 ]; do
  [ "$1" != "--jq" ] || { jq -r "$2" <<<"$data"; exit; }
  shift
done
exit 1
GH
  chmod +x "$BATS_TEST_TMPDIR/bin/gh"
  PATH="$BATS_TEST_TMPDIR/bin:$PATH"
}

issue() { # number title author
  jq -nc --argjson n "$1" --arg t "$2" --arg a "$3" '[{number: $n, title: $t, author: {login: $a}}]'
}

pr_aged() { # seconds
  jq -nc --argjson s "$1" '[{number: 42, createdAt: (now - $s | floor | todate)}]'
}

alert() { run bash "$BATS_TEST_TMPDIR/alert.sh"; }

@test "closes the alert when all three checks succeeded" {
  alert
  [ "$status" -eq 0 ]
  [ "$(wc -l <"$GH_LOG")" -eq 1 ]
  grep -q '^issue close 7 --comment .*https://example.test/run/1' "$GH_LOG"
}

@test "closes the alert when the sync PR is younger than a day" {
  PRS=$(pr_aged 80000) alert
  grep -q '^issue close 7 ' "$GH_LOG"
}

@test "does nothing when there is no alert to close" {
  ISSUES="[]" alert
  [ "$status" -eq 0 ]
  [ ! -s "$GH_LOG" ]
}

@test "leaves the alert alone when a job was skipped or gave no result" {
  for results in "success skipped success" "success success" ""; do
    RESULTS="$results" alert
    [ "$status" -eq 0 ]
    [ ! -s "$GH_LOG" ]
  done
}

@test "comments and does not close when a job failed or was cancelled" {
  for results in "failure success success" "success success cancelled"; do
    : >"$GH_LOG"
    RESULTS="$results" alert
    [ "$status" -eq 0 ]
    grep -q '^issue comment 7 ' "$GH_LOG"
    ! grep -q '^issue close' "$GH_LOG" || false
  done
}

@test "comments and does not close when a sync PR is older than a day" {
  PRS=$(pr_aged 90000) alert
  [ "$status" -eq 0 ]
  grep -q '^issue comment 7 ' "$GH_LOG"
  ! grep -q '^issue close' "$GH_LOG" || false
}

@test "leaves the alert alone when the PR lookup fails" {
  FAIL="pr list" alert
  [ "$status" -eq 0 ]
  [[ "$output" == *"::warning::Could not look up sync PRs"* ]]
  [ ! -s "$GH_LOG" ]
}

@test "still reports a failed job when the PR lookup fails" {
  FAIL="pr list" RESULTS="failure success success" alert
  [ "$status" -eq 0 ]
  grep -q '^issue comment 7 ' "$GH_LOG"
}

@test "fails without closing when the issue lookup fails" {
  FAIL="issue list" alert
  [ "$status" -ne 0 ]
  [ ! -s "$GH_LOG" ]
}

@test "never closes an issue with another title or author" {
  ISSUES=$(issue 8 "nav-pilot: $TITLE" app/github-actions) alert
  [ ! -s "$GH_LOG" ]
  ISSUES=$(issue 9 "$TITLE" someone) alert
  [ ! -s "$GH_LOG" ]
}

@test "opens an alert when a job failed and none is open" {
  ISSUES="[]" RESULTS="failure success success" alert
  [ "$status" -eq 0 ]
  grep -q "^issue create --title $TITLE " "$GH_LOG"
}
