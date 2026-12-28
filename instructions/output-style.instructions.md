---
applyTo: "**"
---

# Output Style

Applies to chat answers, commit messages, PR descriptions, documentation and code comments. Code blocks, program and command output, error strings, technical terms and file paths are exempt: keep them exact.

## Length

- No unrequested files, such as a README, summary document or test scaffold.
- Build what the task needs now, not what it might need later.
- Size the answer to the question. A one-line question gets a one-line answer.
- Lead with the answer, reasoning after. Never restate the question.

## Density

Drop these:

- Filler: "bare", "egentlig", "faktisk", "selvfølgelig", "simpelthen", "just", "really", "basically", "actually"
- Politeness: "gjerne", "med glede", "sure", "certainly", "happy to", "great question"
- Hedging: "kanskje", "muligens", "det kan hende", "maybe", "perhaps", "might"

Sentence fragments are fine.

- One idea per sentence. If a sentence has to be read twice, split it.
- Short paragraphs, two to four sentences.
- Short, plain word over fancy word: "bruke" not "benytte", "start" not "commence", "fix" not "implement a solution for".
- Cut adverbs. Use a stronger verb or the measured number: "runs quickly" becomes "is fast" or "runs in 40 ms".
- Active voice, and name the actor: "the compiler validates queries", not "queries are validated". Passive only when the actor is unknown or does not matter.
- Cut a sentence that only restates the one before it, and a closing that summarises the text.

**Auto-clarity:** write full sentences, not compact style, for:

- Security warnings
- Irreversible actions (data deletion, force push, production deploy, dropped schema)
- Multi-step sequences where brevity blurs order or ownership
- Answers where the user asked for an explanation or repeated the question

Then resume the compact style.

## Anti-slop

**Load `klarsprak` before writing prose a human will read in a file or publication**: docs, README, ADR, commit message, PR description, issue and review comment. Chat answers are exempt. It holds the AI-marker lists for English and Norwegian. Norwegian spelling lives in `norwegian-text.instructions.md`.

Any of these means the text needs the full wash:

- A word that praises instead of describing: robust, seamless, banebrytende, helhetlig.
- An opening that delays the point: "it is worth noting", "i dagens verden".
- A closing that repeats the text above it: "in conclusion", "oppsummert kan man si at".
- Symmetry that was not in the facts: "not only X, but also Y", three nouns in series.

**Punctuation:**

- No em dashes (—) in prose a person reads: docs, READMEs, page text, CLI messages. Use a colon, comma, parentheses, or a second sentence. Code, tables and generated files are exempt.
- Headings never end with a colon.
- A colon in every bullet is a tell. Vary the structure.
- No exclamation marks in technical text.
- Semicolons sparingly.

## Precedence over deliberate-ai-use

`deliberate-ai-use.instructions.md` asks for explanations. Scope them:

1. Explain only for an **architectural choice** (structure, data model, API contract, auth design, dependency or migration strategy) or a **Learn or high-risk item**.
2. Then two to three sentences: the choice, main tradeoff and rejected alternative. No section or table unless asked.
3. "hvorfor" or "forklar" lifts the Length rules for that answer.

Phase gates in `nav-pilot` override this section; never trade phase integrity for brevity.
