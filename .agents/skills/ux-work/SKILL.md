---
name: ux-work
description:
  Process for UI and UX work on the Console, Lyra and Pluto components, the Portal, and
  the docs site. Use whenever a change affects how something looks or behaves (CSS,
  layout, spacing, color, type, icons, motion, modals, forms, menus, keycaps, overflow,
  interaction flows), whenever you propose a visual design, and whenever you research or
  redesign a component, symbol, or interaction. A fix keeps today's values and changes
  only what causes the named problem. A redesign starts with a references note from real
  products, written before anything is built.
---

# UX work

`docs/agents/ux/principles.md` holds the principles and loads with the `AGENTS.md` file
of each UI package. The other files in `docs/agents/ux/` hold the rules for each
foundation and component. Read the file for each part you change. This skill holds the
process.

## Fix or redesign

Name the mode before you start.

- A **fix** solves a named problem in something that exists, and keeps the rest. Run
  steps 1 to 8.
- A **redesign** makes a new design for a component, symbol, or interaction, and today's
  version is not the reference. Run the research steps first, then steps 2 to 8.

A prototype skips polish, never the research.

## Research for a redesign

1. **Study real products.** Look at the products that solve the same problem best,
   starting from the prior art in `ux/principles.md`, and at the closest product in
   another domain (for snap to grid, a circuit schematic tool such as KiCad). Open each
   one in the browser, view screenshots or videos, and try the product where you can. A
   text summary is not research. A brief for a research agent asks for the references
   and screenshots, with no word limit.
2. **Write a references note.** For each reference, give what you looked at, a link or a
   screenshot, and what carries over to Synnax. Mark each claim you could not confirm.
   Research is done when no decision rests on an unconfirmed claim.
3. **Pick two or three directions** from the note. They differ in idea, not only in
   values. Build them with steps 2 to 8, show the note with the options, and name the
   reference behind each option.

## Process

1. **Start from the named problem.** Say the problem in one sentence. Keep every value
   that does not cause it, even when a reference product uses another value.
2. **Fix it in one place.** Prefer a fix in the Lyra component or token that all callers
   share over an override at each call site. Use rem and the existing tokens.
3. **List what each selector matches.** A rule on `.pluto-btn` also styles inputs,
   switches, list items, menu items, tabs, and select triggers. Before you show a CSS
   change, list every component that its selectors match. Never put a global change (a
   token value, font smoothing) in the same change as a scoped one.
4. **Build it in the real app.** Change a running dev server, never a mock page:
   `pnpm dev:console-vite` serves the Console to a browser, and `pnpm dev:portal` and
   `pnpm dev:docs` serve the sites.
5. **Judge the renders.** Capture light and dark with headless Playwright
   (`page.emulateMedia({ colorScheme })`). The Console follows that setting only while
   its theme is System. Read values with `getComputedStyle`; never guess them. Critique
   each capture as a designer: hierarchy, shared edges, spacing, clutter. Fix and
   capture again until it holds up.
6. **Show one proposal against today.** For a visual choice, show a few real options
   next to each other on one page, with today first. Never show a grid of variants built
   from reference numbers.
7. **Write down what locks.** When the founder accepts a value or a rule, add it to
   `docs/agents/ux/principles.md` or the matching component file in `docs/agents/ux/` in
   the same PR.
8. **Update the tests that read the UI.** A changed placeholder, label, role name, or
   class can break Console specs and the helpers in `integration/console/`. Search both
   for the old text, and update them in the same PR.
