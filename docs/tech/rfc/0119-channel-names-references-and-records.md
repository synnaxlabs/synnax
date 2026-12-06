# 119 Channel names, references, and records

- **Author**: Emiliano Bonilla
- **Date**: 2026-11-19
- **Related**:
  [RFC 0039 - Server-side metadata import/export](0039-server-side-import-export.md),
  [RFC 0052 - Server-side bundle import/export](0052-server-side-bundle-import-export.md),
  [RFC 0082 - Arc user modules](0082-arc-user-modules.md),
  [RFC 0092 - Status notifications](0092-status-notifications.md),
  [RFC 0099 - Toolbar tree search](0099-toolbar-tree-search.md),
  [RFC 0100 - Gorp references](0100-gorp-references.md)

## 0 Summary

A channel name does four jobs today: hardware address, place, label, and reference in
Arc text. Names are identifiers, unique across the Core, and nothing shows what uses a
channel. This RFC makes a channel name free text that is unique in its folder, with a
full path computed on read. Every stored channel key becomes a tracked link, so clients
can ask what uses a channel. Arc programs and calculations keep paths in text, look each
one up again at each compile, and follow renames. Every rename, move, and delete gets
one plan. A deleted channel leaves a tombstone at its path, so a channel made again
there heals the display links, and a path keeps its history when another channel takes
it. A calculation becomes its own record. The channel record shrinks to seven fields,
and Gorp is the only proof that a channel exists. RFC 0120 owns clocks, the wire, and
the key counter. RFC 0121 owns the Cesium formats and the storage half of a delete.

## 1 Motivation

- **Names**: A name must be an identifier and unique across the Core
  (`core/pkg/service/channel/writer.go:898-973`). An instrumentation engineer cannot
  name a channel `PT-FU-01`, and two stands cannot both hold `pt_01`. A start flag turns
  both checks off, and a single read of a duplicate name keeps one match with no error
  (`gorp/entries.go:47-65`).
- **Where-used**: Gorp keeps a reverse index for each link, but no channel API reads it,
  and schematic symbols, table cells, and Arc text hold keys or names that nothing
  tracks. A test operator who deletes a channel learns what broke from the screens.
- **Renames and records**: A rename breaks every Arc program and calculation that names
  the channel, and the calculation lives on the channel record
  (`schemas/synnax/channel.oracle:153-161`).

## 2 Vocabulary

- **Folder**: A group whose scope is `channel`. Folders are the namespaces.
- **Name**: The local name of a channel or folder. It never holds `.`.
- **Path**: Folder names from the top down, then the name, joined by `.`. Computed.
- **Link**: A stored key that Gorp tracks. A weak link survives its target's delete.
- **Plan**: Every record that an action touches, the choices for each, and the default.
- **Tombstone**: The path and history of a deleted channel, kept so that a new channel
  at the path heals the links to the old one.
- **Rewire**: A rename onto a path that another channel holds. The path and its history
  move to the renamed channel.
- **Measured read**: A read of a channel with the data of the channels that held its
  path before it.

## 3 Principles

1. **Gorp is the only channel registry**: Storage with no channel record is waste.
2. **One copy of each link**: The holder stores it. The channel holds no link back.
3. **Text keeps names, fields keep keys**: A person types text, so text holds paths, and
   each compile looks each one up again: a path names a measurement, and the port, the
   sensor, and the key are details under it. A field that a picker sets holds a key.
4. **Nothing is derived twice**: A path, a use list, and a status are filled on read.
5. **A lower layer learns a rule, never a type**: Gorp learns "unique in a space" and
   "weak", and the group service learns "sibling names are unique". Not "channel".
6. **Ambiguity fails and names every match**: No lookup keeps the first of several.
7. **Every link change is one plan**: `channel/tree` and `impact` plan a rename, move,
   or delete in one plan format, the caller picks, and one transaction applies it. A
   create heals with the defaults (§4.12).

## 4 Design

### 4.0 The channel record

Channel v1 shipped in `core/v0.61.0` and is still the version of `core/v0.62.0`. Phases
1, 3, 10, and 17 share v2: a phase edits v2 in place while no stable release holds it,
and mints the next version with the same lines if one does. RFC 0120 Phase 50 builds v3,
after index channels stop being channels.

| Field         | Bytes         | v1  | v2, Phase 1 | v2, Phase 3 | v2, Phase 10 | v2, Phase 17 | v3  |
| ------------- | ------------- | --- | ----------- | ----------- | ------------ | ------------ | --- |
| magic `ORC`   | 3             | x   | x           | x           | x            | x            | x   |
| `key`         | 4             |     |             |             |              |              | x   |
| `name`        | 4 + n         | x   | x           | x           | x            | x            | x   |
| `leaseholder` | 2             | x   | x           | x           | x            | x            |     |
| `data_type`   | 4 + t         | x   | x           | x           | x            | x            | x   |
| `is_index`    | 1             | x   | x           | x           | x            | x            |     |
| `local_key`   | 4             | x   | x           | x           | x            | x            |     |
| `local_index` | 4             | x   | x           | x           | x            | x            |     |
| `virtual`     | 1             | x   | x           | x           | x            | x            | x   |
| `concurrency` | 8             | x   | x           | x           | x            | x            |     |
| `internal`    | 1             | x   |             |             |              |              |     |
| `operations`  | 1, or 5 + ops | x   | x           |             |              |              |     |
| `expression`  | 4 + e         | x   | x           |             |              |              |     |
| `group`       | 1 or 17       | x   | x           | x           | x            | x            | x   |
| `description` | 4 + d         |     |             |             | x            | x            | x   |
| `rewires`     | 1, or 5 + 12r |     |             |             |              | x            | x   |
| Example       |               | 69  | 68          | 63          | 67           | 68           | 53  |

The Pebble key is `gorp.Channel` (12 B) and the big-endian key (4 B)
(`gorp/internal/key/key.go:24-33`, `:90-105`). The value is the Orc form: the magic,
then each field in order with no tag and no version (`x/go/encoding/orc/codec.go:25`,
`:112-125`). Integers are big-endian. A string is a 4-byte length and its bytes. An
optional is a presence byte and the value. The example is `PT-FU-01`, `float32`, stored,
no description, in a folder. In v3:

```
4F 52 43                                             magic
00 10 00 01                                          key 1048577
00 00 00 08 50 54 2D 46 55 2D 30 31                  name "PT-FU-01"
00 00 00 07 66 6C 6F 61 74 33 32                     data_type "float32"
00                                                   virtual
00 00 00 00                                          description
01 0F 8F AD 5B D9 CB 46 9F A1 65 70 86 77 28 95 0E   group
00                                                   rewires
```

`schemas/synnax/versions/channel/v2.oracle` keeps the imports of `v1.oracle`. Phase 1
also keeps the alias lines of `OperationType` and `Operation`:

```
Key = v0.Key
LocalKey = v0.LocalKey
Name = v0.Name
Channel struct extends v1.Channel {
    -internal                   // Phase 1
    -operations                 // Phase 3
    -expression                 // Phase 3
    description string = ""     // Phase 10
    rewires     Rewire[]?       // Phase 17
}
```

The end state, as the live file declares it. `v3.oracle` holds the same `Channel` with
only `@key`, `@go marshal`, and `@go migrate`. `Rewire` is new (§4.13):

```
Channel struct {
    key         Key            { @key }
    name        Name           { @index sorted  @search }
    data_type   telem.DataType
    virtual     bool
    description string = ""    { @search secondary  @validate max_length 1024 }
    group       group.Key?     { @group scope channel  @group namespaced
                                 @ref kind place  @ref on_delete detach }
    rewires     Rewire[]?
}

Rewire struct {
    from Key = 0               { @ref direction read  @ref kind use
                                 @ref on_delete weak }
    at   telem.TimeStamp
    @go marshal
}
```

- **Key**: A `uint32` for life. No number changes: v3 stores
  `leaseholder << 20 | local_key`. No key is reused: the counter write is its own synced
  commit before the record commits (`x/go/kv/counter.go:56-64`,
  `x/go/kv/pebblekv/pebblekv.go:92-94`, `:114-126`). From Phase 3, no code routes on key
  bits (`core/pkg/distribution/channel/channel.go:52`). RFC 0120 owns the counter and
  its cap, and its TypeScript cache trusts the Core it is connected to, not
  `leaseholder` (RFC 0120 §4.4).
- **`rewires`**: The channels that held the path before this one, oldest first (§4.13).
  It is absent on a channel that no rewire or heal has touched.
- **`data_type`** and **`virtual`**: The type for new writes, stored as its name, and
  true for a channel whose samples are never stored. The framer reads both at writer
  open. `description` is free text for people. Computed on request: `path` and `uses`.
  `APIChannel` drops `internal`, `expression`, `operations`, and `status`
  (`core/pkg/api/channel/channel.go:224-237`).
- **Built-in channels**: A built-in channel is one that a Core service makes for its own
  work. The stored `internal` flag goes. NEW `Writer.Declare` finds each such channel by
  name at the root, or creates it, and adds the key to a set on the channel service
  (precedent: `core/pkg/service/task/service.go:231-250`). The delete and rename guards
  (`writer.go:979`, `:1027`), a new guard that refuses a move of a built-in, Arc
  (`resolver.go:44`, `:82`), the `Hidden` hook (`resource.go:26`), and the `built_in`
  filter line read the set. No route serves it: the filter line is the one way to ask.
  The line becomes a typed line of an operator type, `built_in filter.Bool`, which
  Oracle generates like a bare line in every client, so a caller writes `built_in=False`
  or `{eq: false}`. Built-in is the one word in every layer: `built_in` on the wire and
  in Python, `builtIn` in TypeScript, and `BuiltIn` in Go. The create parameter
  `internal` goes from both clients. The TypeScript client keeps the set privately for
  its cache, filled by one retrieve with `builtIn` true per epoch. `Declare` takes the
  key out of the set that the license check counts (`service.go:119-121`).
- **Name clash with a built-in**: `Declare` adopts a channel at the root with the same
  name, `data_type`, and `virtual`, unless a calculation computes it. Any other holder
  of the name is a user channel: `Declare` renames it with the first free suffix and
  writes a warning status. The rename stores the old path in its transaction, and
  `Declare` creates the built-in at once, since its callers take the key at open
  (`core/pkg/service/task/service.go:231-250`). The rename's text pass runs later from
  the stored path (§4.11). Until Phase 31 it looks in every folder. A release that
  changes the shape of a built-in ships a migration that edits the record in place.

### 4.1 Names and folders

- **Rule**: A NEW check in `core/pkg/service/channel`, the one home of the rule for
  channels and channel folders (precedent: `validate.IsIdentifier`,
  `x/go/validate/identifier.go:18`). A name is valid UTF-8, is not empty after trimming,
  and holds no `.` and no character that shows as nothing or as a space other than
  U+0020: the categories `Cc`, `Cf`, `Zl`, `Zp`, and `Zs` except U+0020, the default
  ignorable code points, and U+2800 (Braille pattern blank). Look-alike letters of two
  scripts are out of scope. `PT-FU-01` and `Stand A` are legal. Group's folder writer
  checks the rule on each create, rename, and move of a folder of scope `channel`,
  through a check per scope that `layer.go` injects, so `group` imports nothing of
  `channel`. Other folder types take no rule, as on `main`.
- **One form**: The Core stores a name in NFC: it normalizes a name on write and a
  lookup string on read (`x/go/go.mod:26`). Two names are the same when their bytes are.
- **Until the quotes land** (§5): Channel folder names take the rule from Phase 6.
  Channel names keep `main`'s rule and message, `^[a-zA-Z_][a-zA-Z0-9_]*$`, on a default
  Core. A Core that runs with name validation off checks no syntax, as on `main`, except
  that a name holds no `.` and is valid UTF-8, which paths need (§4.9). Its flag also
  switches the dashed-name lexer of Arc (`core/cmd/start/flags.go:38`,
  `arc/go/parser/parser.go:47-49`, `:62-86`). No name is refused for being an Arc
  keyword. Phase 6 checks only a name that a write sets or changes, so a stored name
  that breaks a rule stays writable, and Phase 7 renames only what paths and uniqueness
  need (§4.9). With the quotes, channel names take the rule, and the flag and the dashed
  lexer go (Phase 8), after Phase 7 quotes stored dashed text. From Phase 6 the LSP
  rename writes the Form of §4.5.
- **`gorp.UniqueIndex`** (NEW, on `index.Lookup`,
  `gorp/internal/index/lookup.go:22-30`): `Name`, `Space`, and
  `Value func(*E) (V, bool)`, where false exempts an entry. Every index of one `Space`
  on a DB shares one set of values, as references find tables by name. The check runs
  beside the reference check (`gorp/writer.go:169-173`) and sees the writes staged in
  the transaction. It skips a write whose value equals the value that the transaction
  holds for that key, so a stored duplicate stays writable and never spreads. A clash
  fails with NEW `gorp.UniqueError`, which names the holder and wraps
  `query.ErrUniqueViolation` (`x/go/query/errors.go:24`).
- **Create pre-check**: A channel create checks its new names with one retrieve on the
  unique index, in its transaction and before `Allocate`, with the same error and
  position. So a create that fails spends no key: the key counter persists outside the
  transaction and stays capped until RFC 0120 Phase 50. The check at commit stays the
  one rule for uniqueness, across a race too. A race of two creates into one name can
  still spend the keys of the one that loses, as on `main`.
- **The sibling space**: The value is NEW `group.Sibling{Parent Key; Name string}` (32
  B), with the zero parent at the root. `@group namespaced` on a member's group field
  (precedent: `@group pinned`, `oracle/domain/group/group.go:157`) makes Oracle generate
  two indexes in the space `namespace.<scope>`: one on the member table with (folder,
  name), and one on the group table with (parent, name) for groups of that scope. One
  structure then refuses two channels, two folders, and a channel and a folder with one
  name in one parent, on every create, rename, and move. Today's move runs no name check
  (`writer.go:96-119`). The group service gains no code.
- **Before the flip**: Phase 9 registers the sibling space, and Phase 4 a hand-written
  unique index on the channel name alone, so names stay unique across the Core. Phase 31
  deletes that index. `RetrieveIfNameExists` (`writer.go:66`) with a folder matches
  (folder, name). With none, it keeps `main`'s match until Phase 31: the name in any
  folder. Under the Core-wide index a name has one holder, apart from repeats that
  `core/v0.62.0` stored, which keep `main`'s pick, the highest key. So the match is not
  ambiguous. A match by path can only fail there: when a channel of that name sits in a
  folder, the Core finds nothing at the root, and the index refuses its create, so a
  service fails to open. Phase 31 makes the match exact by path, in the PR that deletes
  the index.

### 4.2 Paths

- **Compute**: `channel.Service` builds paths over `group.Service.Ancestors`
  (`core/pkg/service/group/service.go:165-209`), only when `include_path` asks. The API
  leaves `path` absent when the subject cannot retrieve every folder on it, and a lookup
  through such a folder matches nothing.
- **Display paths**: The TypeScript client builds each channel's path from its name and
  the cached folders that the Core sent, so a rename or a move shows with no fetch. No
  request sends the built path: every request names a channel by key or by the text that
  the user typed, and the cache of the TypeScript client compares that text with the
  built path ("Clients"). A missing folder or a cycle leaves the path absent, never
  partial. One set of cases (names, nesting, NFC) runs in the Core's path spec and in
  the client's, so the two joins cannot drift.
- **Lookup**: Every channel lookup is a key or a path. A request takes each channel as
  the user typed it, and the Core applies the whole rule: key or path, NFC, and the
  folders that the caller cannot retrieve. The cache of the TypeScript client answers a
  lookup by the same rule, or sends it to the Core ("Clients"). The name is the last
  segment of a path. A string with no `.` is the channel of that name at the root. A
  path is exact from the root (NEW `MatchPaths`): the walk splits the text at `.` and
  probes the sibling space once per segment, with no record read. No lookup matches a
  name in any folder: a delete, a data delete, a rename, a retrieve that acts, a writer,
  a streamer, and `RetrieveIfNameExists` with no folder take keys or paths (§4.1 has its
  order). So no lookup is ambiguous.
- **Clients**: While its change stream is live and a reconcile succeeded after it last
  went live or missed changes, the TypeScript client answers a lookup from its cache
  when each lookup of the request finds exactly one cached channel: a key, or a path in
  NFC that the client builds from the folders it holds, for a channel whose path the
  Core sent while it sat in its current folder. No edit on the channel or its folders
  may wait for the Core. Change events keep the folders and channels current, so a
  rename or a move makes the old path miss. Otherwise the client sends the whole request
  to the Core. A list retrieve returns each channel once, at the first lookup that finds
  it, from the cache or from the Core; `lookUp` returns one channel for each lookup,
  repeats included. When the caller's access changes, the Core sends a missed marker on
  the change stream, and the client reads its cached records again, which evicts each
  folder that the caller can no longer retrieve. The Core's path spec and the client's
  lookup spec run one set of cases. No other client splits, resolves, or normalizes the
  channels of a request. A delete and a data delete look up and act in one transaction.
  A stream does one lookup before it opens, since the client needs the data type of each
  channel for the frame codec, and that lookup takes the same input.
- **Not found**: The error names the fix: "pt_01 does not exist. Did you mean
  stand_a.pt_01?" It lists only channels that the caller can retrieve.
- **Search**: The explorer's search filter, `names` (`MatchNames`,
  `core/pkg/service/channel/retrieve.gen.go:188`), matches the local name in any folder.
  It returns every match and never acts.
- **Number rule**: A number is a key, and a string is a path. No string falls back to a
  key: a channel named `2024` would change what a call returns. The rule covers lookups
  only. A stored value that the schema types as a channel key still parses from text: a
  JSON object key, and the TypeScript key schema that accepts a numeric string
  (`client/ts/src/channel/types.gen.ts:20-25`). Until the quotes land, a digit-only
  string is still a key, as on `main`: a default Core accepts no channel name that
  starts with a digit (§4.1).
- **Arc**: From Phase 31, a bare name is the root channel of that name, as in every
  lookup, and a channel in a folder needs its path: a new channel in another folder must
  never change what a working program means. Files, export, and import use exact paths
  only. Until Phase 31 the Arc and calculation compiles keep `main`'s bare match in any
  folder. While the Core-wide index stands, a bare name has one holder (§4.1), so the
  match cannot be ambiguous, and a new channel in another folder cannot change what a
  program means. Phase 31 drops that index, makes a bare name the root channel, and
  rewrites stored bare names and the text that the Core itself writes to paths, in the
  same PR (§4.5). Until the quotes land, Arc cannot read a path through a folder whose
  name the bare lexer cannot read (a space, `-`, a keyword, a leading digit). A program
  that needs one breaks at Phase 31, under the guard below, and stays broken until the
  quotes land. Such a path fails compile with an error that says the folder name cannot
  be read in Arc yet and offers a folder rename. It never says that quotes are needed.
- **Bare-name guard** (until the quotes land): A broken program stays visible and never
  binds another channel unseen, since an Arc program can write commands. A compile at
  any time (a save, a deploy, a start, a reconfigure, a calculation) refuses a bare name
  only when the Arc's stored lists or a calculation's `reads` (§4.5) hold a channel of
  that name in a folder that Arc cannot read bare. That is the one case where the name
  would move the program to another channel. The error names the path and offers a
  folder rename. When the caller cannot retrieve the folder, the error names the
  channel's key and says that a user who can edit the folder must rename it. A failed
  compile keeps its lists, so the refusal holds until the fix. In every other case a
  bare name binds the root channel. When a visible channel of that name sits in such a
  folder, the compile adds a warning diagnostic (`x/go/diagnostics`), which the Arc
  editor shows, that names the path and offers a folder rename. A save and a deploy
  return no new warning. So no create stops a running program, and no owner is blocked
  by a folder that they cannot fix. The search of the not-found hint finds the folder
  channel, and the guard never binds by it. The plan of a delete, rename, or move of
  such a channel, or of its folder, lists each Arc and calculation whose text holds the
  bare name, since that name can bind another channel at the next compile. The guard and
  the warning land with Phase 31. With the quotes, the text pass writes each such token
  as the quoted path, and the guard goes.

### 4.3 References

- **Weak** (NEW `on_delete weak`, beside `Inline` at `gorp/reference.go:38-40`): A
  delete of the target leaves the holder unchanged and keeps the dead key in the reverse
  index. Gorp does not check that the target exists, so a copy, an import, or an undo
  can carry a dead link. It checks that the key was issued, through one optional
  predicate of the target table: the channel table answers from its key counter. A dead
  key passes; a key above the counter fails, so no new channel takes a key that a link
  holds. A key on the lease of another node counts as issued: the Core issues keys only
  on its own lease and the free lease, so no new channel can take it, and the links of a
  cluster from before `core/v0.61.0`, which removed `--peers`, stay. `DropDangling`
  clears a weak link whose key was never issued and keeps a dead one, so an import of
  raw keys drops the keys that this Core never issued instead of failing. A file names
  no Core, and single-node Cores issue the same first keys, so a raw key that this Core
  issued binds by key, and the import plan names its path here (§4.6).
- **Direction**: `@ref direction read | write` (NEW) says how the holder uses a channel.
  It sits on the key field or on a field above it. Gorp does not learn it. A reference
  carries one opaque `Tag uint8` (NEW) that Gorp stores and never reads, and Oracle
  writes the direction into it. A map by reference name cannot work: one name has two
  directions in two tables, and task config tables are named at run time. Access control
  maps only `place` and `use` (`core/pkg/api/bind/write.go:296-304`).
- **Dependents**: `Table.Dependents` returns NEW
  `gorp.Dependent{Holder, Reference, Kind, Tag}`. A Gorp filter over links takes a tag
  value, so "used by nothing" and "written by a task" are unions of reverse indexes with
  no Pebble read.
- **`uses`**: `APIChannel.uses Use[]?` with `@include`, after the secret precedent
  (`schemas/synnax/secret.oracle:44-52`). A `Use` is the holder's resource ID and the
  direction. One shared fill maps a task config to its task
  (`core/pkg/service/task/config/config.go:319`) and drops tombstones and holders that
  the caller cannot retrieve. Clients fetch `uses` again on one Core signal for every
  record type, `sy_reference_change`: one frame per commit that changes a link, naming
  each target whose holders changed by resource type and key, and no holder. A subject
  gets a target's sample only when it can retrieve the target and one holder whose link
  to it changed, so a change that only hidden records make shows nothing.
- **Retarget**: Oracle generates `Retarget func(e *E, to map[T]T)` for every key
  reference. The retargets of one action apply as one map, so a swap swaps the lines of
  a plot and keeps their styles. `Table.Retarget(from, to)` of `main`
  (`gorp/retarget.go:33`) needs both entries to exist and moves every holder, so a plan
  calls NEW `Table.RetargetHolders(to, holders...)`, which takes a dead key and moves
  only the holders that the plan picks: never a `rewires` link or a holder that keeps.
  The Tag stays the direction alone; the wiring site gives `channel/tree` the list of
  holders that `keep` instead (§4.11).

| Holder                       | Field                                                           | Kind              | On delete                                                | Direction       | On heal or rewire                                                                                                                                                                                                                              |
| ---------------------------- | --------------------------------------------------------------- | ----------------- | -------------------------------------------------------- | --------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Task configs                 | channel fields                                                  | `use`             | `restrict`, as today                                     | per field       | `keep`                                                                                                                                                                                                                                         |
| Line plot, log               | channel lists                                                   | `use`             | `weak` from Phase 33: "deleted channel"; `detach` before | `read`          | `retarget`                                                                                                                                                                                                                                     |
| Schematic symbol, table cell | channel fields                                                  | `use`             | `weak`: "deleted channel"                                | per field       | `retarget`; command fields `keep`                                                                                                                                                                                                              |
| Arc                          | `reads`, `writes`, and the channel inputs of graph node configs | `use`             | `weak`                                                   | `read`, `write` | Text pass (§4.5); an Arc's `reads` and `writes` lists follow the path; graph read inputs `retarget`, through the Arc's `Retarget`, which rewrites node configs and the list together; graph inputs that can write `keep`, as command fields do |
| Arc task                     | `reads`, `writes` of the deployed compile, in its drift record  | `use`             | `weak`                                                   | `read`, `write` | Never; a note until the next deploy                                                                                                                                                                                                            |
| Calculation                  | `output`                                                        | `place`, `unique` | `cascade`                                                | `write`         | Never                                                                                                                                                                                                                                          |
| Calculation                  | `reads`, `operations[].reset`, `primary`                        | `use`             | `weak`                                                   | `read`          | Text pass; `reset`, `primary` `retarget`                                                                                                                                                                                                       |
| Channel                      | `group`                                                         | `place`           | `detach`                                                 | none            | Never                                                                                                                                                                                                                                          |
| Channel                      | `index` (until RFC 0120 Phase 50)                               | `use`             | `restrict`                                               | `read`          | Never                                                                                                                                                                                                                                          |
| Channel                      | `rewires[].from`                                                | `use`             | `weak`: the span reads empty                             | `read`          | Never                                                                                                                                                                                                                                          |
| Tombstone                    | `rewires[].from`                                                | `use`             | `weak`                                                   | `read`          | Never                                                                                                                                                                                                                                          |
| Tombstone                    | `group`                                                         | `place`           | `restrict`                                               | none            | Never                                                                                                                                                                                                                                          |
| Status                       | `owner`                                                         | `place`, `unique` | `cascade`                                                | none            | Never                                                                                                                                                                                                                                          |

Nothing cascades to a channel (RFC 0100 §4.5). A delete runs through its plan (§4.11). A
heal moves a schematic's display fields to the channel that takes the path, but its
command fields (the command channel of a button, input, select, or setpoint, and the
commands and state command sources of an equipment symbol) keep the dead key, so no heal
rebinds an operator control (§4.12). With no picks a task holder defaults to `cancel`,
so a delete with no picks fails with the restrict error (`core/pkg/api/restrict.go:53`).

### 4.4 The calculation record

A calculation has no name and no folder: both are those of its output channel. The live
file `schemas/synnax/calculation.oracle` follows. Its v0 version file keeps the
declarations with the `@key` and `@go` lines only.

```
Key = uuid

Window struct {
    reset    channel.Key?       { @ref direction read  @ref kind use
                                  @ref on_delete weak }
    duration telem.TimeSpan = 0
    @go marshal
}

Operation union on type {
    min extends Window {}
    max extends Window {}
    avg extends Window {}
    derivative {}
    @go marshal
}

Calculation struct {
    key        Key = create                { @key }
    output     channel.Key                 { @ref direction write  @ref kind place
                                             @ref on_delete cascade  @ref unique }
    expression string                      { @patch  @validate min_length 1 }
    operations Operation[] = []            { @patch }
    primary    channel.Key?                { @patch  @ref direction read
                                             @ref kind use  @ref on_delete weak }
    reads      channel.Key[] = []          { @ref direction read  @ref kind use
                                             @ref on_delete weak }
    status     status.Status<nil>?         { @go marshal omit  @include }
    action Create { calculation Calculation }
    // Also the four patch actions, and @create, @go imex, @go marshal, @go migrate,
    // @resource type "calculation", @retrieve.
}
```

| Field                | Bytes                | Example                                |
| -------------------- | -------------------- | -------------------------------------- |
| magic                | 3                    | `4F 52 43`                             |
| `key`                | 16                   | `6F1E2D3C 4B5A 4978 8695 A4B3C2D1E0F0` |
| `output`             | 4                    | `FF F0 00 07`                          |
| `expression`         | 4 + e                | `00 00 00 14`, `return pt_01 - pt_02`  |
| `operations`         | 1, or 5 + entries    | `01 00 00 00 01`                       |
| operation tag        | 4 + 3, or 4 + 10     | `00 00 00 03 6D 61 78` (`max`)         |
| operation `reset`    | 1 or 5 (window only) | `00`                                   |
| operation `duration` | 8 (window only)      | `00 00 00 02 54 0B E4 00` (10 s)       |
| `primary`            | 1 or 5               | `01 00 10 00 05`                       |
| `reads`              | 1, or 5 + 4 per key  | `01 00 00 00 02`                       |
| read key             | 4                    | `00 10 00 05`                          |
| read key             | 4                    | `00 10 00 06`                          |

The example value is 86 B. The Pebble key is `gorp.Calculation` and the 16 key bytes.

- **`output`**: At most one calculation per channel. A delete of the channel deletes the
  calculation, then its status. Code finds a calculation with one probe of the `output`
  reverse index, never with key bits. The channel `calculated` line reads the keys of
  that index through a source that the channel service takes at the wiring site, so
  `MatchCalculated` is a filter of the service.
- **Output life**: A create makes a channel with `virtual` true, or takes a virtual
  channel that holds no calculation. It fails when another holder links that channel
  with direction `write`, and the framer refuses an outside writer on an output. A
  delete of the calculation leaves the channel as a live-only channel: plots and
  programs on it outlive a change of producer. The output alone stores `data_type`,
  written through `ChangeDataType` (`writer.go:226-247`). A built-in channel or an index
  is never an output.
- **`operations`**: `none` goes: an empty list means no operation. A `derivative` has no
  window. `reset` and `primary` are keys, because a picker sets them (principle 3). A
  plan that retargets `reset` or `primary` compiles the calculation in the same action,
  so `reads` changes with them; if that compile fails, the calculation stays as it was
  and the plan notes it. `primary` is one of the channels in `reads`, read by RFC 0120
  §4.7. A save whose text stops reading that channel picks a primary again by the rule
  of RFC 0120 §4.7 and announces it with a computed `Set`.
- **Status**: `calculation` joins the owner types
  (`schemas/synnax/status.oracle:98-106`). `channel` stays, since a stored status can
  name any channel. The calculation graph stays the one writer. A rename of the output
  renames the status (`core/pkg/service/status/writer.go:90`).
- **Edits and access**: An edit applies to all time, and the record holds no history. A
  retrieve needs retrieve on the output and on each read, reset, and primary key. A
  cycle through outputs fails the save and names the path.
- **Clients**: Phase 3 moves every client in this repo to the calculation API and drops
  `expression`, `operations`, and `status` from `APIChannel`. No client of
  `core/v0.62.0` is owed (§4.9). Phase 3 also drops the `calculations` field of an Arc
  (`schemas/synnax/arc.oracle`), which no code in this repo reads.

### 4.5 Arc and calculation text

- **Quoting** (the quotes group, §5): One single-quoted token holds a whole path:
  `'stand_a.Stand A.pt-01'`. Inside it, `\'` is a quote and `\\` is a backslash. `'` is
  free today (`arc/go/parser/ArcLexer.g4:135-143`). A quoted token always means a
  channel, and every site that names a channel takes one: a flow node, an expression, an
  assignment target, and an authority entry. The parser puts channel tokens in NFC, and
  the text pass matches tokens after NFC.
- **Bare paths**: `qualifiedIdentifier` takes any number of identifier segments (today
  two, `arc/go/parser/ArcParser.g4:220-224`). A bare dotted name that matches a module
  member and a channel path fails compile and names both. The fixes: an `as` alias or a
  rename, and the quoted form once the quotes land.
- **Keys**: The symbol resolver gains a lookup by key (NEW) for graph mode, and
  `Resolve` stops reading digits as a key (`arc/go/symbol/symbol.go:745`).
- **Key lists**: A calculation stores `reads`, and an Arc stores `reads` and `writes`,
  as `channel.Key[]`: the keys of the paths in its text, the function bodies of a graph
  included (`arc/go/graph/analyze.go:103-124`). The lists join Arc v5, which Phase 26
  mints (§4.9); each adds 1 byte, or 5 bytes and 4 per key. Graph nodes hold keys and
  get no entries: the targets of the two references are the entry keys plus the keys
  from a walk of the node configs, which reads the param types of `graph.functions` too
  (precedent: `core/pkg/service/lineplot/reference.go:26-57`).
- **Lookup**: Each compile, at a save, a deploy, an import, or a Core start, looks each
  path up in the channel table at that moment, through
  `core/pkg/service/channel/resolver` (NEW). A path that matches nothing fails compile
  with the error of §4.2: "pt_01 does not exist", and the visible paths that end in that
  name. A channel deleted and made again under the same path binds at the next compile,
  as an import into another Core does. A running program changes only at its next
  deploy. A calculation that waits on a path that matches nothing resolves again when a
  channel changes, and when a folder of scope `channel` is renamed, moved, deleted, or
  ungrouped. The calculation graph observes the group table for that, since every folder
  change passes through it. This lands with the later of Phases 10 and 25.
- **The record of a compile**: Each compile that succeeds writes the lists in full: the
  key that each path in the text found. No compile reads them, and they feed `uses`. A
  plan finds text holders by lexing, not from the lists (§4.11). The Arc task stores
  `reads` and `writes` of its deployed compile, so a plan finds the running programs. A
  running task with no deployed keys, from before the upgrade, shows as a note. The Core
  announces a list with a computed `Set`, as for `data_type` (`writer.go:172-175`).
- **Saves**: A calculation save whose compile fails, fails, as today
  (`core/pkg/service/channel/calculation_analyzer.go:137-141`). An Arc saves on each
  keystroke and never fails on its compile; its lists wait for the next compile that
  succeeds. Arc text is a replicated log of edits
  (`core/pkg/service/arc/actions.go:103-113`), so a rename edits it through that log,
  and an open editor merges the edit as it merges another editor's keystrokes. A
  calculation's text is one string, so its save carries the hash of the stored text that
  it edits, and the Core refuses a save on a stale hash: a calculation editor opened
  before a rename never writes the old path back. The save response carries the new
  hash, and the editor shows the stored text after a refusal. Phase 29 ships both, since
  its text edits bring the hazard.
- **Start order**: Migrations, `Declare`, the text passes of its renames from their
  stored paths, the heals of what `Declare` changed, the first compiles, then the API.
- **The flip**: Phase 31 ships one migration step with a durable done marker. Before the
  Core-wide index goes, it rewrites bare names to paths by the Core-wide rule, and sets
  the marker after the last record. A bare name whose channel's path holds a segment
  that Arc cannot read bare stays as it is (§4.2). For each such token, the step writes
  the key that `core/v0.62.0` bound into the Arc's lists or the calculation's `reads`,
  so the guard of §4.2 holds from the first start. A bare name that matches channels in
  several folders takes the path of the channel that `core/v0.62.0` resolved, the last
  match in Gorp's key order, and a warning status names the others, so a stored program
  keeps its channel. The same PR makes a bare name the root channel and rewrites to
  paths the text that the Core itself writes, such as its metrics
  (`core/pkg/service/metrics/metrics.go:80-93`).
- **Text pass**: A plan that changes a path (§4.11) lexes the text of every text-mode
  Arc and calculation outside the write lock, so a holder whose last compile failed is
  still found. The function bodies of a graph keep their paths, since no action edits
  them, and fail at the next compile. A token whose path the action gives to another
  channel keeps it: it follows the measurement and binds the new holder at the next
  compile. A token whose path no channel holds after the action gets an edit. A holder
  with an edit gets `update_text`, and a holder with only notes, such as an edit that
  waits for the quotes or text that does not parse, gets `keep` with its notes. Neither
  offers a choice. A tombstone's path counts as held: a token that names it follows the
  tombstone when the action changes that path, so the text binds at the heal. In a swap,
  this rule decides each token. All edits of one holder come from one lex. The helper is
  a pure function in `arc/go` (precedent: `arc/go/lsp/rename.go:114`). The Arc service
  writes text actions, as the Core already does (`core/pkg/service/arc/actions.go:106`).
- **Form**: An edit writes the bare form only when every segment is an identifier and
  none is an Arc keyword, literal, or type name, and the name does not clash with a
  variable or a module member. Until the quotes land, an edit of any other path is not
  made, and the plan notes `unreadable_path` on the holder. With the quotes, it writes
  the quoted form, with `\` and `'` escaped. A quoted token stays quoted. Two entries of
  one key merge into one.
- **Text that does not parse**: An edit rewrites its lexer tokens, and the plan notes
  it. The LSP rename plans through `channel/tree` (§4.11).

### 4.6 Files

Export and import pass one JSON codec for `channel.Key` (NEW), so each channel key of an
exported type follows the rule below, with or without a reference. The Arc service
remaps the channel inputs of graph nodes itself. Export writes each channel link as its
exact path, a JSON string, and a dead link as no channel. Import reads a link value by
its JSON type, as every lookup does (§4.2): a number is a raw key, which every file of
`core/v0.62.0` and older holds, and a string is a path. A JSON object key that the
schema types as a channel key is a key. A file's shape does not change, so no exported
type mints a version for the switch (`core/pkg/service/imex/imex.go:39-42`). Import
resolves each path once and fails, with every path that matches nothing, unless the file
makes that channel. Arc and calculation text looks its paths up on the new Core at each
compile, as on any Core. An import is an action with a plan, which names the path of
each raw key. History and tombstones never leave the Core; a telemetry export (CSV,
TDMS) reads measured.

### 4.7 Package boundaries

| Package                                                 | Owns                                                                                                                                         | May import                                                                                                                | Must not import                                                               |
| ------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| `gorp`                                                  | Unique index and spaces, weak policy, dependents with their reference, `Derive` for writes that another change causes                        | `x`                                                                                                                       | Any Core package; the meaning of a tag                                        |
| `core/pkg/service/imex/session`                         | Import and export sessions: the link reads and writes of one file                                                                            | `imex`, `service/channel`                                                                                                 | -                                                                             |
| `core/pkg/service/group`                                | Folders, the generated sibling index, the folder name check and the delete hook per scope that `layer.go` injects                            | `service/resource`, `service/actions`                                                                                     | `service/channel`, `service/arc`                                              |
| `core/pkg/service/channel`                              | The record, the name rule of channels and channel folders, paths, the built-in set, tombstones, `rewires`, the meaning of the tag            | `service/group`, `service/status`, `distribution/channel`                                                                 | `service/arc`, `service/calculation`, and `arc`, except through `versions/v1` |
| `core/pkg/service/channel/resolver` (NEW)               | Channels as Arc symbols, consistent lookups for one compile                                                                                  | `service/channel`, `arc`                                                                                                  | `service/arc`, `service/calculation`                                          |
| `core/pkg/service/calculation`                          | The record, analyzer, compiler, graph, status, `reads`, its text holder                                                                      | `service/channel`, `service/channel/resolver`, `service/group`, `service/status`, `arc`, `service/arc/runtime`            | `service/arc`                                                                 |
| `core/pkg/service/arc`                                  | Arc records, `reads` and `writes`, the deployed keys, its text holder, the remap of graph inputs                                             | `service/channel`, `service/channel/resolver`, `service/group`, `arc`                                                     | `service/calculation`                                                         |
| `arc/go`                                                | Grammar, quoted paths, the text edit helper                                                                                                  | `x`                                                                                                                       | Any Core package                                                              |
| `core/pkg/service/framer`                               | Finds a calculation by its output key; stitches measured reads; maps piece changes to holders                                                | `service/calculation`                                                                                                     | Key bits                                                                      |
| `core/pkg/service/impact` (NEW)                         | The one plan format for every change, the closed effect list, record delete plans, apply, the `Deleters` map                                 | `gorp`, `service/resource`, `x`                                                                                           | Any channel, group, or task package                                           |
| `core/pkg/service/channel/tree` (NEW)                   | Channel renames and moves, channel folder renames, moves, deletes, and ungroups, tombstone entries, the policy map, rewires, the text passes | `service/channel`, `service/group`, `service/resource`, `gorp`, `impact`, `arc/go/text`, `arc/go/parser`, `arc/go/symbol` | `service/arc`, `service/calculation`, `api`                                   |
| `core/pkg/api/channel`, `api/calculation`, `api/impact` | `path`, `uses`, and the plan and apply routes                                                                                                | Services                                                                                                                  | -                                                                             |

The table is the state after Phase 3. A row covers its package and the packages that it
imports. A subpackage with its own row, such as `channel/resolver`, follows that row.
RFC 0120 Phase 1 moves `channel/calculation`, its `compiler`, and its `graph` to
`core/pkg/service/calculation` as a pure move. The analyzer and `CalculationInputs` stay
in `service/channel`, which imports `arc`, until Phase 3 moves them, and `resolver.go`
and `lookups.go` go to `channel/resolver`. After that, `service/channel` reaches `arc`
only through `channelv1.Rewriter`, the upgrade text pass of Phase 7 in `versions/v1`:
channel's chain runs it before the calculation graph compiles, and a home in
`service/arc` forms an import cycle.

### 4.8 Performance targets

No path here runs per sample or per frame. A target is a ratio to a Gorp benchmark from
the same gate run: F_keys is `BenchmarkRetrieveByKeys`, F_create is `BenchmarkCreate`,
F_tx is `BenchmarkWithTx` (`gorp/gorp_bench_test.go:235`, `:152`, `:438`), and F_name is
`BenchmarkComposeAndIndexed` (`gorp/index_bench_test.go:388`). Sketches assume a 0.1 µs
map probe and a 1 to 2 µs keyed read. The sibling index costs about 175 B per channel
(175 MB at 1,000,000), and the Core-wide index 125 B until Phase 31.

| Path                             | Target                                                                                                                                                                | Sketch                                                                                                                                                                    |
| -------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Retrieve by key; by name         | Within 5% of base's time on the same API benchmark, no more allocations. On the bench host: a page of 100 at most 1.34 x F_keys(100), one key at most 6.0 x F_keys(1) | Same paths; the v3 value is 16 B smaller. Base: a page is 1.27 x F_keys(100) and one key 5.7 x F_keys(1), since the API call adds access and translation to the Gorp read |
| Retrieve by path, depth d        | <= (d + 1) x F_name, no scan                                                                                                                                          | d + 1 probes, 1 read: 1.5 µs at depth 3                                                                                                                                   |
| Path fill, page of 100           | <= 1.5 x the page; 0 when not asked                                                                                                                                   | 10 folders per level: 30 reads against 100                                                                                                                                |
| Create, rename, move             | <= 1.10 x F_create per entry that adds no link                                                                                                                        | 3 probes with the tombstone index, 1 staged entry: 0.5 µs; a create keeps one name query per batch                                                                        |
| A write that adds n weak links   | <= 1.00 x the same write with n restrict links                                                                                                                        | A weak link skips the existence check of a restrict link: 6.4 µs against 9.5 µs for one link on the bench host                                                            |
| `include_uses`, page of 100      | <= 2 x the page; 0 when not asked                                                                                                                                     | 30 references x 0.1 µs per channel, one access check per holder                                                                                                           |
| "Used by nothing" at 100,000     | <= 50 ms, no Pebble read                                                                                                                                              | 300,000 links x 0.1 µs = 30 ms                                                                                                                                            |
| Rename plan and apply            | No text holder: <= 1.05 x today. The write lock is held <= 10 ms at 1,000 channels and 500 Arcs                                                                       | 500 Arcs x 1 ms lexed outside the lock: 0.5 s. Under it, the plan again and the writes: about 10 ms                                                                       |
| Delete plan                      | <= 1.10 x today's delete                                                                                                                                              | The `Dependents` walk of today's restrict check, and one tombstone write                                                                                                  |
| Measured read                    | No rewire in range: within 5% of a raw read. <= 20 µs per rewire in range                                                                                             | 1 compare per key; each rewire opens one sub-read                                                                                                                         |
| "Is key K an output?"            | 1 probe; open <= 1.00 x today                                                                                                                                         | Replaces a record decode per candidate                                                                                                                                    |
| Channel table open               | <= 1.10 x today                                                                                                                                                       | The index fills in the scan that fills the others                                                                                                                         |
| Start pass at 5,000 calculations | <= 1.10 x today's graph start                                                                                                                                         | One analysis each, as today, and one write per new list                                                                                                                   |
| Migration at 100,000             | <= 5 s, one transaction per chain                                                                                                                                     | 100,000 x 3 µs = 0.3 s; a 10 MB batch                                                                                                                                     |

Every other path holds the gate: at most 5% more time than base and no more allocations.
New work that base never did holds a bound instead, which the bench host checks on every
change:

- Weak links: the weak link row above; a create with no link stays at base.
- The reference change signal: at most 2 more allocations per commit that changes a
  link, only while a stream watches.
- A tombstone: at most 4 allocations and 0.32 µs per held delete, plus 20 allocations
  and 1.78 µs per tombstone.
- A heal: at most 15.2 µs and 70 allocations, plus 5.74 µs and 36 allocations per link
  moved, only on a write that takes a tombstone's path.
- An edit of a calculated channel through the old channel API, until Phase 3's last
  piece removes it: at most 1,250 more allocations and 241 µs more.

### 4.9 Migrations and compatibility

- **Phase 1: Channel v2.** It drops `internal` and logs each record that held it. First
  it stages the key of each record that holds `internal` and the name of a channel this
  Core retired (`sy_range_alias_set`, `sy_calculation_status`, and the rest), and one
  step deletes those keys with their data; no start deletes a channel by name. A
  one-shot step, `v63_clear_unissued_channel_links`, runs once the channel service and
  its counter are open and before the API serves: it clears every stored schematic and
  table link, and each channel input of an Arc graph node, whose key this Core never
  issued, as `core/v0.62.0` import kept raw keys and those fields had no reference.
- **Phase 7: Names.** The pass writes every stored name in NFC, the stored form (§4.1),
  and renames a name only for what paths and uniqueness need: each `.` becomes `_`,
  invalid bytes go, and an empty name becomes `channel_<key>`; a name of spaces only
  stays as stored. Among holders of one name in one folder, the channel that
  `core/v0.62.0` resolved, the last in Gorp's key order, keeps it, so stored text keeps
  its channel, and each other takes the first free suffix (`_2`, `_3`). A renamed name
  that is taken takes the first free suffix too; until Phase 31, "taken" means anywhere
  in the Core. Every other stored name stays as stored, and the skip rule keeps it
  writable (§4.1). A built-in is never renamed. The same pass runs on channel folders in
  the channel chain, with a frozen copy of the rule, in key order, and other folders
  keep their names, as on `main`; after both tables open, in a clash of a folder and a
  sibling channel, the name that a pass rewrote takes a suffix, and the folder does when
  both or neither were rewritten. A folder that the Core makes by name (`Metrics`) never
  takes the suffix; the clashing item does. Duplicates in different folders stay. Each
  rename writes a warning status (`core/pkg/service/migrate.go:62`).
- **Phase 7: Text.** The name pass writes each change under a staging prefix in its own
  transaction. One text pass, `channelv1.Rewriter` in
  `core/pkg/service/channel/versions/v1`, rewrites Arc text and the expressions of
  calculated channels, the expressions in the channel chain before Phase 3 copies them.
  It runs the live lexer and analyzer with the parser config of `core/v0.62.0`, takes
  only bare identifiers, and rewrites a token only where `core/v0.62.0` bound it to the
  renamed channel. It writes each changed name in the bare form. A golden corpus spec
  pins its answers, and no frozen parser is kept until a grammar change breaks one. The
  quoting of dashed tokens comes with the quotes (§5), in the same pass. The last pass
  deletes the list in its transaction. An import of an Arc file from `core/v0.62.0` (Arc
  version 4) runs the same pass and no other, with the names of the importing Core and
  of the channels the import makes, and from Phase 31 the rewrite of §4.5 with the same
  pick and the same exception. Before that rewrite writes paths, the import binds each
  bare token once, over live channels and the retired index entries of RFC 0120 §4.10,
  with the pick of `core/v0.62.0`, the highest key. A live pick takes its path.
- **Phase 3: Calculations.** The channel chain copies each v1 record that holds an
  expression under a staging prefix, then writes v2. The calculation chain builds one
  record per copy, with a UUIDv5 of the channel key, empty `reads`, and each
  `reset_channel` copied (0, or a key that this Core never issued, becomes absent). It
  deletes the statuses that calculation outputs own and each copy, and parses no Arc. A
  crash between the chains leaves the copies for the next start (precedent:
  `core/pkg/service/panel/versions/v0/composition.go:137`).
- **Phases 26 and 31: Key lists and the flip.** Phase 26 mints Arc v5: v4's shape with
  empty `reads` and `writes`, so an import tells a `core/v0.62.0` file from a new one
  before the flip. Each compile from Phase 26 fills them. Phase 31 runs the step of §4.5
  once.
- **Tombstones and rewires**: The tombstone table is new and needs no migration.
  `rewires` joins channel v2 in place while no stable release holds v2, or mints the
  next version. The Arc task's drift record (`drift.oracle`, v1) gains the deployed
  `reads` and `writes`, every channel of the program, written by the compile that hands
  a Driver its program. They start empty and fill at the next deploy.

Only the stored data of `core/v0.62.0` is owed: every stored channel, folder, Arc text,
and calculation migrates forward. No client, Driver, or script of `core/v0.62.0` or
older works with this Core, and none is owed (founder, 2026-11-21): `APIChannel` keeps
no old field, and its `virtual` filter means the stored field from Phase 3. Five breaks
go in the release notes, and the first, second, and last come with the quotes (§5). A
start with the old flag fails. A digit-only string no longer means a key, except that a
frame record still reads an all-digit key as a key unless the writer holds a channel by
that name. A string with no `.` names only the root channel of that name, where `main`
matched the name in any folder. A Core with name validation off refuses a `.` and
invalid UTF-8 in a new channel name. On a Core that ran with the old flag, an Arc
program or calculation that gives a dashed name to a variable, function, parameter, or
stage fails its compile, and the error names the place: the one exception to the rule
that stored data migrates (founder, 2026-11-22). The release notes also say that every
client and Driver upgrades with the Core. A release that holds Phase 4 and not Phase 31
also notes that it refuses a second channel with a taken name anywhere in the Core, with
or without the flag.

### 4.10 Amendments to prior RFCs

- **RFC 0082 §3.1, §5.6, §6**: Directory and module names stay Arc identifiers. Arcs
  follow channel and folder renames through the plan of each rename (§4.11). Module
  renames still break importers.
- **RFC 0039 §6.3, RFC 0052 §6.4 and §7**: Files name channels by path (§4.6). History
  and tombstones never leave the Core.
- **RFC 0100 §4.0, §4.1, §8**: `weak` and `direction` join the declaration. Schematic
  symbols, table cells, Arc programs, and calculations leave the unchecked list.
  `Retarget` is generated beside `Detach`, and a delete plan replaces the bare restrict
  refusal.
- **RFC 0092 §3.6, decision 10**: The calculation owns its status and has moved.
- **RFC 0099 decision 2**: The channel API gains a path option, `include_path`.
- **RFC 0085 §2.0**: A typed line whose type is a filter operator type generates like a
  bare line in every client; only its Go matcher is written by hand.
- **RFC 0088**: Not on `main`. When it lands, its Arc text inputs follow §4.5.

### 4.11 Impact plans

- **Two services**: `core/pkg/service/impact` (NEW) holds the one plan format for every
  change, and plans and applies the delete of any record type. It imports only Gorp,
  `service/resource`, and `x`. Each record type plugs in at `core/pkg/service/layer.go`
  as one `impact.Deleter`, a plan and a delete function, in a `Deleters` map, so a range
  or a new task kind adds one entry and no import. `core/pkg/service/channel/tree` (NEW)
  makes the channel tree edits: a channel rename or move, and a channel folder rename,
  move, delete, or ungroup, with their tombstones, heal policies, rewires, and text
  passes. It returns `impact.Plan` and `impact.PlanChangedError`, and reaches channels
  and folders through their public services. The tombstone table and the heal at each
  create stay in `channel`, as its own records and writes. A plan lists every record
  that an action touches (a rename, move, or delete of a channel or a folder, a delete
  of data by path or by a key whose range another channel's history uses, or an import),
  the choices for each, and the default. Key holders that need no change and offer no
  choice are one `kept` count, not entries.
- **Effects**: One closed list holds every effect and every choice, in words that fit
  any record. `restrict`, `cascade`, `detach`, and `update_text` are effects only.
  `cancel`, which cancels the whole action, is a choice only. `rename`, `delete`,
  `drop`, `retarget`, and `keep` are both. A plan checks the words that each kind of
  entry allows. A restrict holder offers `cancel` (default) or `delete`, and `delete`
  only when its type has a `Deleter`. So a device holder offers only `cancel`, and a
  delete of a channel that a device binds is refused, as on `main`. A `delete` pick on a
  record with no entry that offers it fails as an invalid choice (Routes, below). A heal
  link offers `retarget` (default) or `keep`, an arriving channel's list that holds a
  past holder `cancel` (default) or `drop` (§4.12), and the displaced channel of a
  rewire `cancel` (default), `rename`, or `delete` (§4.13). A text holder gets
  `update_text`, or `keep` when it has only notes, with no choice (§4.5). Each entry
  names its record by resource ID. A tombstone entry uses the dead channel's ID and
  carries its path. Hidden entries are one count per effect. An entry's `notes` are a
  closed list of what the plan saw in a text holder: `unreadable_path` (an edit that the
  Form refuses), `unparsed`, `bare_rebind` (a bare name whose channel's path Arc cannot
  read bare), and `format_split`, which waits for the quotes. A note never sets the
  effect, a holder with notes and no edit keeps its text with no choice, a hidden entry
  counts by its effect alone, and the token holds the notes. Clients show each note in
  words.
- **Policies**: Each pair of a Gorp table and a reference with a channel link maps to
  exactly one policy: `retarget`, `keep`, or a text holder. The wiring site gives
  `channel/tree` the map and injects the two text holders, Arc and calculation. The
  channel config takes `Retargets`, which the wiring site fills from the same map, so
  the heal at each create keeps what a plan keeps. Every table that `config.TaskOf`
  names (`core/pkg/service/task/config/config.go:319`) and the channel references of
  every typed device (`ni_device`, `opcua_server`, and any that `main` adds) map to
  `keep`, so a heal never rewrites a hardware binding. After the last table opens,
  construction fails on an unmapped pair. `channel/tree` imports only `service/channel`,
  `service/group`, `service/resource`, `gorp`, `impact`, and Arc's `text`, `parser`, and
  `symbol`, which import no Core package.
- **Writers**: How every write applies its effects, and any gate that sends each path
  write through a plan, belong to the link framework of SY-6990. That framework later
  replaces the link mechanism of this RFC and migrates the link data that a stable
  release stored: tombstones, rewires, the Arc lists, and the deployed keys. Until then
  the API routes and the LSP rename plan through `impact` and `channel/tree`, and every
  other caller keeps the plain writers, as on `main`. Until Phase 30, the channel
  dispatch route heals with the defaults and edits no text, since the LSP rename that
  calls it returns its own edits to the editor. The group dispatch route edits text, as
  the LSP never renames a folder. Creates stay on the plain writers: a create changes no
  path that stored text names, text that names its path binds at its next compile
  (§4.5), and the channel writer heals at every create (§4.12). Migrations keep their
  own writers. Today's rename, delete, and folder routes call apply with no picks. That
  runs the action with the defaults and returns no entries; a plan is made only when
  picks come. The group delete route stays `main`'s one `Delete`: the group writer runs
  each scope's delete hook in its transaction first, and `channel/tree`'s hook for scope
  `channel` deletes the folder's tombstones (Folders, below), so every caller passes the
  group guard. Phase 17 builds the hook with the tombstones, in a new `channel/tree`
  that holds only it until Phase 40 moves the folder edits there. Until then an ungroup
  is the client's moves and one folder delete, so the hook deletes the folder's
  tombstones, as a folder delete does. The channel delete route looks up its keys and
  paths and deletes in one transaction: one apply over its keys, then one over the keys
  of its paths, in `main`'s order, so no request changes `main`'s answer. `Declare`,
  inside `channel`, creates the built-ins that a service makes at open, such as the task
  command channel or a signals channel. It runs before the text holders open, so it
  reports the channels that it creates and renames; before the API serves,
  `channel/tree` applies their heals and text passes with the defaults. A migration that
  moves a channel onto a tombstone's path runs the same heal. No migration of this RFC
  meets one, since `core/v0.62.0` holds no tombstones. `Declare` renames a user channel
  and creates the built-in as two actions, the rename first, so text that names the user
  channel follows it. Before any compile and before the API serves, the rename's text
  pass runs from the stored old path, with `update_text` for each of its tokens whatever
  holds the path by then, and deletes the stored path. A crash before the pass runs it
  at the next start. Every first free suffix in this RFC (`Declare`, the Phase 7
  migration, a displaced channel) skips tombstone paths.
- **Access**: The plan and apply routes refuse a request that names a record the caller
  cannot retrieve, before any plan, so an apply never acts on effects that the caller
  could not see. The refusal names the key that the caller sent. An entry for any other
  record that the caller cannot retrieve is a count for its effect, with no name or
  text. A tombstone entry shows its path only when the caller can retrieve each folder
  on it and the dead channel's ID. Applying an entry needs update access on its record,
  or delete access for a delete. An entry that the caller may not apply fails the apply
  with an access error, which names the record only when the caller can retrieve it. A
  cascade or detach of the action's own write still names a hidden record, as on `main`,
  until a fix of `main` changes that answer. One pick covers all hidden entries that
  restrict the change. A delete of data by path needs delete access on each piece.
- **Running tasks**: A delete stops each running task that it removes before its record
  goes, as `/task/delete` does. The task's `impact.Deleter` holds an optional stop hook.
  The apply route's prepare phase finds the tasks to stop, checks delete access on each,
  and stops them outside any transaction. A stop error deletes nothing. A plan that
  changes between the stop and the apply fails with `impact.PlanChangedError`, and the
  stopped tasks stay stopped, as on `main` when the delete of `/task/delete` fails.
- **Folders**: Only channel folders go through `channel/tree`. Other folders ungroup as
  on `main`, so `layer.go` holds no move table. A folder delete deletes the folder's
  tombstones first, and lists each with the effect `delete`, so the group guard sees
  only live members (`core/pkg/service/group/service.go:397-423`). The tombstone's group
  link stays `restrict`, so Gorp never cascades it. An ungroup (`ungroup_groups`) moves
  each folder's live members and tombstones to its parent and deletes the folder, in one
  action. A tombstone that lands on a taken path drops, and the plan lists it as
  dropped. A live member that lands on a tombstone's path heals with the defaults, as a
  create does (§4.12). If its list holds a past holder, the default `cancel` fails the
  ungroup; a move of that channel with the pick `drop` comes first. A folder delete or
  ungroup takes no picks: its entries offer none, and the API refuses one that holds a
  pick or a hidden pick.
- **Routes**: `/impact/plan` and `/impact/apply` take one change union, with a record
  arm that `impact` serves and the channel tree arms that `channel/tree` serves. The
  response holds an `impact.Plan`, keyed like the change. The change union and the route
  types live in their own schema, `schemas/synnax/impact_api.oracle`, which imports
  `impact`, `channel`, and `group`. `impact.oracle` keeps the plan, its entries, the
  hidden counts, and the effect list, and imports only `resource`. A plan carries a
  token, an 8 B xxHash-64 over length-prefixed fields: the change, each visible entry,
  and the hidden count for each effect. It holds no hidden data. A pick names a record
  and covers each entry of that record that offers the pick. An entry that offers no
  choice, such as a text edit, applies whatever the picks, so a `keep` on an Arc keeps
  its heal links and still edits its text. A pick that no entry of its record offers
  fails as an invalid choice. A tombstone entry carries its `path`, with segments joined
  by `.`. The Console shows one dialog for every plan; the clients, imports, and Git
  apply pass picks.
- **Check at apply**: Parses and lexing run outside the write lock. Under it, the Core
  plans the Gorp entries again and compares each text holder's hash; a holder that
  changed reruns its edit once, inline, with no retry loop. It also lexes each text
  holder written since the plan's lex, and one that gains an entry changes the plan. A
  changed plan fails with `impact.PlanChangedError`, which carries the new plan. One
  action commits in one transaction.
- **Defaults**: A delete: a task holder `cancel`s (default) or is deleted too, a
  schematic symbol or table cell keeps the dead key and shows "deleted channel", and a
  line plot or log keeps it too from Phase 33 (it detaches before). A rename or a move:
  the text pass (§4.5). A create, rename, or move onto a tombstone's path: the heal
  (§4.12). A rename onto a taken path plans a rewire whose default is `cancel` (§4.13).
  A delete of data: an entry that warns for each holder whose history uses the range; a
  delete with no picks applies it, which deletes the key's own data.

### 4.12 Tombstones and heals

```
Tombstone struct {
    key     Key            { @key }
    name    Name
    group   group.Key?     { @ref kind place  @ref on_delete restrict }
    rewires Rewire[]?
    @go marshal
}
```

- **Write**: The delete of a channel writes a tombstone in its transaction when a weak
  link other than a `rewires` entry holds the key, or when the channel holds `rewires`.
  The tombstone takes the channel's list and adds a gap entry, `{0, delete time}`: the
  deleted channel's data is gone, so its span holds nothing of its own. Gap entries next
  to each other merge into one, so a script that makes a channel again on each run does
  not grow the list. A rewire's `delete` of the displaced channel writes no tombstone,
  since the renamed channel takes its path in the same action.
- **One per path**: A unique index on (folder, name) in its own space, so a tombstone
  never blocks a create. A folder delete removes its tombstones first, and an ungroup
  moves them (§4.11). A rename or move outside `channel/tree` heals nothing, so it can
  put a live channel on a tombstone's path. Until Phase 41 that is a Core writer that
  renames or moves a channel itself, such as a metrics rename. That tombstone waits,
  since a heal needs a free path. So a rewire onto that path leaves it waiting under the
  new holder. If the live channel's delete writes a tombstone (Write), the new one
  replaces the waiting one, and from Phase 40 the plan lists the old one with the effect
  `delete`, with the other tombstone entries. Phase 17 replaces it with no entry. The
  old list's entries go ahead of the new one, oldest first, while their `at` is before
  the new list's first `at`. The rest drop. A dropped entry with a past holder (`from`
  not 0) is history that the path loses. Past holders exist only from Phase 36's
  rewires, so before then only gap entries drop. The old tombstone's display links keep
  the dead key, as on `main`. A delete that writes no tombstone leaves the waiting one,
  and a create can then heal it.
- **Heal**: A rename or move through a plan route onto a free path that a tombstone
  holds plans a heal. A rename or move through `/channel/dispatch`, a create, and an
  ungroup heal with the defaults, with no picks. Each link that holds the dead key gets
  `retarget` (default) or `keep`; the list moves to the new channel. The tombstone then
  goes, whatever the picks, so a path holds at most one. A `rewires` link is never a
  heal target. From Phase 18 every channel create heals a tombstone at its path with the
  defaults, whatever its caller, such as a task save or `Declare`, so no create shares a
  path with a tombstone. A rename or move outside `channel/tree` can (One per path). A
  schematic's command fields keep the dead key in every heal, with or without a dialog,
  and the symbol shows "deleted channel" until a person picks a channel; in a dialog the
  schematic's entry moves only its display fields, and a schematic whose only link is a
  command field counts as kept. Text holders need no entry: the path binds at the next
  compile. A graph-mode Arc that holds the dead key in a read input is a key holder and
  gets an entry, which moves its read inputs and `reads`. Its write inputs keep the dead
  key in every heal, as command fields do, so no heal sends Arc output to a channel that
  no person picked, and an Arc whose only link is a write input counts as kept. A write
  input is the input of any param that can write: a write param, or one with no
  direction or both. A key that a write input holds keeps in the read inputs too. An
  Arc's `reads` and `writes` only cache the channels that its text or the functions of
  its graph name at each compile, so both lists follow the path. A list of gap entries
  only covers no time, so in every heal it drops with no choice. An arriving channel's
  list that holds a past holder (`from` not 0) gets an entry: `cancel` (default) or
  `drop` (that history of the path it leaves goes, and the past holders keep their
  data), so the result writes one list. So a heal with no picks fails on such a list, by
  every route (a rename or move with no picks, an ungroup), as a rewire with no picks
  does (§4.13). The error names the channel only to a caller who can retrieve it, and
  else gives a hidden count (§4.11). A create holds no list, and `Declare`'s suffix
  skips tombstone paths, so neither meets one. `uses` leaves out tombstone holders,
  which have no resource type. A script that makes channels again on each run heals
  every display on each run, and a remake for another purpose heals by default too; only
  the dialog shows it.

### 4.13 Rewires and measured reads

- **List**: `rewires` on the channel that holds the path, oldest first. Entry i says
  that `from` held the path until `at`, after the `at` of entry i - 1. The span of a
  past holder reads its data, empty once it is deleted, and hides the holder's own data
  there, which measured something else. A gap entry (`from` 0) covers no time: in its
  span the holder's own data reads, so a remake that writes old times, or a channel
  moved onto a tombstone's path, keeps its past. `at` rises strictly and is never after
  the write time. It is the Core clock at apply unless the caller passes one, so samples
  inside a clock skew land on the wrong side. A rewire whose `at` does not rise fails
  and names the last `at`. A gap entry takes the later of the delete time and the last
  `at` plus 1 ns, since it only marks.
- **Rewire**: A rename onto a taken path, only with picks. The displaced channel's entry
  is `cancel` (default), `rename` (to the name a device integration proposes, or the
  first free `<name>_<n>`; a proposed name that is a tombstone's path falls back to the
  suffix), or `delete`, which warns that the path loses its data before the move. A
  rename onto a taken path with no picks fails, since a rewire changes what every
  display of the path reads; the Console offers the rewire as its main action. The
  renamed channel takes the displaced channel's list and adds
  `{the displaced channel, at}`, and its own list gets the entry of §4.12. A plain
  rename or move keeps the list: the measurement moves with its channel. Display links
  of the displaced channel `retarget`, and task configs and the channel references of
  typed devices `keep`. Text that names the path keeps it. Text that names the renamed
  channel's old path follows §4.5: it gets `update_text`, with no choice.
- **Order**: An action orders its renames so that names stay unique after each write,
  with a temporary name inside the transaction for a cycle. The check per write stays.
- **Notes**: The plan lists the holders of the renamed channel, whose reads gain the
  path's history, the running Arc tasks that compiled the displaced channel, and the
  subjects that hold control of it. With a past `at`, it also lists the Sift tasks whose
  position passes `at` and the running tasks that read the path after it. After a move
  back, a channel's data from its time at another path reads only raw. None is redone.
- **Deletes**: A delete of a past holder `keep`s the dead entry (default; its span reads
  empty) or `cancel`s. A delete of the current holder leaves a tombstone with the list
  (§4.12). A delete of data by path runs over the same pieces, with delete access on
  each, and a delete by key over a range that another channel's history uses gets an
  entry that warns.
- **Measured reads**: NEW `measured_keys` on iterator and read requests, a subset of the
  requested keys, empty by default. The clients set it when the caller named a path, and
  the Console on every display read; calculation inputs, Sift uploads, and a measured
  export set it too. A read by key stays raw. For each measured key, the service
  iterator walks its pieces in time order and advances one view across them, as one key.
  A piece is a stored channel or a calculation, read by the same paths as a plain read,
  so Cesium does not change (RFC 0121 §4.2). A piece's key can be read raw beside its
  holder in one request. The API finds the pieces of each measured key, checks retrieve
  on each, leaves out a piece that the subject cannot retrieve, and gives the rest to
  the iterator. A point-limited read splits its budget by duration, so a short span
  draws coarser. Streams carry no history: a live stream keeps its key until it opens
  again.
- **Cache**: The history publisher maps a change of a piece's key to each holder whose
  list names it, through the reverse index of `rewires[].from`, and it observes the
  channel commits that move a list. So a rewire, a heal, a backfill, and a data delete
  of a piece each make the TypeScript cache read the holder again.
- **Gate**: Rewires and measured reads land after RFC 0120 Phase 9, which pairs series
  by clock, and RFC 0121 Phase 8, which brings one alignment counter per database. Until
  then a rename onto a taken path fails, as today.
- **Cost**: A measured read with no rewire in range costs one compare per key, and each
  rewire in range opens one sub-read of about 20 µs. A year of daily moves costs about 7
  ms per read and 4.4 kB on the record.

## 5 Implementation phases

Each phase is a piece with its own issue. PRs group the pieces along the plan's PR
lines, about 2,000 hand-written lines each. Phase 13 landed on `main` in #6416
(SY-5020), and Phase 32, which drops the folder naming rules, in #9426 (SY-6393); the
table keeps their numbers, so the numbers of the later phases do not change. Phase 31 is
a small switch, Phase 39 is documentation, Phases 40 and 41 split the impact service,
and Phase 42 brings the number rule to every lookup.

- **Names**: Phase 5 gives Arc the quoted token, and Phase 10 the path filter. Phases 25
  to 30 add bare paths, the two lists, the lookup at each compile, the text pass, the
  key lookup, and files by path. The specs of Phases 11 and 12 pin that a stored config
  that holds a key as a numeric string parses to the key, and Phase 42's specs pin that
  a lookup by a digit-only string resolves as a path.
- **The quotes**: Phase 5, Phase 8, the quoting of dashed text in Phase 7, the quoted
  Form of Phase 29, the free-text rule for channel names (Phase 8), and the number rule
  of §4.2 (Phase 42) land last, as one group after Phase 38. Until then every text pass
  writes the bare form (§4.1, §4.5).
- **The channel tree**: Phase 15 plans the delete of any record type. Phase 40 moves the
  channel folder changes and heal policies to `channel/tree`. Phases 29 and 30 add the
  rename and move plans on it, and Phases 35 and 36 build on it too. Phase 41 routes
  every other path write through `channel/tree`. It waits for SY-6990, the link
  framework, which decides how every write applies its effects (§4.11). Until then other
  callers keep the plain writers, as on `main`.
- **Phase 17: Plain moves.** From Phase 17, a rename or move outside `channel/tree` can
  put a channel on a tombstone's path, where the tombstone waits. When the channel's
  delete replaces it, a past holder can drop (§4.12 One per path).
- **Phase 22: Uses.** The inspector builds on the shared used-by list
  (`console/src/platform/settings/UsedBy.tsx`), which learns to group uses by direction,
  with no copy.
- **Phase 21: A view version.** The `channel` view type mints view v4 from v3, which
  `core/v0.62.0` shipped.
- **Phase 27: Used by nothing.** The explorer's "used by nothing" filter reads Phase
  20's Core filter. It lands with the explorer, after Phase 26 fills the Arc's lists,
  since before that a channel that only an Arc reads looks unused.
- **Outside names**: An output that sends a channel's name, such as the Kafka key mode
  `channel_name`, sends the local name, as today. Sift channels take the local name, and
  a Sift flow takes the name stored in its config (RFC 0120 §5). Status details that
  hold channel keys stay untracked links.
- **Phase 3: The whole calculation shape.** Each compile of a calculation fills its
  `reads` from Phase 3: a save and the graph's start compile, never the migration, which
  parses no Arc. Phase 26 adds the Arc's lists. Nothing reads `primary` until RFC 0120
  Phase 21. The `weak` and `direction` tags on its links are live-only and arrive with
  Phase 1.

Waits that the phase table cannot hold: its depends-on cells name only earlier phases of
this RFC, so a wait on a later phase, on another RFC, or on other work goes here, and
the issues of these phases take their blockers from this table too.

| Phase    | Waits for                                                                                                                                  |
| -------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| 3        | Phase 7, so no Core holds calculation records without its text pass, and RFC 0120 Phase 1, which carries code moves that it needs          |
| 5, 8     | Phase 38, since the quotes land last                                                                                                       |
| 25       | RFC 0120 Phase 1, which carries code moves that it needs                                                                                   |
| 29, 35   | Phase 40, which moves the folder edits to `channel/tree`                                                                                   |
| 34 to 38 | RFC 0120 Phase 9, which pairs series by clock, and RFC 0121 Phase 8, which brings one alignment counter per database                       |
| 36       | Phase 40, whose tombstone entries list a tombstone that a delete replaces, before any rewire makes a past holder that a replace could drop |
| 39       | RFC 0120 Phases 20 to 28 and 52                                                                                                            |
| 41       | SY-6990, the link framework, which decides how every write applies its effects                                                             |

Other RFCs wait on this one: RFC 0120 Phases 21 and 24 on Phase 3, the calculation
record, which also stops the Core from reading node bits; RFC 0120 Phase 43 on Phase 29,
which builds the token form of §4.5; RFC 0120 Phase 44 on Phase 14, which builds the
retargets; and RFC 0120 Phase 50 on Phases 1 and 31. RFC 0120 Phase 24 gives clocks
their own key range, and its Phase 50 lifts the channel key cap and builds channel v3.
RFC 0121 moves the storage half of create, rename, and delete out of the commit hook.

| Phase | Scope                                                       | Touches                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | Depends on     |
| ----- | ----------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------- |
| 1     | Track what uses each channel and what blocks its delete     | `gorp`, `oracle/plugin/go/query`, `oracle/domain`, `schemas/synnax`, `core/pkg/service/channel`, `core/pkg/service/task`, `core/pkg/service/signals`, `core/pkg/api/channel`, `client/ts/src/channel`, `client/py/synnax/channel`, `pluto/src/schematic`, `pluto/src/table`, `pluto/src/channel`, `console/src/feature/channel`, `core/pkg/service/resource`, `core/pkg/service/group`, `core/pkg/service/arc/directory`, `core/pkg/api/secret`                                                                                                                                                                        | -              |
| 2     | Signal every reference change on one channel                | `core/pkg/service/signals`, `client/ts/src/query`, `client/ts/src/channel`, `client/ts/src/secret`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | 1              |
| 3     | Give calculations their own record                          | `schemas/synnax/channel.oracle`, `schemas/synnax/status.oracle`, `core/pkg/service/calculation`, `core/pkg/service/channel`, `core/pkg/service/channel/resolver`, `core/pkg/service/framer`, `core/pkg/service/arc`, `core/pkg/api/calculation`, `core/pkg/api/channel`, `client/ts/src/channel`, `client/py/synnax/channel`, `client/cpp/channel`, `client/ts/src/calculation`, `client/py/synnax/calculation`, `pluto/src/calculation`, `console/src/platform/channel`, `client/ts/src/framer/cache`, `schemas/synnax/arc.oracle`, `core/pkg/api/arc`, `client/cpp/arc`                                              | 1              |
| 4     | Add unique indexes and spaces to Gorp                       | `gorp`, `core/pkg/service/channel`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | 1              |
| 5     | Read single-quoted channel names in Arc                     | `arc/go/parser`, `arc/go/analyzer`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | 4              |
| 6     | Check the name rule on writes                               | `core/pkg/service/channel`, `core/pkg/service/group`, `core/pkg/service`, `core/cmd/start`, `arc/go/lsp`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               | 4              |
| 7     | Migrate stored names, folders, and text to the name rule    | `core/pkg/service`, `core/pkg/service/channel`, `core/pkg/service/group`, `core/pkg/service/arc`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       | 6              |
| 8     | Give channel names the rule and remove the flag and lexer   | `arc/go/parser`, `core/pkg/service/calculation`, `core/cmd/start`, `core/pkg/service/arc`, `core/pkg/service/channel`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | 5, 7           |
| 9     | Make sibling names unique in each folder                    | `oracle/domain/group`, `oracle/plugin/go/group`, `schemas/synnax/group.oracle`, `core/pkg/service/group`, `core/pkg/service/channel`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   | 7              |
| 10    | Look channels up by path and add descriptions               | `schemas/synnax/channel.oracle`, `core/pkg/service/channel`, `core/pkg/api/channel`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    | 9              |
| 11    | Look channels up by path in the TS client                   | `client/ts/src/channel`, `client/ts/src/framer`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        | 10             |
| 12    | Look channels up by path in Python and C++                  | `client/py/synnax/channel`, `client/cpp/channel`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       | 11             |
| 13    | Rename the Gorp detach hook to OnRewrite                    | `gorp`, `core/pkg/service`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | 1              |
| 14    | Generate a retarget for every key reference                 | `gorp`, `oracle/plugin/go/query`, `core/pkg/service/lineplot`, `core/pkg/service/log`, `core/pkg/service/schematic`, `core/pkg/service/table`                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | 13             |
| 15    | Plan the records that a channel delete touches              | `gorp`, `core/pkg/service/impact`, `core/pkg/service/channel`, `core/pkg/service/task`, `core/pkg/api/channel`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         | 1              |
| 16    | Serve impact plans and apply them in the Core API           | `core/pkg/api/impact`, `schemas/synnax/impact.oracle`, `schemas/synnax/impact_api.oracle`, `core/pkg/api/channel`, `core/pkg/api/group`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | 15             |
| 17    | Keep a tombstone of a deleted channel's path                | `schemas/synnax/channel.oracle`, `core/pkg/service/channel`, `core/pkg/service/channel/tree`, `core/pkg/service/group`, `core/pkg/service`, `core/pkg/service/impact`                                                                                                                                                                                                                                                                                                                                                                                                                                                  | 4, 7, 15       |
| 18    | Heal display links when a channel takes a tombstone path    | `gorp`, `core/pkg/service/impact`, `core/pkg/service/channel`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | 14, 17         |
| 19    | Plan and apply impact in the TS and Python clients          | `client/ts/src/impact`, `client/py/synnax/impact`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      | 16             |
| 20    | Filter channels that nothing uses                           | `gorp`, `core/pkg/service/channel`, `core/pkg/api/channel`, `client/ts/src/channel`, `client/py/synnax/channel`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        | 1              |
| 21    | Add the channel explorer by folder                          | `schemas/synnax/view.oracle`, `console/src/feature/channel`, `console/src/platform/tree`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               | 10             |
| 22    | Show a channel's uses in the inspector                      | `console/src/feature/channel`, `pluto/src/channel`, `console/src/platform/settings`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    | 2, 21          |
| 23    | Pick channels by path in Pluto                              | `pluto/src/channel`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    | 11             |
| 24    | Show one dialog for every impact plan                       | `console/src/feature/impact`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | 19             |
| 25    | Name channels by path in Arc                                | `arc/go/parser`, `arc/go/symbol`, `arc/go/analyzer`, `core/pkg/service/channel/resolver`, `core/pkg/service/calculation`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               | 10             |
| 26    | Store the keys of each compile on Arcs and calculations     | `schemas/synnax/arc.oracle`, `schemas/synnax/drift.oracle`, `core/pkg/service/arc`, `core/pkg/service/calculation`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | 3, 25          |
| 27    | Show the used-by-nothing filter in the explorer             | `console/src/feature/channel`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | 20, 21, 26     |
| 28    | Name channels by path in exported files                     | `oracle/plugin/go`, `core/pkg/service/imex`, `core/pkg/service/imex/session`, `core/pkg/service/arc`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   | 16, 25         |
| 29    | Edit Arc and calculation text in rename plans               | `arc/go/text`, `core/pkg/service/arc`, `core/pkg/service/calculation`, `core/pkg/service/channel/tree`, `core/pkg/api/calculation`, `client/ts/src/calculation`, `client/py/synnax/calculation`, `schemas/synnax/calculation.oracle`, `pluto/src/calculation`, `console/src/platform/channel`, `arc/go/parser`, `arc/go/symbol`, `arc/go/lsp`, `x/go/stamp`, `core/pkg/service`, `core/pkg/service/channel`, `core/pkg/service/impact`, `schemas/synnax/impact.oracle`, `core/pkg/api/impact`, `core/pkg/api/group`, `core/pkg/api/channel`, `client/ts/src/impact`, `client/py/synnax/impact`, `gorp`, `core/pkg/api` | 18, 25         |
| 30    | Plan every channel rename and move, the LSP rename included | `arc/go/lsp`, `core/pkg/service/channel`, `core/pkg/service/channel/tree`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | 29             |
| 31    | Make channel names unique only within their folder          | `core/pkg/service/channel`, `core/pkg/service/channel/resolver`, `core/pkg/service/arc`, `core/pkg/service/calculation`, `core/pkg/service/metrics`, `schemas/synnax/arc.oracle`                                                                                                                                                                                                                                                                                                                                                                                                                                       | 9, 23, 26, 30  |
| 32    | Drop naming rules on folders from the RFC                   | `docs/tech/rfc/0119-channel-names-references-and-records.md`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | -              |
| 33    | Keep dead channel keys in line plots and logs               | `core/pkg/service/lineplot`, `core/pkg/service/log`, `schemas/synnax/log.oracle`, `pluto/src/lineplot`, `pluto/src/log`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | 1, 18          |
| 34    | Read channels as measurements on request                    | `core/pkg/service/framer/iterator`, `core/pkg/api/framer`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | 17             |
| 35    | Check access and delete by path over measured pieces        | `core/pkg/api/framer`, `core/pkg/service/channel/tree`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 | 34             |
| 36    | Rewire a path to another channel                            | `core/pkg/service/channel/tree`, `core/pkg/service/channel`, `core/pkg/service/impact`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 | 30, 34         |
| 37    | Publish a history change when a rewire commits              | `core/pkg/service/framer`, `client/ts/src/framer`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      | 36             |
| 38    | Ask for measured reads in clients and calculations          | `client/ts/src/framer`, `client/py/synnax/framer`, `console/src`, `core/pkg/service/calculation`, `core/pkg/service/sift`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | 11, 12, 19, 34 |
| 39    | Document the new model                                      | `site/docs`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | 3, 31          |
| 40    | Move channel folder edits and heal policies to channel/tree | `core/pkg/service/channel/tree`, `core/pkg/service/impact`, `schemas/synnax/impact_api.oracle`, `core/pkg/api/impact`, `core/pkg/api/group`, `client/ts/src/impact`, `client/py/synnax/impact`                                                                                                                                                                                                                                                                                                                                                                                                                         | 15, 16, 18     |
| 41    | Route every path write through channel/tree                 | `core/pkg/service/channel`, `core/pkg/service/group`, `core/pkg/service`, `core/pkg/service/channel/tree`, `core/pkg/api/channel`, `core/pkg/api/arc`, `core/pkg/api/group`                                                                                                                                                                                                                                                                                                                                                                                                                                            | 40             |
| 42    | Read a digit-only string as a path in every lookup          | `core/pkg/service/channel`, `client/ts/src/channel`, `client/ts/src/framer`, `client/py/synnax/channel`, `client/cpp/channel`, `console/src/feature/labjack/task`, `console/src/feature/modbus/task`, `console/src/feature/ni/task`                                                                                                                                                                                                                                                                                                                                                                                    | 12, 38         |

## 6 Resolved decisions

**6.0 `reset` and `primary` are keys.** Names behind `{name, key}` entries give one rule
for every channel a calculation names, but need a rewrite of plain fields on a rename
and a name made of digits for a deleted reset. The trade is real: a dead `reset` shows
no name.

**6.1 The calculation moves by a staged copy.** Writing calculations inside the channel
chain takes one transaction, but the channel versions package then imports a calculation
package. A parse in the migration ties frozen code to the live grammar.

**6.2 The unique key is (parent, name), in one space per scope.** A key with the scope
costs 48 B against 32 B (222 MB against 175 MB at 1,000,000). An index that turns
invalid on a stored duplicate forces a dedupe across the Core when the index lands.

**6.3 A delete leaves a note with the record delete.** A missing channel record does not
prove a delete: a restored backup, lost metadata, or a Core pointed at the wrong
metadata gives the same state. So the transaction that deletes a record also saves a
pending-drop note, and the Core calls Cesium's `Delete` after the commit (RFC 0121
§4.1). The note and the record delete commit together, so no metadata loss splits them.
A key with data, no record, and no note stays, with a warning status and an explicit
purge. Rejected: an intent in Cesium before the commit, which splits one policy across
two stores, and a sweep on absence alone, which turns lost metadata into lost telemetry.

**6.4 Names stay on the channel and in text.** A namespace service that maps names to
keys makes every list, search, codec error, and Arc lookup a join. Key tokens in Arc
text need a name overlay in the editor and a translation on export. The rename and its
text edits commit in one transaction, and text that does not parse is edited from its
lexer tokens, so no parse fails a rename (RFC 0082 §5.6).

**6.5 A compile looks each path up again, and nothing pins it.** A path names a
measurement on a stand, so a sensor moved to another port is a rename of the channel
that it feeds, and a channel made again at a path is that measurement. An import into
another Core binds by path, so a remade channel binds the same way. Rejected: an entry
that pins a name to its first key and fails compile after a delete and a remake, with
"Save to accept" or a `Rebind` action to move it: it makes text mean a key that the user
cannot see, and a script that sends the same text again fails on every Core but the
first.

**6.6 Two lists on an Arc, one quoted token per path.** One list with a direction
computed from the compiled program makes where-used compile programs at the API layer. A
quote per segment needs a lexer rule per segment and a rewrite of several tokens.

**6.7 A module member and a channel path with one name fail compile.** A new channel
`math.sqrt` stops a program that calls `math.sqrt`. The other option lets the module
member win with a warning, so that the channel needs the quoted form. Not taken.

**6.8 Every lookup is a key or a path, in the Core.** A string with no `.` is the root
channel of that name. A match in any folder lets a channel made in another folder change
what a working script means, or fail it; a digit string that falls back to a key has the
same fault. One rule in one place keeps every client and Arc the same, and a delete that
looks up and acts in one transaction acts on what it found. The cost: a script breaks
when a person moves its channel into a folder, and the error names the new path.
Rejected: a bare name that matches any folder, and lookup code in each client.

**6.9 Exact names in NFC, no invisible characters, no stored path.** A case-blind rule
renames legal names on upgrade. Only `Cc` lets two names look the same. The cost: a
zero-width joiner sequence is refused. A stored path makes a folder rename rewrite every
record below it.

**6.10 A weak link is checked for an issued key only.** A check that the target exists
stops a copy, an import, or an undo of a holder with a dead link. No check at all lets a
link hold a key that a later channel takes.

**6.11 No stored `internal`, no reserved prefix.** The flag stores a fact that the
makers know, and a reserved `sy_` prefix refuses legal names. The cost: `Declare` adopts
a user channel with the same name and shape. The set lives on the channel service, which
every maker already holds, not on a second injected instance. One word, built-in, names
these channels in every layer.

**6.12 Smaller shapes.** A calculation delete leaves its output: deleting both would be
the only cascade to a channel. `data_type` stays a name: a code saves 10 B and freezes a
second number space. The expression is a string: a CRDT document costs 28 B per
character. Typed paths are not needed: the shared space gives the check.

**6.13 One plan for every link change.** A rewrite that always edits text after a rename
gives the user no say, and edits text that meant the old channel. Observers in each
service decide alone, so no dialog can show the whole change.

**6.14 History on the channel that holds the path, read on request.** Six other shapes
fail the scenarios of the bake-off: a field on the new channel, a log of name moves, a
history per path, a measurement record over channels, segments that Cesium attaches, and
a snapshot per range. A key names one channel's own data, so a read by key stays raw.
The cost: a caller must ask for the measurement.

**6.15 A channel made again at a path heals its display links.** A path names a
measurement (§6.5), so a remade channel is that measurement. The other option keeps
"deleted channel" on each display until a person picks again. The cost: a remake for
another purpose heals by default, and only the dialog shows it.

## 7 Open questions

1. Refuse leading and trailing spaces in a name. The lock bans three classes only.
2. A cap on name length (none today), and the `description` cap of 1,024 characters.

## 8 What this RFC does not cover

- Units, limits, the channel's enumeration link, templates (RFC 0088), federation roots,
  state and command pairs, and search by path text (RFC 0099 decision 3).
- Clocks, device paths, the wire, type changes, and the key counter (RFC 0120).
- Segments, the storage delete, its sweep, and the writer guard (RFC 0121).
- Naming rules on folders. A rule would cover only the direct members of one folder, a
  new folder would start with none, and a channel at the top level sits in no folder, so
  no rule could hold a convention for the whole Core. Phase 32 records the drop, and the
  other phases keep their numbers.
