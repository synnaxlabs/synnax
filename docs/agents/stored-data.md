# Stored data principles

These apply to every shape the Core stores, imports, or exports, and to links between
records. Where each domain keeps its facts is in `domain-model.md`.

## 10. Stored data

<!-- R-393c54 ruled Q2004 Q2055 -->

**You SHOULD design the stored shape first, because it outlives the code**

- Default:
  1. One copy of each fact: store a key and read the fact from its owner. A schematic
     symbol, for example, reads a shared item live by key. Keep a copy only when one
     owner keeps it in step in the same write, or when it records the past. A record
     that customizes a template stores only the user's changes, not copied defaults.
     Built-ins follow item 14.
  2. One writer per field.
  3. The Core makes every key. An identity from outside Synnax is an indexed field.
     Stored data lives in the Core, the source of truth for migrations. Session state of
     the Driver, the Console, and the clients is the exception.
  4. The narrowest correct type per field, never `any`. One of several kinds is a union.
  5. A shared base type only when every field means the same for every kind.
  6. A list when order matters. A map with typed keys when there is one entry per key
     and readers look entries up by key.
  7. Point at entries by key, never by position.
  8. Oracle is the one source of shape, defaults, and validation. When Oracle cannot
     express a clean shape, extend Oracle; generate code, never write it by hand. A rule
     every layer must enforce is written once in the schema as `@validate`; a
     cross-field rule that Oracle cannot express stays in the Core only. A schema
     `@validate` accepts every value that a stable release could store.
  9. Ownership and placement are separate fields.
  10. A shape changes only for a bug that no reducer fixes, or for a real user need.
  11. Stored data and imports always migrate, from frozen versions (the versions MUST
      rule in root `AGENTS.md`). Compatibility is owed only to stable releases. Stored
      configs migrate once, at Core start, never on decode. A key rename is a shape
      change and needs a migration. Plan a short cutover for a breaking change, not a
      long migration window, and flag a real lockout risk. The client API owes no
      compatibility (`client.md`, principle 8).
  12. A read accepts a record that an older rule allowed, and checks go on the write
      path (`oracle/AGENTS.md`, "Contextual validation"). A check MAY run again where
      its facts change after the write, as the Driver checks a config at deploy, and a
      client MAY check a stored value for its own use.
  13. Before you add a field or a type, ask whether a concept can be dropped instead. An
      optional field for an unfinished state costs complexity, so prefer a flow that
      does not store it. You MAY reuse an existing wire shape before you add a
      near-copy.
  14. A built-in, such as a named color or an enumeration, is a normal Gorp record with
      a fixed key, with no list of edits and no stored `internal` flag. Start-up creates
      a missing built-in with the shipped values and never updates one that exists. A
      release that changes a shipped value adds a one-time `gorp.Migration` that sets
      the field only where it still holds the old value. "Restore default" writes the
      shipped values.
- Why: stored data outlives every version of the code that wrote it. A bad shape costs a
  migration to fix, and a second copy of a fact drifts from the first.
- Deviate when: none beyond the exceptions in items 1 and 12.
- Generalizes to: imports, exports, and every layout or workspace the Console stores.
  Not to state that is never saved.
- Checked by: the plan review, before the code; Oracle's analyzer; and migration specs
  against data from the last stable release.

<!-- R-a6909b ruled Q2149 -->

- A base config type SHOULD name the trait it adds, such as `KeyedConfig`. A schema
  field that holds a key SHOULD use the typed key, such as `channel.Key`.

## 11. Links between records

<!-- R-451a45 ruled Q2017 Q1900 Q1465 -->

**The Core SHOULD own every link and check it in one place**

- Default:
  1. The schema declares each link and its delete rule. The store checks it in the same
     write. Inside a document too, the schema declares its references, the Core and
     TypeScript run the same generated cleanup, and an edge to a missing node does
     nothing.
  2. One copy of each link, held by the record that points. "Where used" comes from the
     store's index, not from a second stored field.
  3. Fields hold keys and follow renames. Text a person types holds handles, looked up
     again at each compile. A path that matches more than one thing fails and lists
     every match. A file format (Git files, YAML, bundles) names each record by its path
     of handles, not by key or by name. A name is for people: it can repeat, and no link
     or file names a record by it. Import resolves each path once and fails, naming the
     path, when it matches nothing that exists or that the file creates. Export writes
     current paths.
  4. Each kind of link has its own default on delete. A structural link refuses. An
     ownership link deletes with its target. A display link shows "deleted". A handle in
     text fails at the next compile and names the path. A link to a custom symbol
     refuses, and the dialog lists the uses. A stored channel key is weak: a symbol node
     keeps it and shows "deleted channel".
  5. A link can point at several types only when every type has the same role and delete
     rule.
  6. Clients work with typed keys, not resource IDs.
  7. Every route that writes links runs the same checks: the API, import, copy, restore,
     and migrations.
  8. Restore happens in the Core, under the original key.
  9. Build stored models relationship first. Keep links strong, and keep each resource
     out of another's export until the founder reviews import and export of linked
     records. A standalone export is fine.
- Why: the Core handles every reference for the user, in one place, so each link holds
  for every client and route. Design references and their history with care.
- Deviate when: the target lives outside Synnax, so the Core cannot check it. You MAY
  store a name and fail loudly when it is used.
- Generalizes to: every stored link: Core records, Console documents, Driver configs,
  Arc programs, schematics, and imports. Not to the client cache or pointers in memory.
- Checked by: the plan review, and specs that run each route that writes links.
