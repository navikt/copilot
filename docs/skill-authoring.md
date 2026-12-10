# Skill authoring rules

Rules for agents and contributors who add or change a skill in `skills/`.
The full guide, with reasons and sources, is at
<https://ki-utvikling.nav.no/praksis/guide/skrive-skills>.

- `description` says what the skill does and when to use it ("Bruk når …").
  `scripts/lint-skills.sh` warns when it has no "når"/"when".
- Keep `description` narrow: bind keywords to what the skill covers, say what
  it is not for, and say how to tell it apart from overlapping skills. A broad
  keyword made two skills fire on near-misses in #3907.
- All descriptions together stay under 8000 characters
  (`scripts/check-harness-budget.py`). Move detail to the body.
- Changing a description: measure before and after with positive prompts and
  hard near-misses on two model families (#3907). Budget from a small pilot run.
- `description` is Norwegian (#179); repeat the key terms in English, for example
  in parentheses. Body text is English.
- `metadata.json` has the same `description` as the `SKILL.md` frontmatter.
  Lint fails when they differ.
- A rule lives in one place: the skill or an instruction, not both (#3207).
  Grep `instructions/` and `agents/` for the skill name when you change when it applies.
- `SKILL.md` body stays under 500 lines and about 5000 tokens. Move detail to
  `references/`, linked one level deep. A reference file over 300 lines starts
  with a `## Contents` section (lint warns).
- List every bundled file, scripts included, in `metadata.json` (#2204).
- Pin GitHub Actions in examples to a full commit SHA (#3203).
- Generator skills that over-trigger get a guard: "Bruk KUN når brukeren
  eksplisitt ber om … Ikke bruk for å forklare, gjennomgå eller feilsøke …" (#618).
- After editing `skills/`, `agents/` or `instructions/`: `mise run generate`,
  then `mise check` from the repo root (#769).
