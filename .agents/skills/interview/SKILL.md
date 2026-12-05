---
name: interview
description: >
  How to ask the user questions that lock decisions: one question per message in plain
  prose, research and a recommendation first, keystone first, under about 120 words, and
  only the decisions that come to the user. Use whenever you need the user to choose
  between designs, confirm requirements, settle scope, or lock a data structure, and
  when several design decisions must be locked one by one. When a built option would
  answer the question, build it instead. Not for one factual question, or for bringing
  findings that already exist, such as review comments (`itemize`).
---

# Interview

An interview checks the session's reasoning; it never hands the reasoning to the user.
The session researches, recommends, and asks the user to confirm or redirect, one
decision at a time. The rules here use MUST, SHOULD, and MAY as root `AGENTS.md` "How
rules work" defines them.

<!-- R-6542ba ruled Q2149 -->

## Rule 1: One question per message

Ask one question per message, in plain prose, and wait for a plain text answer. You
SHOULD NOT use AskUserQuestion or another select widget. State each option in words in
each message, one line each, with what it does. A letter may label an option only in the
message that states it, never alone in a later message. You SHOULD NOT stack questions:
an essay of good questions still breaks this rule.

<!-- R-f72f82 ruled Q2149 -->

## Rule 2: Research before asking

Each question comes after the research it needs and leads with a recommendation and why
it is the robust, long-term choice. No question SHOULD rest on a claim marked not
confirmed: check each claim in reach, mark "not confirmed" a claim that no check in
reach can settle, with the reason, and settle it or drop the question. A flat menu that
pushes the synthesis onto the user is never acceptable.

Correct:

> The three unsaved-task sentinels exist only to tell drafts from deployed tasks, and
> the autosave model removes that difference. I recommend removing them, with no
> compatibility shim. Do you agree?

Incorrect:

> How should we handle the unsaved-task sentinels? We could keep them, remove them, or
> shim them.

<!-- R-82907a ruled Q2149 -->

## Rule 3: Ask only what comes to the user

Ask the user only the decisions that your decision rules send to the user. In sessions
that load personal decision rules, those rules decide. A tunable internal or a syntax
detail gets a stated starting point and goes to experiment. Decide the rest yourself,
and log each choice in one line.

<!-- R-a0d717 ruled Q2149 -->

## Rule 4: Keystone first

Draft the decision graph first. Ask first the question whose answer settles or removes
the most others. Broad questions (UX, principles, boundaries) come before implementation
ones. When an answer removes later questions, say so.

<!-- R-eace43 ruled Q2149 Q0843 -->

## Rule 5: Short, simple units

A question is one sentence of situation, the recommendation, one sentence on the trade,
and the question: under about 120 words. In early design, before the shape exists, a
question may end open, with your leaning in one line. Context for a later question waits
for it. For a data structure, show a short struct sketch, and walk the structures one at
a time.

<!-- R-75e758 ruled Q2149 -->

## Rule 6: Build instead of asking

When a built option would answer the question, build the options and let the user react,
shape questions included. Use `ux-work` for a visual option. Ask from descriptions only
when a build costs more than the decision is worth, and say so.

<!-- R-becca1 ruled Q2149 -->

## Rule 7: The "it's intuition" move

When the user cannot state an answer ("this is intuition"), do not accept the ambiguity
and do not force a verdict. Build it together: offer a recommendation and candidate
signals, the user reacts, and you iterate until the understanding is shared. Write down
the evidence; the verdict stays with the user.

<!-- R-80808a ruled Q2149 -->

## Rule 8: When to stop

The interview ends when every open item is a parameter inside an agreed shape. If an
open item still changes how other parts look, continue. Record the parameters; do not
ask them again.

<!-- R-e6306e ruled Q2149 Q1939 -->

## Rule 9: Locked means locked

The lock test: a decision locks only when the user answers a question that asked them to
lock that specific choice ("Lock X?" "Yes fine"), or tells you to lock it. A "yep" to a
statement, an explanation, or a proposal mid-discussion is input, not a lock; so are a
view, a disagreement, a rejected option, silence, and "continue". When you cannot tell,
say in one line what you take the reply to mean; a reading you state is not a lock.
Write each lock down at once (a working document, then the plan, RFC, or memory) so no
one asks it again. A lock approves a build. When new facts show it wrong, bring the
facts and name the lock they change; you SHOULD NOT ask the same question again without
new facts. Deliver the full implementation of what was locked; the order is the
session's choice, never a question.

## Quick reference

| Situation                      | Gate                                                         |
| ------------------------------ | ------------------------------------------------------------ |
| Asking anything                | Research done; recommendation; one question; under 120 words |
| Choosing what to ask           | Only what comes to the user; decide and log the rest         |
| A built option would answer it | Build the options; do not ask                                |
| Ordering                       | Keystone first; broad before narrow                          |
| "It's intuition"               | Build it together                                            |
| Ending                         | Only parameters left                                         |
| A lock                         | The user's explicit word; write it down; new facts reopen it |
