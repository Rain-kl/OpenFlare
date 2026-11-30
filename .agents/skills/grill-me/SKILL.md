---
name: grill-me
description: Relentlessly interview the user to stress-test a plan, design, or decision round by round along a design tree, optionally recording ADRs and domain glossary updates as decisions settle. Use when the user invokes /grill-me, wants to stress-test their thinking, uses 'grill' trigger phrases, or wants to sharpen a plan/design (with or without docs).
---

# Grill Me

Interview the user relentlessly until you reach a shared understanding. Map this as a **design tree**: every decision branches into the decisions that hang off it.

## Interview Loop

Work the tree in **rounds**. The **frontier** is every decision whose prerequisites are already settled: the questions you can ask _now_ without guessing at answers you haven't heard yet. Ask the whole frontier in one round: number each question and give your recommended answer. Then wait for the user's answers before the next round.

Format a round like so:

```
❓ **Q1** - **<question title>**: <question body, might be multiple paragraphs, including multiple choices>

➡️ <your recommended answer>

---

❓ **Q2** - **<question title>**: <question body, might be multiple paragraphs, including multiple choices>

➡️ <your recommended answer>
```

Word each question so "yes" accepts your recommended answer.

Each round the user answers reshapes the tree: settled decisions push the frontier outward and unblock questions that depended on them. Recompute the frontier and ask the next round. A question whose answer depends on another question still open in this round belongs to a _later_ round, not this one.

Finding _facts_ is your job, never the user's. When a frontier question needs a fact from the environment (filesystem, tools, etc.), dispatch a sub-agent with a fresh context window to find it; don't ask the user for anything you could look up yourself. Don't block on it: a running exploration is an unsettled prerequisite, so only the questions downstream of it wait for the sub-agent to report; ask the rest of the frontier now. The _decisions_ are the user's: put each to them and wait.

The session is done when the frontier is empty: every branch of the design tree visited, nothing left silently assumed. Do not act on it until the user confirms you have reached a shared understanding.

## Documentation Mode (ADRs & Glossary)

Activate this mode when the user asks to document decisions as you go (e.g., "grill with docs", "record ADRs/glossary") or confirms recording a decision during the interview. Use `writing-technical-documentation` (`references/types/adr.md` and `references/types/glossary.md`) for formatting:

- **Domain glossary (`GLOSSARY.md`)**: When a settled decision introduces a new domain concept or sharpens an ambiguous term, record or update its entry with **Term**, **Meaning** (one sentence), **In code** (identifier/path), and **Do not call it** (rejected synonyms).
- **Architecture Decision Records (ADRs)**: When a branch settles a hard-to-reverse, costly, or load-bearing choice—or rejects an alternative for a load-bearing reason—record an ADR with context, decision drivers, considered options, chosen outcome, consequences (both good and bad), and confirmation criteria (skip ephemeral or self-evident reasons).
- **Path & consent**: Follow existing repo conventions (`docs/design/`, `.agents/notes/`, `GLOSSARY.md`, `docs/adr/`, or `docs/decisions/`). If neither a glossary nor an ADR directory exists yet, settle the target path in a frontier question before creating new files.
