---
name: ux-work
description: >
  Process for UI and UX work and UI prototypes on the Console, Lyra and Pluto
  components, the Portal, and the docs site. Use whenever a change affects how something
  looks or behaves (CSS, layout, spacing, color, type, icons, motion, modals, forms,
  menus, keycaps, overflow, interaction flows), whenever you build UI options for the
  user to try, and whenever you research or redesign a component, symbol, or
  interaction. For a redesign, load `design` first for the approach. A fix keeps today's
  values and changes only what causes the named problem. A redesign starts with a
  references note from real products, sent before anything is built. Its research runs
  here, not in a general research skill.
---

# UX work

`docs/agents/ux/principles.md` holds the principles and loads with the `AGENTS.md` file
of each UI package. Each component group (menus, forms, statuses, and the rest) has its
own file in `docs/agents/ux/`; the keyword index in the principles file names it. Read
the file for each part you change. This skill holds the process. In the design stage it
carries three methods: prior art for UI, the references note, and the prototype loop.
The approach that picks them comes from `design` section 1. The rules here use MUST,
SHOULD, and MAY as root `AGENTS.md` "How rules work" defines them.

<!-- R-e6378f ruled Q2149 -->

## Fix or redesign

Name the mode before you start.

- A **fix** solves a named problem in something that exists, and keeps the rest. Do
  steps 1 to 8.
- A **redesign** makes a new design for a component, symbol, or interaction, and today's
  version is not the reference. Do the research steps first, then steps 2 to 8.

Work whose brief, hand-off, or approach says redesign stays a redesign until the user
says otherwise. A problem the user names during it goes into the references note; it
does not start a fix. A prototype skips polish, never the research.

<!-- R-925679 ruled Q2149 Q2158 -->

## Research for a redesign

A redesign starts with the approach (`design` section 1). Then:

1. **Study real products.** Look at the products that solve the same problem best,
   starting from the prior art in `docs/agents/ux/prior-art.md`, and at the closest
   product in another domain (for snap to grid, a circuit schematic tool such as KiCad).
   Include products outside industrial software. You SHOULD research how SCADA products
   serve operators, and learn the UI conventions users read, such as P&ID symbols. The
   bar for beauty (look, motion, and color) SHOULD come from the best modern software,
   and the austere SCADA style never limits a design. Open each product in the browser,
   view screenshots or videos, and try the product where you can. A text summary is not
   research. A brief for a research agent asks for the references and screenshots, with
   no word limit. An input the user marks secondary gets one line in the brief, so it
   does not steer the research.
2. **Write a references note.** For each reference, give what you looked at, a link or a
   screenshot, and what carries over to Synnax. Check each claim a decision or a
   question rests on when a check is in reach. Mark each claim you could not confirm.
   Research is done when no decision and no question rests on an unconfirmed claim. For
   a redesign or a new interaction, send the note to the user or the coordinator before
   the first build.
3. **State the theory.** Every option rests on the research and a stated theory: the UX
   principle it applies and the reference it draws from. For a schematic visual element,
   write the theory before any specimen. Show the theory with the built options; do not
   wait for a reply on it first.
4. **Pick two or three directions** from the note. They differ in idea, not only in
   values. Build them with steps 2 to 8, show the note with the options, and name the
   reference and the principle behind each option.

<!-- R-89e932 ruled Q2149 -->

## Process

1. **Start from the named problem.** Say the problem in one sentence. Keep every value
   that does not cause it, even when a reference product uses another value.
2. **Fix it in one place.** Prefer a fix in the Lyra component or token that all callers
   share over an override at each call site. Use rem and the existing tokens. When that
   fix changes callers nobody named, list them and raise it in one line before you make
   it.
3. **List what each selector matches.** A rule on `.pluto-btn` also styles inputs,
   switches, list items, menu items, tabs, and select triggers. Before you show a CSS
   change, list every component its selectors match. You SHOULD NOT put a global change
   (a token value, font smoothing) in the same change as a scoped one.
4. **Build it in the real product.** Change a running dev server with real or demo data,
   never a mock page or a still: `pnpm dev:console-vite` serves the Console to a
   browser, and `pnpm dev:portal` and `pnpm dev:docs` serve the sites. Between tweaks,
   skip lint, type checks, and tests; verify once the design settles.
5. **Audit it yourself first.** Walk it in the running dev server with the browser tool
   (the Claude browser extension where it is installed), in light and dark, on every
   surface the change claims to cover, by the principles in
   `docs/agents/ux/principles.md`. A headless capture does not count as the inspection;
   use headless Playwright for comparison, measurements, and WebGL checks. In a headless
   light and dark capture (`page.emulateMedia({ colorScheme })`), the Console follows
   that setting only while its theme is System. To check several window sizes, load the
   page in an iframe overlay of each size: the browser tool's resize does not change the
   viewport after the first call. Read values with `getComputedStyle`; never guess them.
   Critique as a designer: hierarchy, shared edges, spacing, clutter. Fix and look again
   until it holds up.
6. **Show the options live.** In design, or when the approach asks for a demo, show one
   proposal, or a few real options, against today, with today first. In the Console, put
   the options behind a switch in the running dev Console, one switch per open choice. A
   small live demo or a slice of real UI, such as a page that uses the real parts, is
   also fine. When the user asks to compare two looks, build both. For a "make these
   match" request, show three or more values around the geometric match and let the user
   pick. Give the URL and the account to use; the user types no command. You SHOULD NOT
   show stills, image sheets, or a grid of variants built from reference numbers. Lock
   nothing before the user has seen it live. A new screen or a major UI change gets a
   live demo for the user before code review starts. In production, a fix that the
   approach does not demo is checked by step 5 and the feature's deep pass.
7. **Write down what locks.** When the user locks an option, delete the other options,
   the switch, and the "today" baseline in the same turn. Add the locked value or rule
   to `docs/agents/ux/principles.md` or the component group's file in `docs/agents/ux/`
   in the same PR. A rule the user chose to keep local, such as the Console navigation
   model, stays out of the repo unless the user asks.
8. **Update the tests that read the UI.** A changed placeholder, label, role name, or
   class can break Console specs and the helpers in `integration/console/`. Search both
   for the old text, and update them in the same PR.

## Lay out a form

Use these steps for a new form, and for each field you add to one. The rules they apply
are in `docs/agents/ux/forms.md`.

1. **List every field** with who sets it, how often, its default, and what fails when
   nobody touches it.
2. **Question each field.** Drop one that the product can find out or default. Keep one
   name for one kind of field across all forms.
3. **Decide what stays in view.** A field stays when the task might fail on a typical
   case if nobody touches it. The rest goes in closed sections (`Form.OptionalSection`).
4. **Group by topic, and name each group after what is in it.** "Advanced" and "Other"
   name nothing.
5. **Order the groups as the person meets the facts,** and the fields inside each group
   from the one that decides the others. A field that a choice reveals comes right after
   that choice, and moves nothing else.
6. **Give each field its line.** Two fields share a line only when both are short and
   are parts of one answer. Free space is no reason.
7. **Check every state, not only the first.** Set each choice, fill each list, and force
   each error, at 1280x800, 900x700, and 480x800, in light and dark. Nothing scrolls
   sideways, no label is cut, and the fields above a choice do not move.
8. **Compare it with its siblings.** Open the closest two forms beside it. The same
   field has the same name, place, and width in all three.

Scratch files (option switches, demo data writers, inspection pages) SHOULD NOT be
committed. Remove them when the user locks an option (step 7), and before any commit;
prove it with `git status`.
