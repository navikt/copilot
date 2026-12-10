#!/usr/bin/env bash
#
# Tests for drift detection in lint-skills.sh
#
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
LINT_SCRIPT="$SCRIPT_DIR/../scripts/lint-skills.sh"

pass=0
fail=0

assert_exit_code() {
  local expected=$1 actual=$2 name=$3
  if [[ "$actual" -eq "$expected" ]]; then
    pass=$(( pass + 1 ))
    printf '  ✅ %s\n' "$name"
  else
    fail=$(( fail + 1 ))
    printf '  ❌ %s (expected exit %d, got %d)\n' "$name" "$expected" "$actual"
  fi
}

assert_output_contains() {
  local pattern=$1 output=$2 name=$3
  if grep -q "$pattern" <<< "$output"; then
    pass=$(( pass + 1 ))
    printf '  ✅ %s\n' "$name"
  else
    fail=$(( fail + 1 ))
    printf '  ❌ %s (expected output to contain "%s")\n' "$name" "$pattern"
  fi
}

assert_output_not_contains() {
  local pattern=$1 output=$2 name=$3
  if ! grep -q "$pattern" <<< "$output"; then
    pass=$(( pass + 1 ))
    printf '  ✅ %s\n' "$name"
  else
    fail=$(( fail + 1 ))
    printf '  ❌ %s (expected output NOT to contain "%s")\n' "$name" "$pattern"
  fi
}

# Set up a temp repo structure so lint-skills.sh can find its root
setup_test_repo() {
  local tmpdir
  tmpdir=$(mktemp -d)
  git -C "$tmpdir" init --quiet
  mkdir -p "$tmpdir/skills"
  mkdir -p "$tmpdir/scripts"
  cp "$LINT_SCRIPT" "$tmpdir/scripts/lint-skills.sh"
  echo "$tmpdir"
}

create_skill() {
  local repo=$1 name=$2 skill_content=$3 metadata=$4
  local dir="$repo/skills/$name"
  mkdir -p "$dir"
  echo "$skill_content" > "$dir/SKILL.md"
  echo "$metadata" > "$dir/metadata.json"
}

echo "🧪 Drift detection tests"
echo ""

# ── Test 1: All in sync ───────────────────────────────────────────────
echo "Test 1: References in sync (metadata ↔ disk ↔ SKILL.md)"
repo=$(setup_test_repo)
create_skill "$repo" "test-skill" \
'---
name: test-skill
description: Test
---
# Test

See [queries](references/queries.md) for details.
' \
'{"description": "Test", "references": ["references/queries.md"]}'
mkdir -p "$repo/skills/test-skill/references"
echo "# Queries" > "$repo/skills/test-skill/references/queries.md"

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh test-skill 2>&1) || exit_code=$?
assert_exit_code 0 "$exit_code" "exits 0 when in sync"
assert_output_contains "references in sync" "$output" "reports sync status"
rm -rf "$repo"

# ── Test 2: File on disk not in metadata ──────────────────────────────
echo ""
echo "Test 2: File on disk not in metadata (drift)"
repo=$(setup_test_repo)
create_skill "$repo" "drift-skill" \
'---
name: drift-skill
description: Test
---
# Test
' \
'{"description": "Test"}'
mkdir -p "$repo/skills/drift-skill/references"
echo "# Orphan" > "$repo/skills/drift-skill/references/orphan.md"

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh drift-skill 2>&1) || exit_code=$?
assert_exit_code 1 "$exit_code" "exits 1 when file on disk not in metadata"
assert_output_contains "exists on disk but not in metadata" "$output" "reports disk-only file"
rm -rf "$repo"

# ── Test 2b: Bundled file outside references/ not in metadata ─────────
echo ""
echo "Test 2b: Top-level bundled file not in metadata (drift)"
repo=$(setup_test_repo)
create_skill "$repo" "script-skill" \
'---
name: script-skill
description: Test
---
# Test
' \
'{"description": "Test"}'
echo "echo hi" > "$repo/skills/script-skill/run.sh"
echo "# Readme" > "$repo/skills/script-skill/README.md"

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh script-skill 2>&1) || exit_code=$?
assert_exit_code 1 "$exit_code" "exits 1 when bundled script not in metadata"
assert_output_contains "'run.sh' exists on disk but not in metadata" "$output" "reports unlisted script"
assert_output_not_contains "README.md" "$output" "README.md is not a bundled file"
rm -rf "$repo"

# ── Test 3: Metadata lists file that doesn't exist ────────────────────
echo ""
echo "Test 3: Metadata references missing file"
repo=$(setup_test_repo)
create_skill "$repo" "missing-skill" \
'---
name: missing-skill
description: Test
---
# Test
' \
'{"description": "Test", "references": ["references/missing.md"]}'

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh missing-skill 2>&1) || exit_code=$?
assert_exit_code 1 "$exit_code" "exits 1 when metadata file missing from disk"
assert_output_contains "file does not exist" "$output" "reports missing file"
rm -rf "$repo"

# ── Test 4: SKILL.md links to file not in metadata ────────────────────
echo ""
echo "Test 4: SKILL.md links to unreferenced file"
repo=$(setup_test_repo)
create_skill "$repo" "link-skill" \
'---
name: link-skill
description: Test
---
# Test

See [extra](references/extra.md) for more.
' \
'{"description": "Test"}'

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh link-skill 2>&1) || exit_code=$?
# This is a warning, not an error, so exit 0
assert_exit_code 0 "$exit_code" "exits 0 (warning only for SKILL.md link not in metadata)"
assert_output_contains "not in metadata.json references" "$output" "warns about untracked link"
rm -rf "$repo"

# ── Test 5: Skill without references (no drift check needed) ──────────
echo ""
echo "Test 5: Skill without references (skip drift check)"
repo=$(setup_test_repo)
create_skill "$repo" "plain-skill" \
'---
name: plain-skill
description: Test
---
# Test

Just a plain skill with no references.
' \
'{"description": "Test"}'

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh plain-skill 2>&1) || exit_code=$?
assert_exit_code 0 "$exit_code" "exits 0 for plain skill"
assert_output_not_contains "drift" "$output" "no drift messages for plain skill"
assert_output_not_contains "references" "$output" "no reference messages for plain skill"
rm -rf "$repo"

echo ""
echo "🧪 Review contract tests (#810)"

# shellcheck disable=SC2016  # backticks are literal markdown, not command substitution
CONTRACT='## Review contract

Every axis produces at least one finding, or says what it inspected.

- `BLOCK` - a finding that must not ship.
- `CONCERNS` - fix or answer first.
- `CLEAN` - every axis inspected, nothing at either bar.'

# ── Test 6: Review skill without a contract ───────────────────────────
echo ""
echo "Test 6: Review skill without a review contract"
repo=$(setup_test_repo)
create_skill "$repo" "thing-review" \
'---
name: thing-review
description: Test
---
# Test

## Checklist

- [ ] Something
' \
'{"description": "Test"}'

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh thing-review 2>&1) || exit_code=$?
assert_exit_code 1 "$exit_code" "exits 1 when a review skill has no contract"
assert_output_contains "no \"## Review contract\" section" "$output" "names the missing section"
rm -rf "$repo"

# ── Test 7: Contract present but not the last section ─────────────────
echo ""
echo "Test 7: Review contract is not the last section"
repo=$(setup_test_repo)
create_skill "$repo" "trailing-review" \
"---
name: trailing-review
description: Test
---
# Test

$CONTRACT

## Sources

- Somewhere
" \
'{"description": "Test"}'

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh trailing-review 2>&1) || exit_code=$?
assert_exit_code 1 "$exit_code" "exits 1 when the contract is not last"
assert_output_contains "must be the last section" "$output" "says the verdict ends the review"
rm -rf "$repo"

# ── Test 8: Verdict without a forced finding ──────────────────────────
echo ""
echo "Test 8: Verdict defined, but nothing forces a finding"
repo=$(setup_test_repo)
# shellcheck disable=SC2016  # backticks are literal markdown, not command substitution
create_skill "$repo" "toothless-review" \
'---
name: toothless-review
description: Test
---
# Test

## Review contract

- `BLOCK` - a finding that must not ship.
- `CONCERNS` - fix or answer first.
- `CLEAN` - nothing found.
' \
'{"description": "Test"}'

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh toothless-review 2>&1) || exit_code=$?
assert_exit_code 1 "$exit_code" "exits 1 when nothing forces a finding"
assert_output_contains "nothing forces a finding" "$output" "names the missing forcing device"
rm -rf "$repo"

# ── Test 9: Complete contract passes ──────────────────────────────────
echo ""
echo "Test 9: Complete review contract"
repo=$(setup_test_repo)
create_skill "$repo" "good-review" \
"---
name: good-review
description: Test
---
# Test

## Checklist

- [ ] Something

$CONTRACT
" \
'{"description": "Test"}'

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh good-review 2>&1) || exit_code=$?
assert_exit_code 0 "$exit_code" "exits 0 for a complete review contract"
assert_output_contains "review contract ends in a verdict" "$output" "reports the contract as satisfied"
rm -rf "$repo"

# ── Test 10: Gitignored files are not treated as bundled drift ────────
echo ""
echo "Test 10: Gitignored files (.swp, __pycache__) are ignored"
repo=$(setup_test_repo)
printf '*.swp\n__pycache__/\n' > "$repo/.gitignore"
create_skill "$repo" "ignored-skill" \
'---
name: ignored-skill
description: Test
---
# Test

See [queries](references/queries.md) for details.
' \
'{"description": "Test", "references": ["references/queries.md"]}'
mkdir -p "$repo/skills/ignored-skill/references" "$repo/skills/ignored-skill/__pycache__"
echo "# Queries" > "$repo/skills/ignored-skill/references/queries.md"
touch "$repo/skills/ignored-skill/.SKILL.md.swp" "$repo/skills/ignored-skill/__pycache__/x.pyc"

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh ignored-skill 2>&1) || exit_code=$?
assert_exit_code 0 "$exit_code" "exits 0 when only gitignored junk exists"
assert_output_contains "references in sync" "$output" "reports sync status despite gitignored files"
rm -rf "$repo"

# ── Test 11: description without a "when" sentence warns ──────────────
echo ""
echo "Test 11: Description without a when sentence (warning)"
repo=$(setup_test_repo)
create_skill "$repo" "nowhen-skill" \
'---
name: nowhen-skill
description: Kafka-mønstre for Nav
---
# Test
' \
'{"description": "Kafka-mønstre for Nav"}'
create_skill "$repo" "when-skill" \
'---
name: when-skill
description: Kafka-mønstre for Nav. Bruk når du lager en consumer (Kafka consumer).
---
# Test
' \
'{"description": "Kafka-mønstre for Nav. Bruk når du lager en consumer (Kafka consumer)."}'
create_skill "$repo" "en-when-skill" \
'---
name: en-when-skill
description: Kafka patterns. Use when writing a consumer.
---
# Test
' \
'{"description": "Kafka patterns. Use when writing a consumer."}'

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh nowhen-skill 2>&1) || exit_code=$?
assert_exit_code 0 "$exit_code" "missing when sentence is a warning, not an error"
assert_output_contains "no \"when\" sentence" "$output" "warns about missing when sentence"
output=$(cd "$repo" && bash scripts/lint-skills.sh when-skill en-when-skill 2>&1) || true
assert_output_not_contains "no \"when\" sentence" "$output" "accepts Norwegian and English when sentences"
rm -rf "$repo"

# ── Test 12: metadata.json description differs from frontmatter ───────
echo ""
echo "Test 12: metadata.json description differs from SKILL.md (error)"
repo=$(setup_test_repo)
create_skill "$repo" "split-skill" \
'---
name: split-skill
description: Ny tekst. Bruk når noe.
---
# Test
' \
'{"description": "Gammel tekst"}'

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh split-skill 2>&1) || exit_code=$?
assert_exit_code 1 "$exit_code" "exits 1 when descriptions differ"
assert_output_contains "differs from SKILL.md frontmatter" "$output" "names the description drift"
rm -rf "$repo"

# ── Test 13: long reference file without a table of contents ──────────
echo ""
echo "Test 13: Reference over 300 lines without table of contents (warning)"
repo=$(setup_test_repo)
create_skill "$repo" "long-skill" \
'---
name: long-skill
description: Test. Use when testing.
---
# Test

See [long](references/long.md) and [toc](references/toc.md).
' \
'{"description": "Test. Use when testing.", "references": ["references/long.md", "references/toc.md"]}'
mkdir -p "$repo/skills/long-skill/references"
{ echo "# Long"; for i in $(seq 1 301); do echo "line $i"; done; } > "$repo/skills/long-skill/references/long.md"
{ echo "# Toc"; echo "## Contents"; for i in $(seq 1 301); do echo "line $i"; done; } > "$repo/skills/long-skill/references/toc.md"

exit_code=0
output=$(cd "$repo" && bash scripts/lint-skills.sh long-skill 2>&1) || exit_code=$?
assert_exit_code 0 "$exit_code" "missing table of contents is a warning, not an error"
assert_output_contains "long.md is over 300 lines without a table of contents" "$output" "warns about long reference"
assert_output_not_contains "toc.md is over" "$output" "accepts a reference with a Contents heading"
rm -rf "$repo"

# ── Summary ───────────────────────────────────────────────────────────
echo ""
echo "─────────────────────────────────────────────"
echo "Passed: $pass  Failed: $fail"
if (( fail > 0 )); then
  exit 1
fi
