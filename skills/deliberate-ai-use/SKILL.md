---
name: deliberate-ai-use
description: "Bevisst KI-bruk i Nav: lære eller gjøre, og hvor stor risikoen er, med tre-forsøks-regelen, erfaringsnivå og generer-så-forstå, og forskningen bak. Bruk når utvikleren spør om KI bør gjøre en oppgave, vil lære, eller når en oppgave skal plasseres."
license: "MIT"
---

# Deliberate AI Use

The always-on rules (the two axes, the declaration line, check questions) are in `deliberate-ai-use.instructions.md`, which holds the only copy of the lists. This skill holds the rest of the framework: why it exists, how to classify a task, and how a developer works with generated code.

## Why

In Anthropic's randomized trial (52 mostly junior developers learning a new Python library, published 2026-01-29), the group with an AI assistant scored 50 % on a follow-up quiz against 67 % for the group that coded by hand; the gap was largest on debugging questions, and the AI group was not significantly faster. In an exploratory breakdown with 2–7 people per pattern, participants who asked conceptual questions or asked for explanations scored 65 % or more, and the patterns with heavy reliance on AI scored under 40 %; the authors note this does not show cause ([Anthropic](https://www.anthropic.com/research/AI-assistance-coding-skills)). A field experiment with about 1,000 high-school students found that an AI that gave answers lowered exam scores, while a tutor that gave hints largely mitigated the harm ([Bastani et al., PNAS 2025](https://ideas.repec.org/a/nas/journl/v122y2025pe2422633122.html)).

The framework makes sure AI tools strengthen developers' skills instead of weakening them.

**Sources:**

- [Anthropic: How AI assistance impacts coding skills](https://www.anthropic.com/research/AI-assistance-coding-skills) (2026)
- [Bastani et al.: Generative AI without guardrails can harm learning](https://ideas.repec.org/a/nas/journl/v122y2025pe2422633122.html) (PNAS, 2025)
- [Prather et al.: The Widening Gap](https://arxiv.org/abs/2405.17739) (ICER, 2024)
- [INNOQ: AI Coding Patterns Through Cognitive Load Theory](https://www.innoq.com/en/blog/2026/03/ai-cognitive-lens-cognitive-load-theory/) (2026)
- [METR: AI experienced OS dev study](https://metr.org/blog/2025-07-10-early-2025-ai-experienced-os-dev-study/) (2025), about productivity, not skill; [METR's 2026-02-24 update](https://metr.org/blog/2026-02-24-uplift-update/) says the 2025 estimate is outdated
- [Stray et al.: Developer Productivity With and Without GitHub Copilot](https://arxiv.org/abs/2509.20353) (HICSS-59, 2026), a study of Nav IT
- [MIT/Microsoft: The Effects of Generative AI on High-Skilled Work](https://economics.mit.edu/sites/default/files/inline-files/draft_copilot_experiments.pdf) (2025)
- Nav developer survey 2026: 59 % are worried about losing skills

## Learn or do, and the risk

Classify a task before using AI on it.

### 🟢 Green zone: suited to AI

Tasks where AI adds the most value without weakening understanding:

- Boilerplate and repetitive code (Nais manifest, CRUD endpoints, Dockerfile)
- Technology the developer already knows well
- Configuration and infrastructure (still Do, but high risk: small steps and human review)
- Refactoring with a known goal (rename, extract, move)
- Test data and fixtures

### 🔴 Red zone: code by hand first

Tasks where coding by hand builds critical skill:

- **Debugging**: the largest skill gap in Anthropic's trial was on debugging questions
- **New concepts**: technology the developer has not used before (learn first, generate afterwards)
- **Core business logic**: business rules, calculations, state machines
- **Architecture decisions**: system design, data models, API contracts

### High risk: AI may write it, a human reviews it

Risk is a separate question from learning: what happens if the code is wrong. The risk triggers (authentication, authorization, input validation, keys, secrets, configuration, infrastructure, migrations and more) are listed in the instruction. The agent writes high-risk code itself in small, verified steps, and a colleague reviews it before merge. Writing security code by hand is not a security control; review is. People who trust AI output more think less critically about it ([Lee et al., CHI 2025](https://doi.org/10.1145/3706598.3713778)), which is why the review is a separate step.

**Three-attempt rule (Nav practice, not a research finding):** try at least three approaches yourself before asking AI for the answer; asking for a hint is fine at any time.

**Experience level:** junior developers should keep more in the red zone. One lab study of 21 novices found that for students who struggled, generative AI could compound metacognitive difficulties and give an illusion of competence ([Prather et al., ICER 2024](https://arxiv.org/abs/2405.17739)). Experienced developers can have a wider green zone for technology they already know well. Say it in the chat («jeg kan Kafka», «Kafka er nytt for meg»). The agent uses it for this session and stores nothing.

## Generate-then-understand

When AI generates code, do not just accept it. Use the generate-then-understand pattern:

1. **Generate**: let the AI write the code
2. **Understand**: ask *why* the code is written the way it is
3. **Verify**: check that you can explain every part yourself
4. **Adapt**: make deliberate changes, not just copy-paste

### Check questions

After the developer has written Learn code, or the agent implemented it on request, the agent asks one round of 2–3 concrete «Kontrollspørsmål» about that code instead of asking the developer to explain it back. Retrieving what you know strengthens learning more than rereading ([Roediger & Karpicke 2006](https://doi.org/10.1111/j.1467-9280.2006.01693.x); [Rowland 2014](https://doi.org/10.1037/a0037559)). At most one round per session, never after empty stubs or urgent fixes, no score, nothing stored. The developer turns them off for the session with «ingen kontrollspørsmål».

### Good follow-up questions

Offer these to the developer as written, in Norwegian:

```text
Hvorfor valgte du denne tilnærmingen fremfor alternativene?
Hva kan gå galt med denne koden?
Hvilke edge cases dekker den ikke?
Forklar tradeoffene i denne designbeslutningen
```
