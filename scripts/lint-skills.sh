#!/usr/bin/env bash
#
# Lint .github/skills/ for quality — inspired by awesome-copilot Skill Quality Reports.
# Checks token budget, structure, file-ref depth, and metadata completeness.
#
# Usage:
#   ./scripts/lint-skills.sh            # lint all skills
#   ./scripts/lint-skills.sh api-design # lint one skill
#   ./scripts/lint-skills.sh -q         # quiet mode (only warnings/errors + summary)
#
set -euo pipefail

SKILLS_DIR="skills"
MAX_LINES=500
TOKEN_WARN=4500   # "standard" — approaching diminishing returns
TOKEN_ERROR=5000  # "comprehensive" — agentskills.io recommends < 5000 tokens
MAX_REF_DEPTH=1   # max directory depth for file references from SKILL.md
TOC_MIN_LINES=300 # reference files longer than this need a table of contents

QUIET=false
errors=0
warnings=0
skills_checked=0

red()    { printf '\033[31m%s\033[0m\n' "$1"; }
yellow() { printf '\033[33m%s\033[0m\n' "$1"; }
green()  { printf '\033[32m%s\033[0m\n' "$1"; }
dim()    { printf '\033[2m%s\033[0m\n' "$1"; }

warn() { warnings=$(( warnings + 1 )); yellow "  ⚠  $1"; }
fail() { errors=$(( errors + 1 ));     red    "  ❌ $1"; }
ok()   { $QUIET || dim "  ✓  $1"; }

# Extract SKILL.md body (everything after the closing --- of frontmatter)
body_of() {
  awk 'BEGIN{fm=0} /^---$/{fm++; next} fm>=2{print}' "$1"
}

# Extract a flat frontmatter field value (handles both bare and quoted values)
fm_field() {
  local file="$1" key="$2"
  awk -v key="$key" '
    BEGIN { fm=0 }
    /^---$/ { fm++; next }
    fm==1 && $0 ~ "^"key":" {
      sub("^"key":[ ]*", "")
      gsub(/^["'\''"]|["'\''"]$/, "")
      print
      exit
    }
    fm>=2 { exit }
  ' "$file"
}

lint_skill() {
  local dir="$1"
  local name
  name=$(basename "$dir")
  local skill_md="$dir/SKILL.md"
  local metadata="$dir/metadata.json"

  if [[ ! -f "$skill_md" ]]; then
    fail "[$name] Missing SKILL.md"
    return
  fi

  skills_checked=$(( skills_checked + 1 ))
  $QUIET || echo "📊 $name"

  # ── metadata.json checks ──────────────────────────────────────────────
  if [[ ! -f "$metadata" ]]; then
    fail "[$name] Missing metadata.json"
  else
    local desc
    desc=$(python3 -c "import json,sys; d=json.load(open(sys.argv[1])); v=d.get('description',''); print('' if v is None else str(v).strip())" "$metadata" 2>/dev/null || echo "")
    if [[ -z "$desc" ]]; then
      fail "[$name] metadata.json missing \"description\" field"
    else
      ok "metadata.json has description"
    fi
  fi

  # ── SKILL.md frontmatter checks (agentskills.io spec) ─────────────────
  local fm_name fm_desc fm_license
  fm_name=$(fm_field "$skill_md" "name")
  fm_desc=$(fm_field "$skill_md" "description")
  fm_license=$(fm_field "$skill_md" "license")

  # name: required, must match directory name
  if [[ -z "$fm_name" ]]; then
    fail "[$name] SKILL.md frontmatter missing \"name\" field"
  elif [[ "$fm_name" != "$name" ]]; then
    fail "[$name] frontmatter name \"$fm_name\" does not match directory name"
  elif (( ${#fm_name} > 64 )); then
    fail "[$name] frontmatter name is ${#fm_name} chars — spec maximum is 64"
  elif [[ "$fm_name" =~ [^a-z0-9-] ]]; then
    fail "[$name] frontmatter name contains invalid characters — only lowercase letters, numbers, and hyphens allowed"
  elif [[ "$fm_name" =~ ^- ]] || [[ "$fm_name" =~ -$ ]]; then
    fail "[$name] frontmatter name must not start or end with a hyphen"
  elif [[ "$fm_name" =~ -- ]]; then
    fail "[$name] frontmatter name must not contain consecutive hyphens"
  else
    ok "frontmatter name matches spec"
  fi

  # description: required, ≤1024 chars
  if [[ -z "$fm_desc" ]]; then
    fail "[$name] SKILL.md frontmatter missing \"description\" field"
  elif (( ${#fm_desc} > 1024 )); then
    fail "[$name] frontmatter description is ${#fm_desc} chars — spec maximum is 1024"
  else
    ok "frontmatter description (${#fm_desc} chars)"
  fi

  # description says when to use the skill (docs/skill-authoring.md)
  # Exempt until re-measured: their "when" wording failed the trigger eval (#3907), re-measured in #3909.
  if [[ -n "$fm_desc" && "$name" != security-owasp && "$name" != playwright-testing && "$name" != security-review ]] && ! grep -qiE '(^|[^[:alpha:]])(når|when)([^[:alpha:]]|$)' <<< "$fm_desc"; then
    warn "[$name] description has no \"when\" sentence — add \"Bruk når …\" so agents know when to load it."
  fi

  # one description: metadata.json must match the frontmatter the agent reads
  if [[ -n "${desc:-}" && -n "$fm_desc" && "$desc" != "$fm_desc" ]]; then
    fail "[$name] metadata.json description differs from SKILL.md frontmatter — copy the frontmatter description into metadata.json."
  fi

  # license: recommended
  if [[ -z "$fm_license" ]]; then
    warn "[$name] SKILL.md frontmatter missing \"license\" field (recommended for gh skill)"
  else
    ok "frontmatter license: $fm_license"
  fi

  # ── body metrics ───────────────────────────────────────────────────────
  local body
  body=$(body_of "$skill_md")

  local lines
  lines=$(echo "$body" | wc -l | tr -d ' ')

  local chars
  chars=$(echo "$body" | wc -c | tr -d ' ')
  local tokens=$(( chars / 4 ))

  local sections
  sections=$(echo "$body" | grep -c '^#' || true)

  local code_blocks
  code_blocks=$(echo "$body" | grep -c '^```' || true)
  code_blocks=$(( code_blocks / 2 ))

  local has_steps
  has_steps=$(echo "$body" | grep -cE '^\s*[0-9]+\.' || true)

  # ── line count ─────────────────────────────────────────────────────────
  if (( lines > MAX_LINES )); then
    fail "[$name] SKILL.md body is $lines lines — maximum is $MAX_LINES. Move reference material to separate files."
  else
    ok "$lines lines"
  fi

  # ── token budget ───────────────────────────────────────────────────────
  if (( tokens >= TOKEN_ERROR )); then
    fail "[$name] ~$tokens tokens — over the < 5000 tokens agentskills.io recommends. Split into focused skills or move detail to references/."
  elif (( tokens >= TOKEN_WARN )); then
    warn "[$name] ~$tokens tokens — approaching range where gains diminish."
  else
    local category="compact"
    (( tokens >= 500 )) && category="detailed"
    ok "~$tokens tokens ($category)"
  fi

  # ── structural signals ─────────────────────────────────────────────────
  if (( sections == 0 )); then
    warn "[$name] No section headers — agents navigate structured documents better."
  else
    ok "$sections sections"
  fi

  if (( code_blocks == 0 )); then
    warn "[$name] No code blocks — agents perform better with concrete snippets and commands."
  else
    ok "$code_blocks code blocks"
  fi

  if (( has_steps == 0 )); then
    $QUIET || dim "  ℹ  [$name] No numbered workflow steps (reference skills may not need them)."
  else
    ok "has numbered steps"
  fi

  # ── review contract ────────────────────────────────────────────────────
  # A review that can pass by saying nothing is not a review. Any skill whose
  # name says it reviews something must end in a contract that forces a finding
  # and names a verdict (#810).
  if [[ "$name" == *review* ]]; then
    local last_section
    last_section=$(echo "$body" | grep '^## ' | tail -1)
    if ! grep -q '^## Review contract$' <<< "$body"; then
      fail "[$name] Review skill has no \"## Review contract\" section — a review that can pass by saying nothing is not a review."
    elif [[ "$last_section" != "## Review contract" ]]; then
      fail "[$name] \"## Review contract\" must be the last section — the verdict ends the review, nothing follows it."
    else
      local missing=""
      for verdict in BLOCK CONCERNS CLEAN; do
        grep -qw "$verdict" <<< "$body" || missing="$missing $verdict"
      done
      if [[ -n "$missing" ]]; then
        fail "[$name] Review contract never defines$missing — the verdict must be one of BLOCK, CONCERNS, CLEAN."
      elif ! grep -qi 'at least one finding' <<< "$body"; then
        fail "[$name] Review contract has a verdict but nothing forces a finding — say that each axis produces at least one finding, or states what it inspected."
      else
        ok "review contract ends in a verdict"
      fi
    fi
  fi

  # ── file reference depth ───────────────────────────────────────────────
  local refs
  refs=$(echo "$body" | grep -oE '\./[^] )"]+|references/[^] )"]+' || true)
  if [[ -n "$refs" ]]; then
    while IFS= read -r ref; do
      # Skip empty lines
      [[ -z "$ref" ]] && continue
      local depth
      depth=$(echo "$ref" | tr -cd '/' | wc -c | tr -d ' ')
      # Subtract 1 for the leading ./ if present
      [[ "$ref" == ./* ]] && depth=$(( depth - 1 ))
      if (( depth > MAX_REF_DEPTH )); then
        fail "[$name] File reference '$ref' is $depth directories deep — maximum is $MAX_REF_DEPTH level from SKILL.md."
      fi
    done <<< "$refs"
  fi

  # ── table of contents in long reference files ───────────────────────
  local ref_file
  while IFS= read -r ref_file; do
    [[ -z "$ref_file" ]] && continue
    if (( $(wc -l < "$ref_file") > TOC_MIN_LINES )) && ! grep -qiE '^#+ .*(contents|innhold)' "$ref_file"; then
      warn "[$name] ${ref_file#"$dir"/} is over $TOC_MIN_LINES lines without a table of contents — add a \"## Contents\" section at the top."
    fi
  done < <(find "$dir" -path '*/references/*' -name '*.md' 2>/dev/null | sort)

  # ── 3-way drift detection (metadata ↔ filesystem ↔ SKILL.md links) ──
  local refs_dir="$dir/references"
  local meta_refs=()
  local fs_refs=()
  local md_refs=()

  # 1. References listed in metadata.json
  if [[ -f "$metadata" ]]; then
    while IFS= read -r r; do
      [[ -n "$r" ]] && meta_refs+=("$r")
    done < <(python3 -c "
import json, sys
d = json.load(open(sys.argv[1]))
for r in d.get('references', []):
    print(r)
" "$metadata" 2>/dev/null || true)
  fi

  # 2. Bundled files on disk: everything installers must ship (README.md is for humans only)
  while IFS= read -r f; do
    case "$f" in
      ""|SKILL.md|metadata.json|README.md|.DS_Store|*/.DS_Store) continue ;;
    esac
    [[ -f "$dir/$f" ]] && fs_refs+=("$f")
  done < <(git -C "$dir" -c core.quotePath=false ls-files -co --exclude-standard | sort -u)

  # 3. Links in SKILL.md pointing to references/ (only markdown links, strip #fragments)
  while IFS= read -r link; do
    [[ -n "$link" ]] && md_refs+=("$link")
  done < <(echo "$body" | grep -oE '\((\.\/)?references\/[^] )"]+\)' | sed 's|^(||;s|)$||;s|^\./||;s|#.*||' | sort -u || true)

  # Compare: any set non-empty means references exist somewhere.
  # ${arr[@]+...} because bash 3.2 (macOS) treats an empty array as unbound under set -u.
  if (( ${#meta_refs[@]} + ${#fs_refs[@]} + ${#md_refs[@]} > 0 )); then
    local drift=0

    # Check: files on disk not in metadata
    for f in ${fs_refs[@]+"${fs_refs[@]}"}; do
      local found=0
      for m in ${meta_refs[@]+"${meta_refs[@]}"}; do [[ "$m" == "$f" ]] && found=1 && break; done
      if (( found == 0 )); then
        fail "[$name] Reference file '$f' exists on disk but not in metadata.json"
        drift=1
      fi
    done

    # Check: metadata entries not on disk
    for m in ${meta_refs[@]+"${meta_refs[@]}"}; do
      if [[ ! -f "$dir/$m" ]]; then
        fail "[$name] metadata.json lists '$m' but file does not exist"
        drift=1
      fi
    done

    # Check: SKILL.md links not in metadata
    for link in ${md_refs[@]+"${md_refs[@]}"}; do
      local found=0
      for m in ${meta_refs[@]+"${meta_refs[@]}"}; do [[ "$m" == "$link" ]] && found=1 && break; done
      if (( found == 0 )); then
        warn "[$name] SKILL.md links to '$link' which is not in metadata.json references"
        drift=1
      fi
    done

    if (( drift == 0 )); then
      ok "references in sync (metadata ↔ disk ↔ SKILL.md)"
    fi
  fi

  $QUIET || echo ""
}

# ── main ───────────────────────────────────────────────────────────────────

cd "$(git rev-parse --show-toplevel)"

# Parse flags
args=()
for arg in "$@"; do
  case "$arg" in
    -q|--quiet) QUIET=true ;;
    *) args+=("$arg") ;;
  esac
done

if [[ ${#args[@]} -gt 0 ]]; then
  # Lint specific skill(s)
  for name in "${args[@]}"; do
    lint_skill "$SKILLS_DIR/$name"
  done
else
  # Lint all skills
  for dir in "$SKILLS_DIR"/*/; do
    lint_skill "$dir"
  done
fi

echo "─────────────────────────────────────────────"
echo "Skills checked: $skills_checked"
if (( errors > 0 )); then
  red "Errors: $errors"
fi
if (( warnings > 0 )); then
  yellow "Warnings: $warnings"
fi
if (( errors == 0 && warnings == 0 )); then
  green "All checks passed ✓"
fi

exit $(( errors > 0 ? 1 : 0 ))
