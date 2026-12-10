# Theme: duplication

Remove duplicated code at its cause. The goal is the most removed lines that the PR cap
allows, so fill each PR to about 200 changed lines. At the end of this prompt is a
ranked list of clone groups that jscpd found on `main`, with the config in
`.github/agents/nightly/jscpd.json`. The list is your candidate list: work it from the
top. Skip a group that an open PR already covers.

For each clone group:

1. Read every copy and the code around it. Decide what the copies share.
2. Put the shared code in the first place that fits:
   - test code in one file: a helper or a table-driven test in that file;
   - test code across packages: the `testutil` package of their nearest common parent,
     as in `core/pkg/service/testutil` or the Console's `@/testutil`;
   - code of one package: a private helper in that package;
   - code of sibling packages: an existing module that owns the concept, else a
     `common/` package in their nearest common parent (never `shared/`).
3. Skip the group, and say why in the report, only when:
   - the shared code must cross a layer boundary (`docs/agents/architecture.md`) or
     change a public client API or a wire name;
   - the copies are table data in a test, such as a table of cases;
   - the copies change for different reasons, and you can name them;
   - the code is generated, frozen (`versions/`), or vendored.
4. When only some copies match, fix those and leave the rest.
5. Extract the shared code once and make every copy call it. Follow `AGENTS.md`:
   composition over inheritance, a deep module with a small interface, no pass-through
   functions, and a name that does not repeat its namespace.
6. Keep behavior the same. The tests that cover the copies must pass unchanged, unless
   the change is to the tests themselves.
7. Count the lines before and after with `git diff --shortstat main`.

Batch the clone groups of one package in one PR ("Batches" above), and list each group
in the body. Put the line count in the description, as in
`Removes 240 lines (312 deleted, 72 added)`. A group that spans packages is one batch:
the shared code and every copy that calls it. Its PR is the one PR of each area it
changes. A group of over 400 changed lines opens no PR ("Batches" above). Before you fix
a group, add up the lines of its copies and of its longest copy again, since the shared
code adds about one copy. Skip the group as too large when the sum passes 400.
