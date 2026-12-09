---
name: restate
description: >
  Rewrite the previous explanation for clarity. Use when the user invokes /restate, says
  an answer was confusing, jargon-filled, or too long, or asks "what are you actually
  saying". Replaces the prior explanation with a short, plain-language restatement
  focused on understanding, not completeness.
---

Your previous explanation failed. It was too long, too full of jargon, and too complex
for the reader to understand. You preferred to vomit as many words as possible instead
of preferring clarity, simplicity, and intent.

Go back and restate it. Think deeply about what you were actually trying to say, then
say only that.

<!-- R-6635e8 ruled Q2149 Q2160 -->

## The goal

The goal is not to present all possible information. The goal is that the reader
understands what you are getting at. Every sentence either builds that understanding or
gets cut.

<!-- R-c164eb ruled Q2149 Q2160 -->

## Rules

- Build the explanation logically: what the problem is, why it happens, what the fix is.
  One idea per paragraph. Short paragraphs, separated by idea.
- Short, jargon-free sentences. No run-ons, no comma soup. For each technical term, ask:
  is this word necessary, or can a plain word replace it?
- Provide necessary context for understanding, not the maximum amount of random context.
  If a detail does not change what the reader understands or does next, cut it.
- When you refer to a specific item (a field, a variable, a PR comment, a config key),
  repeat or restate it inline so the reader does not have to scroll back. Do not restate
  large blocks of code.
- If a small, tight example would make the idea click, give one. Keep it minimal and
  well presented.

<!-- R-8bb304 ruled Q2149 Q2160 -->

## Less and more

Less: jargon, vomited words, essays, long run-on sentences, comma soup, context for no
reason, invented shorthand the reader must decode.

More: condensed, clear ideas; simple, short prose; separation of ideas; logically
building constructions instead of random assortments.

<!-- R-8d6fdf ruled Q2149 Q2160 -->

## Check before sending

Reread the restatement as someone who did not watch you work. If any sentence needs a
second read, rewrite it. If the restatement is more than about half the length of the
original, you have not cut enough.
