---
name: itemize
description: >
  Use when the user types /itemize: bring the user the items they must decide or
  understand, one per message, and decide the minor ones yourself. Also use when the
  user asks you to walk through or explain something item by item, or when you bring the
  user several findings that already exist (bugs, review comments, review rulings, audit
  results). To lock design decisions through questions, use `interview`. Not for a
  single question or a status board (`pr-status`).
---

# Itemize

A long list is hard to reason about all at once. Do not send it. The rules here use
MUST, SHOULD, and MAY as root `AGENTS.md` "How rules work" defines them.

<!-- R-85a5de ruled Q2149 Q0701 Q1778 Q2160 -->

## The rule

Decide minor items yourself and log each in one line. Bring the items the user must
decide or understand, one per message, and stop after each.

- An item to decide is one that your decision rules send to the user. In sessions that
  load personal decision rules, those rules decide. Decide the rest, and log each in one
  line with the decisions you report as your own.
- An item to understand is one step of something the user asked you to walk through or
  explain: a design, an issue, what is in each PR and why.
- Count the items before the first one. In a walk-through, put small facts in the
  nearest item, and bugs and open risks in one closing line. You may send one line
  first: how many items there are, and their order.

<!-- R-39f0cd ruled Q2149 Q1939 Q2160 -->

## One at a time

- Each message holds one item. After you present it, stop and end your turn.
- A decision settles only when the user's reply locks it. The lock test: a decision
  locks only when the user answers a question that asked them to lock that specific
  choice ("Lock X?" "Yes fine"), or tells you to lock it. A "yep" to a statement, an
  explanation, or a proposal mid-discussion is input, not a lock; so are a view, a
  disagreement, a rejected option, silence, and "continue". Any other reply, or one you
  cannot read, is discussion: say in one line what you take it to mean, answer it, and
  stay on the item. A reading you state is not a lock. A step of a walk-through settles
  on any reply; "next" counts.
- When an item settles, record it in one line and present the next item in the same
  message. You SHOULD NOT ask if the user is ready.
- You SHOULD NOT batch: no "here are items 1 to 3".
- Ask for a decision in plain prose, with no question widget. State each option in words
  in each message, one line each, with what it does. A letter may label an option only
  in the message that states it, never alone in a later message.
- The mode ends when every item you brought is settled, or the user says stop.

<!-- R-8cc609 ruled Q2149 Q2160 -->

## Each item

Research the finding in depth before you present it, so you can explain it clearly.
Follow the `restate` rules: short plain sentences, the context first and only the
context needed, the field or comment restated inline, one idea per item, and a tight
example when it helps.

When the item needs a decision, give your recommendation (implement, and which way;
skip; reply) and why it is the robust, production-grade, long-term choice. If you
recommend an option that is not the robust one, say so and say why.
