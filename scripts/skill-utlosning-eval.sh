#!/usr/bin/env bash
#
# Utløsnings-eval for skills: fyrer skillen på promptene den er laget for, og
# holder den seg unna nesten-treff? Generaliserer skill-selvutlosning-probe.sh.
#
#   positive   examples[] i skills/<navn>/metadata.json
#   nesten     scripts/skill-utlosning-eval/naer-treff.tsv (skill, språk, prompt)
#
# De valgte skillene (eller alle med --alle-skills) og en kontrollskill ligger i arbeidsmappa samtidig, slik at
# de konkurrerer som hos en bruker. Kontrollskillen (tidevann) er irrelevant for
# alle promptene. Fyrer den én gang, er harnesset ugyldig (exit 3): da måler
# deteksjonen noe annet enn modellens valg. Positivkontroll: fyrer en valgt
# skill ikke på noen av sine positive prompter, er kjøringen også ugyldig
# (exit 3), og nesten-treffene merkes UGYLDIG. «0 falske» betyr ingenting når
# skillen aldri fyrer (#583).
#
# DETEKSJON: Copilot CLI skriver «● skill(<navn>)» i transkriptet når den laster
# en skill (samme som skill-selvutlosning-probe.sh).
#
# VERKTØY: shell og skriving er nektet; deteksjonen trenger bare skill-lasting.
# ISOLASJON: HOME, COPILOT_HOME, XDG_* og NAV_PILOT_CONFIG peker under --out.
# Tom COPILOT_HOME, så brukerens installerte skills konkurrerer ikke.
#
# FORBRUK: credits fra session-store.db i den isolerte COPILOT_HOME, via
# scripts/copilot-usage.py (som nav-pilot-golden.sh). Kjøringen stopper (exit 4)
# når brukt passerer --max-credits, eller etter 10 kjøringer når brukt + snitt
# per kjøring * gjenstående gjør det (ett tidlig dyrt treff er ikke et anslag). Uten
# målbart forbruk stopper den også, med mindre --max-credits 0.
#
# Kjøres for hånd. Live modellkall, koster credits, ikke i CI.
#
#   ./scripts/skill-utlosning-eval.sh --skills klarsprak,aksel-builder \
#     --model gpt-6.2-sol --effort low --repeat 3 --max-credits 1500 --out "$(mktemp -d "$HOME/eval.XXXX")"
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ALL=false; SKILLS=""; MODEL=""; EFFORT=""; REPEAT=3; OUT=""; MAX_CREDITS=""
FIXTURE="$REPO_ROOT/scripts/skill-utlosning-eval/naer-treff.tsv"
CONTROL_DIR="$REPO_ROOT/scripts/skill-utlosning-eval/kontroll"
CONTROL="tidevann"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --skills) SKILLS="$(tr ',' ' ' <<<"$2")"; shift 2 ;;
    --model) MODEL="$2"; shift 2 ;;
    --effort) EFFORT="$2"; shift 2 ;;
    --repeat) REPEAT="$2"; shift 2 ;;
    --out) OUT="$2"; shift 2 ;;
    --max-credits) MAX_CREDITS="$2"; shift 2 ;;
    --fixture) FIXTURE="$2"; shift 2 ;;
    --alle-skills) ALL=true; shift ;;
    *) echo "ukjent flagg: $1" >&2; exit 2 ;;
  esac
done
[[ -n "$SKILLS" && -n "$MODEL" && -n "$OUT" && -n "$MAX_CREDITS" ]] \
  || { echo "trenger --skills, --model, --out og --max-credits (0 slår av taket)" >&2; exit 2; }
command -v copilot >/dev/null || { echo "ingen copilot CLI" >&2; exit 2; }
TIMEOUT_BIN="$(command -v timeout || command -v gtimeout)" \
  || { echo "fant verken timeout eller gtimeout. macOS: brew install coreutils" >&2; exit 2; }
for s in $SKILLS; do
  [[ -f "$REPO_ROOT/skills/$s/SKILL.md" ]] || { echo "ukjent skill: $s" >&2; exit 2; }
done

mkdir -p "$OUT"
# Tokenet hentes som i skill-selvutlosning-probe.sh og skrives aldri ut, før HOME
# copilot startes: gh kan være en mise-shim som trenger brukerens egen HOME.
if [[ -z "${COPILOT_GITHUB_TOKEN:-}" ]]; then
  COPILOT_GITHUB_TOKEN="${GH_TOKEN:-${GITHUB_TOKEN:-}}"
  [[ -n "$COPILOT_GITHUB_TOKEN" ]] || COPILOT_GITHUB_TOKEN="$(gh auth token 2>"$OUT/gh-auth-token.err")" || true
  [[ -n "$COPILOT_GITHUB_TOKEN" ]] || { echo "ingen GitHub-token. Sett COPILOT_GITHUB_TOKEN." >&2; sed 's/^/  /' "$OUT/gh-auth-token.err" >&2 2>/dev/null; exit 2; }
fi
export COPILOT_GITHUB_TOKEN
H="$OUT/home"
mkdir -p "$H/.copilot" "$H/.nav-pilot" "$H/.config" "$H/.local/share" "$H/.local/state" "$H/.cache"
# Bare copilot får isolert miljø: jq og python3 kan være mise-shims som trenger
# brukerens HOME.
ISO=(HOME="$H" COPILOT_HOME="$H/.copilot" NAV_PILOT_CONFIG="$H/.nav-pilot/config.toml"
  XDG_CONFIG_HOME="$H/.config" XDG_DATA_HOME="$H/.local/share" XDG_STATE_HOME="$H/.local/state"
  XDG_CACHE_HOME="$H/.cache" GIT_CEILING_DIRECTORIES="$OUT")
DB="$H/.copilot/session-store.db"
USAGE_HELPER="$REPO_ROOT/scripts/copilot-usage.py"


# Promptliste: skill|type|språk|nr|prompt
PROMPTS="$OUT/prompts.psv"; : >"$PROMPTS"
for s in $SKILLS; do
  jq -r --arg s "$s" '(.examples // [])[] | if type=="string" then . else .prompt end' \
    "$REPO_ROOT/skills/$s/metadata.json" | awk -v s="$s" '{printf "%s|positiv|-|%d|%s\n", s, NR, $0}' >>"$PROMPTS"
  awk -F'\t' -v s="$s" '$1==s {n++; printf "%s|nesten|%s|%d|%s\n", s, $2, n, $3}' "$FIXTURE" >>"$PROMPTS"
done

RESULTS="$OUT/results.psv"
[[ -f "$RESULTS" ]] || printf 'skill|type|lang|nr|run|model|fired|bytes|exit|credits\n' >"$RESULTS"
TOTAL=$(( $(wc -l <"$PROMPTS") * REPEAT ))
SPENT=0; DONE=0
# Avbrytes skriptet, skal ikke copilot leve videre og bruke credits.
CPID=""
cleanup() { [[ -n "$CPID" ]] && { kill "$CPID" 2>/dev/null; wait "$CPID" 2>/dev/null; }; }
trap cleanup EXIT
trap 'exit 130' INT TERM

run_one() {
  local skill="$1" kind="$2" lang="$3" nr="$4" prompt="$5" run="$6"
  local ws="$OUT/ws" out="$OUT/t/$skill-$kind-$nr-run$run.txt" sid cursor=0 credits=unknown rc fired bytes
  rm -rf "$ws"; mkdir -p "$ws/.github/skills" "$OUT/t"
  # Eget git-repo: ellers finner git i agenten et repo over --out (f.eks. i
  # HOME) og leser eller endrer det.
  git -C "$ws" init -q || { echo "git init feilet i $ws" >&2; exit 2; }
  local s installed="$SKILLS"
  $ALL && installed="$(ls "$REPO_ROOT/skills")"
  for s in $installed; do cp -R "$REPO_ROOT/skills/$s" "$ws/.github/skills/$s"; done
  cp -R "$CONTROL_DIR" "$ws/.github/skills/$CONTROL"
  sid="$(python3 -c 'import uuid; print(uuid.uuid4())')"
  [[ -f "$DB" ]] && cursor="$(python3 "$USAGE_HELPER" cursor "$DB" 2>/dev/null || echo 0)"
  local args=(-p "$prompt" --model "$MODEL" --deny-tool shell --deny-tool write --no-color --log-level none --session-id "$sid")
  [[ -n "$EFFORT" ]] && args+=(--reasoning-effort "$EFFORT")
  echo "  $skill/$kind/$nr run $run" >&2
  (cd "$ws" && exec env "${ISO[@]}" "$TIMEOUT_BIN" 180 copilot "${args[@]}") >"$out" 2>"${out%.txt}.err" &
  CPID=$!
  # Evalen trenger bare skill-lastingen. Fem sekunder etter at skillen prompten
  # gjelder lastes, stoppes kjøringen, så skillen ikke gjør hele jobben på vår
  # regning. Stopp på en hvilken som helst skill ville kuttet av målskillen når
  # en annen laster først, og gitt for få falske utløsninger.
  while kill -0 "$CPID" 2>/dev/null; do
    if grep -qF "● skill($skill)" "$out" 2>/dev/null; then sleep 5; kill "$CPID" 2>/dev/null; break; fi
    sleep 1
  done
  wait "$CPID"; rc=$?; CPID=""
  bytes="$(wc -c <"$out" | tr -d ' ')"
  fired="$(grep -oE '● skill\([^)]+\)' "$out" | sed -E 's/● skill\((.*)\)/\1/' | sort -u | paste -sd, -)"
  [[ -z "$fired" && "$bytes" -lt 200 ]] && fired="dead"   # tomt transkript uten skill beviser ingenting
  if [[ -f "$DB" ]]; then
    credits="$(python3 "$USAGE_HELPER" export "$DB" --session "$sid" --after "$cursor" --slug "$skill" --run "$run" 2>/dev/null \
      | tee -a "$OUT/usage.psv" | awk -F'|' '{s += $13 / 1e9} END {printf "%.3f", s}')"
  fi
  printf '%s|%s|%s|%s|%s|%s|%s|%s|%s|%s\n' "$skill" "$kind" "$lang" "$nr" "$run" "$MODEL" "${fired:--}" "$bytes" "$rc" "$credits" >>"$RESULTS"
  DONE=$((DONE + 1))
  [[ "$MAX_CREDITS" == 0 ]] && return 0
  [[ "$credits" == unknown ]] && { echo "forbruket kan ikke måles ($DB mangler); stopper. --max-credits 0 slår av taket." >&2; exit 4; }
  SPENT="$(awk -v a="$SPENT" -v b="$credits" 'BEGIN{print a+b}')"
  if awk -v s="$SPENT" -v d="$DONE" -v t="$TOTAL" -v m="$MAX_CREDITS" 'BEGIN{exit !(s >= m || (d >= 10 && s + s/d*(t-d) > m))}'; then
    echo "anslått forbruk $(awk -v s="$SPENT" -v d="$DONE" -v t="$TOTAL" 'BEGIN{printf "%.0f", s/d*t}') credits passerer taket $MAX_CREDITS etter $DONE/$TOTAL kjøringer; stopper." >&2
    exit 4
  fi
}

while IFS='|' read -r skill kind lang nr prompt; do
  for run in $(seq 1 "$REPEAT"); do run_one "$skill" "$kind" "$lang" "$nr" "$prompt" "$run" </dev/null; done
done <"$PROMPTS"

echo
echo "resultat ($MODEL${EFFORT:+, $EFFORT}, $REPEAT kjøringer per prompt):"
awk -F'|' -v ctl="$CONTROL" 'NR>1 {
    k=$1"|"$2; if ($7=="dead") {d[k]++; next}
    n[k]++; if (index(","$7",", ","$1",")) y[k]++
    if (index(","$7",", ","ctl",")) c++
    if ($2=="positiv" && index(","$7",", ","$1",")) pos[$1]++
    sk[$1] = 1
    if (!((k, $4) in seen)) { seen[k, $4] = 1; np[k]++ }; cr += $10
  }
  END {
    for (k in n) { split(k, a, "|")
      v = (a[2]=="nesten" && !pos[a[1]]) ? " UGYLDIG: ingen positiv fyrte" : ""
      printf "  %-20s %-8s %s %d/%d (%d prompter)%s%s\n", a[1], a[2], (a[2]=="positiv" ? "treff" : "falsk"), y[k]+0, n[k], np[k], (d[k] ? ", døde " d[k] : ""), v }
    printf "  credits totalt: %.1f\n", cr
    if (c > 0) { printf "UGYLDIG: kontrollskillen %s fyrte %d ganger\n", ctl, c; exit 3 }
    for (x in sk) if (!pos[x]) { printf "UGYLDIG: %s fyrte ikke på noen positiv prompt (positivkontroll)\n", x; bad = 1 }
    if (bad) exit 3
    print "kontroll: " ctl " fyrte 0 ganger, harnesset er gyldig"
  }' "$RESULTS" | sort
exit "${PIPESTATUS[0]}"
