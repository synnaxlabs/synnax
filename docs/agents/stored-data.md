# Stored data principles

These apply to every shape the Core stores, imports, or exports, and to the links
between records. Each is a default: follow it, or break it with a deviation record (root
`AGENTS.md`, "How rules work"). What the user sees when a change touches links is in
`ux/principles.md`, "Friction and safety".

## 10. Stored data

**Design the stored shape first; it outlives the code** (default)

- Default:
  1. One copy of each fact: store a key and read the fact from its owner. Keep a copy
     only when one owner keeps it in step in the same write, or when it records the
     past.
  2. One writer per field.
  3. The Core makes every key. An identity from outside Synnax is an indexed field.
  4. The narrowest correct type per field, never `any`. One of several kinds is a union.
  5. A shared base type only when every field means the same for every kind.
  6. A list when order matters. A map with typed keys when there is one entry per key
     and readers look entries up by key.
  7. Point at entries by key, never by position.
  8. Oracle is the one source of shape, defaults, and validation.
  9. Ownership and placement are separate fields.
  10. A shape changes only for a bug that no reducer fixes, or for a real user need.
  11. Stored data and imports always migrate, from frozen versions. Compatibility is
      owed only to stable releases. A key rename is a shape change and needs a
      migration. The client API owes no compatibility.
  12. A read never refuses a record that an older rule allowed. Checks go on the write
      path (`oracle/AGENTS.md`, "Contextual validation").
  13. Before you add a field or a type, ask whether a concept can go instead.
  14. The shape is reviewed before the code.
- Why: stored data outlives every version of the code that wrote it. A bad shape costs a
  migration to fix, and a second copy of a fact drifts from the first.
- Deviate when: a measured performance need asks for a copy. One owner then keeps it in
  step in the same write. A control system needs performance before integrity.
- Generalizes to: imports, exports, and every layout or workspace the Console stores.
  Not to state that is never saved.
- Checked by: the plan review (the shape comes first), Oracle's analyzer, and migration
  specs against data from the last stable release.

## 11. Links between records

**The Core owns every link** (default)

- Default:
  1. The schema declares each link and its delete rule. The store checks it in the same
     write.
  2. One copy of each link, held by the record that points. "Where used" comes from the
     store's index, never from a second stored field.
  3. Fields hold keys and follow renames. Text a person types holds names, looked up
     again at each compile. A name that matches more than one thing fails and lists
     every match.
  4. Each link has a kind, and the kind sets what happens on delete. A structural link
     refuses. An ownership link deletes with its target. A display link shows "deleted".
     A name in text fails at the next compile and names the path.
  5. A link can point at several types only when every type has the same role and delete
     rule.
  6. Clients work with typed keys, not resource IDs.
  7. Every route that writes links runs the same checks: the API, import, copy, restore,
     and migrations.
  8. Restore happens in the Core, under the original key.
- Why: a link checked in one place holds for every client and every route. A second
  stored copy drifts.
- Deviate when: the target lives outside Synnax, so the Core cannot check it. Store a
  name and fail loudly when it is used.
- Generalizes to: every reference between records, Arc programs and schematics included.
- Checked by: the plan review, and specs that run each route that writes links.
