#!/usr/bin/env bats
#
# Kontrollene i skill-utlosning-eval.sh. En falsk copilot fyrer skills etter
# STUB_FIRE (kommaliste) eller, når prompten nevner Playwright, playwright-testing.
# Testene feiler hvis kontrollskill-sjekken, positivkontrollen eller
# per-skill-ugyldigheten fjernes.

SCRIPT="${BATS_TEST_DIRNAME}/skill-utlosning-eval.sh"

setup() {
  SHIM="$(mktemp -d)"
  cat >"$SHIM/copilot" <<'STUB'
#!/usr/bin/env bash
prompt="$2"
if [[ -n "${STUB_HANG:-}" ]]; then echo $$ >"$STUB_HANG"; exec sleep 1000; fi
# Isolasjonen: uten den gir stubben tomt transkript, og kjøringen blir ugyldig.
[[ "$HOME" == "$EXPECT_HOME"/* && "$COPILOT_HOME" == "$HOME/.copilot" && "$NAV_PILOT_CONFIG" == "$HOME"/* \
  && "$XDG_CONFIG_HOME" == "$HOME"/* && "$XDG_DATA_HOME" == "$HOME"/* && "$XDG_STATE_HOME" == "$HOME"/* \
  && "$XDG_CACHE_HOME" == "$HOME"/* ]] || exit 1
# Ingen shell eller skriving: modellen skal bare velge skill, ikke kjøre noe.
[[ " $* " == *" --deny-tool shell "* && " $* " == *" --deny-tool write "* && " $* " != *allow-all* ]] || exit 1
[[ "$GIT_CEILING_DIRECTORIES" == "$EXPECT_HOME"* ]] || exit 1
[[ "$(git rev-parse --show-toplevel)" == "$(pwd -P)" ]] || exit 1
printf 'transkript %.0s' $(seq 1 30); echo
fire="${STUB_FIRE:-}"
if [[ "$prompt" == *Playwright* && -n "${STUB_FIRST:-}" ]]; then
  echo "● skill($STUB_FIRST)"; sleep 7
fi
[[ "$prompt" == *Playwright* && -z "${STUB_NEVER:-}" ]] && fire="$fire,playwright-testing"
for s in ${fire//,/ }; do echo "● skill($s)"; done
STUB
  chmod +x "$SHIM/copilot"
  OUTDIR="$(mktemp -d)"
  export EXPECT_HOME="$OUTDIR"
}

teardown() { rm -rf "$SHIM" "$OUTDIR"; }

eval_run() {
  run env COPILOT_GITHUB_TOKEN=dummy PATH="$SHIM:$PATH" \
    bash "$SCRIPT" --skills playwright-testing --model stub --repeat 1 --max-credits 0 --out "$OUTDIR/out"
}

@test "gyldig kjøring teller treff og falske per skill" {
  eval_run
  [ "$status" -eq 0 ]
  [[ "$output" == *"playwright-testing   positiv  treff"* ]]
  [[ "$output" == *"fyrte 0 ganger, harnesset er gyldig"* ]]
}

@test "kontrollskillen som fyrer gjør harnesset ugyldig" {
  STUB_FIRE=tidevann eval_run
  [ "$status" -eq 3 ]
  [[ "$output" == *"UGYLDIG: kontrollskillen tidevann"* ]]
}

@test "ingen fyrende positiv er ugyldig, ikke 0 falske" {
  STUB_NEVER=1 eval_run
  [ "$status" -eq 3 ]
  [[ "$output" == *"nesten   falsk 0/4 (4 prompter) UGYLDIG: ingen positiv fyrte"* ]]
}

@test "taket stopper når forbruket ikke kan måles" {
  run env COPILOT_GITHUB_TOKEN=dummy PATH="$SHIM:$PATH" \
    bash "$SCRIPT" --skills playwright-testing --model stub --repeat 1 --max-credits 10 --out "$OUTDIR/out"
  [ "$status" -eq 4 ]
  [[ "$output" == *"forbruket kan ikke måles"* ]]
}

@test "en valgt skill uten fyrende positiv gjør kjøringen ugyldig" {
  run env COPILOT_GITHUB_TOKEN=dummy PATH="$SHIM:$PATH" \
    bash "$SCRIPT" --skills playwright-testing,security-review --model stub --repeat 1 --max-credits 0 --out "$OUTDIR/out"
  [ "$status" -eq 3 ]
  [[ "$output" == *"UGYLDIG: security-review fyrte ikke på noen positiv prompt"* ]]
}

@test "avbrutt eval dreper copilot-prosessen" {
  env COPILOT_GITHUB_TOKEN=dummy PATH="$SHIM:$PATH" STUB_HANG="$OUTDIR/stub.pid" \
    bash "$SCRIPT" --skills playwright-testing --model stub --repeat 1 --max-credits 0 --out "$OUTDIR/out" 2>/dev/null &
  local eval_pid=$!
  for _ in $(seq 1 100); do [[ -s "$OUTDIR/stub.pid" ]] && break; sleep 0.1; done
  local stub_pid; stub_pid="$(cat "$OUTDIR/stub.pid")"
  kill -0 "$stub_pid"
  kill -TERM "$eval_pid"; wait "$eval_pid" || true
  sleep 1
  if kill -0 "$stub_pid" 2>/dev/null; then kill "$stub_pid"; false; fi
}

@test "uten timeout og gtimeout feiler den med en tydelig melding" {
  local bin="$OUTDIR/bin"; mkdir -p "$bin"
  cp "$SHIM/copilot" "$bin/"
  ln -s "$(command -v tr)" "$bin/tr"; ln -s "$(command -v dirname)" "$bin/dirname"
  run env COPILOT_GITHUB_TOKEN=dummy PATH="$bin" \
    "$(command -v bash)" "$SCRIPT" --skills playwright-testing --model stub --repeat 1 --max-credits 0 --out "$OUTDIR/out"
  [ "$status" -eq 2 ]
  [[ "$output" == *"fant verken timeout eller gtimeout"* ]]
}

@test "en annen skill som laster først kutter ikke av målskillen" {
  STUB_FIRST=klarsprak eval_run
  [ "$status" -eq 0 ]
  [[ "$output" == *"playwright-testing   positiv  treff 3/5"* ]]
}
