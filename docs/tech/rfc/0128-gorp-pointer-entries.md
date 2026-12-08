# 128 Gorp - Pointer entries

- **Author**: Patrick Dotson
- **Date**: 2026-12-08
- **Related**: [RFC 0034 - Gorp in-memory indexes](0034-gorp-indexes.md),
  [RFC 0048 - Oracle predecessor-chain type versioning](0048-oracle-predecessor-chain-versioning.md)

## 0 Summary

Gorp tables take a pointer entry type, such as `gorp.Table[label.Key, *label.Label]`. Go
compiles one copy of generic code for all pointer type arguments, so each table stops
adding its own copy of the Gorp query, index, and writer code. Stored keys do not
change: a table's key prefix, table name, and migration namespace come from the element
type. The generated service APIs keep value types, so `label.Retrieve.Entries` still
takes `*[]label.Label`. Oracle makes most of the change. This RFC plans 19 PRs.

## 1 Motivation

- **Each table compiles its own Gorp**: Go stencils generic code once per GC shape. Each
  struct type is its own shape, and all pointer types share one. The Core has 91 tables
  and about 180 typed migrations, so each package that uses a table compiles the Gorp
  code again for each entry type.
- **The cost is large per table**: in a package that opens tables with an index, a
  filter, a create, an update, and a delete (`-race`), each added table costs 0.35 s and
  688 functions with value entries, and 0.09 s and 292 functions with pointer entries.
  One table costs the same in both forms (0.81 s against 0.85 s). The spike package of
  40 tables took 10.6 s with value entries and 3.0 s with pointer entries.
- **Gorp does not yet support pointer entries in the Core**: three faults block a plain
  switch. Each was seen in a spec on `main`:
  - `types.Name[*T]` returns `*pkg.T` (`x/go/types/name.go:30`), so a pointer table
    stores under a new key prefix (`gorp/internal/key/key.go:29`) and finds no data.
  - `types.Name` calls `CustomTypeName` on a nil `*T`, which panics for the value
    receivers that Oracle generates, such as
    `core/pkg/service/ni/device/versions/v2/entry.gen.go:17`.
  - The Orc codec (`x/go/encoding/orc/codec.go:93`) cannot decode into `**T`. The spike
    passed only because Gorp specs use MessagePack.

## 2 Principles

1. **Stored keys never change** (principle 10): a spec pins every table's stored name
   before the switch, and the same spec passes after it.
2. **The simple call stays simple** (principles 8 and 9): a caller writes one type
   argument for the entry, as today. Service APIs keep value types.
3. **Gorp hides the pointer work** (principles 2 and 4): Gorp allocates the entry it
   decodes. No caller allocates for Gorp or copies to get a stable entry.
4. **Generate, never hand-edit**: the Oracle Go plugins write the generated half.
5. **Measure the hot paths against `main`**: no hot benchmark is more than 10 % slower.

## 3 Design

### 3.0 API choice

Gorp keeps its signatures. The entry type argument becomes a pointer at each use:
`gorp.Table[Key, *Label]`, `gorp.MatchKeys[Key, *Label]`. Measured on the spike branch
`spike/sy-7431-pointer-decode`:

| Form                                     | Per added table   | Caller writes               |
| ---------------------------------------- | ----------------- | --------------------------- |
| Value `E` (today)                        | 0.35 s, 688 fn    | `Table[Key, Label]`         |
| Plain pointer `E`                        | 0.09 s, 292 fn    | `Table[Key, *Label]`        |
| Constraint `[T any, E interface{*T; …}]` | per `T`, as today | `Table[Key, Label, *Label]` |

A type parameter `T` that is a struct gives each function that carries it its own shape.
A small probe showed one copy per `T` for the constraint form, and one shared copy for
plain pointers. Go infers no type arguments for a generic type, so the constraint form
also adds a third argument at each use. Plain pointer `E` wins on both.

The constraint form is right for a thin generic function whose callers rely on
inference. `migrate.NewEntry` (`gorp/migrate/migrate.go:54`) takes
`[IK, OK Key, I, O any, PI interface{ *I; Entry[IK] }, PO interface{ *O; Entry[OK] }]`.
Its 137 callers pass value transforms and do not change, and its reader and writer use
the shared pointer copy. The probe confirmed that inference fills `PI` from `I`.
`migrate.Codec` and `migrate.NormalizeKeys` take the same form. Their callers write
`Codec[Key, Label]`; Phase 2 confirms that this partial list still compiles.

### 3.1 Gorp changes

- **Names**: `types.Name[*T]` returns `types.Name[T]`, and it reads `CustomTypeName`
  from a zero `T`, not a nil `*T`. This fixes the key prefix (`gorp/table.go:126`), the
  table name (`gorp/table.go:135`), the migration namespace (`gorp/table.go:149`), the
  plural in errors, and the signal channel names `sy_<name>_set`
  (`core/pkg/service/signals/table.go:78`), which are stored channel names. No caller of
  `types.Name` depends on the `*pkg.T` form.
- **Decode**: one helper decodes every entry (`gorp/reader.go:70`, `:169`,
  `gorp/retrieve.go:447`, `gorp/writer.go:292`, `gorp/observe.go:93`). For a pointer `E`
  it decodes into a new `T`, so an entry that Gorp already returned is never
  overwritten. A scan takes new values from a slab of 32, which keeps the scan at one
  allocation per 32 entries.
- **Nil entries**: a create or set with a nil entry returns a validation error that
  names its index.

Prototype runtime, Orc codec, 3 runs each on a shared machine. Phase 1 runs them again
on CI (§4.1):

| Benchmark           | Value             | Pointer            |
| ------------------- | ----------------- | ------------------ |
| Retrieve by key     | 616-643 ns, 6 al  | 619-678 ns, 7 al   |
| Scan 1,000, no slab | 123-129 µs        | 139-142 µs (+14 %) |
| Scan 1,000, slab    | 126-133 µs, 68 kB | 129-131 µs, 55 kB  |
| Create 100          | 101-105 µs        | 100-103 µs         |

### 3.2 Oracle changes

Every generic Gorp use in generated code is in the 60 `retrieve.gen.go` files, which the
`query` plugin writes. That plugin writes the pointer type in each Gorp type argument
(`oracle/plugin/go/query/query.go:1283` and the rest of its templates). The generated
`Retrieve` keeps its value surface: `Entry(*Label)` and `Entries(*[]Label)`
(`core/pkg/service/label/retrieve.gen.go:241`, `:248`) bind a pointer result inside and
copy the values out after `Exec`. The generated `Match` (`:171`) keeps
`func(ctx, r, e *Label)` and passes `*e` through, so the `where.gen.go` files of the
`filter` plugin do not change. The reference templates
(`oracle/plugin/go/query/ref_walk.go:1823`) read entries through `(*e)`. The `entry`,
`imex`, and `marshal` plugins name no Gorp generic type and do not change for the
switch; `marshal` writes the name pins of §4.0.

### 3.3 Mixed forms during the move

A value table and a pointer table of one entry type store under the same prefix with the
same codec, so both read each other's entries. The Gorp spec proves it. A package can
move in its own PR. Only code that passes a Gorp value between the two forms fails to
compile, and the switch PR fixes those places.

### 3.4 End state

When the Core has no value entries, Gorp takes pointer entries only. `OpenTable`,
`WrapReader`, and `WrapWriter` panic on a value `E`, which is a programming fault.
Callbacks that take `*E` (filters, index and reference functions, `Iterator.Value`) take
`E`, so no caller writes `**T`.

## 4 Proof and gates

### 4.0 Stored keys

1. Gorp spec (Phase 1): for a plain type, a `CustomTypeName` type, and a type with no
   name, a pointer table writes keys equal byte for byte to a value table, under the
   same migration namespace and table name. A value table reads what a pointer table
   wrote. `types.Name[*T]` does not panic on a nil pointer.
2. Name pins (Phase 3, green on `main` before the switch): one generated spec per stored
   entry type sets `types.Name` of `T` and of `*T` equal to the stored name in the
   schema. The `marshal` test generator (`oracle/plugin/go/marshal/test_gen.go`) writes
   it into each version's `codec_gen_test.go`, so the old versions that migrations read
   are pinned too. The tables that Oracle does not wrap
   (`core/pkg/service/task/config/config.go:328`, one per task config type, and
   `core/pkg/service/secret/grant/service.go:93`) get the same spec by hand. A signals
   spec pins `sy_<name>_set` for both forms.
3. Coverage (Phase 5): the PR lists each of the 54 `OpenTable` sites (91 tables) with
   its pin spec. A table with no pin blocks the merge.

### 4.1 Benchmarks

Run on a CI probe runner with `-count 10` and `benchstat`, on `main` and the branch:

- Phase 1: all 34 Gorp benchmarks, and pointer twins of the retrieve, scan, filter,
  create, update, and delete benchmarks with the Orc codec.
- Phase 5: `core/pkg/service/channel/retrieve_bench_test.go`,
  `core/pkg/service/channel/search_bench_test.go`, and `core/pkg/api/channel`.

The gate fails when a benchmark is more than 10 % slower in `ns/op` with `p < 0.05`. One
more allocation for a single-entry read is allowed. Each PR body also gives the Core CI
build and test time against `main`. Coverage flags do not change.

## 5 Implementation phases

Phase 5 is one mechanical PR of about 2,000 lines (1,519 generated uses and the forced
hand edits). It breaks the 200-line rule because the generated and the hand-written
halves of a package must agree to compile. Phase 4 lands the plugin logic alone so the
review reads the logic, not the output. Phases 6 to 16 can run in parallel.

| Phase | Scope                                                       | Touches                                                                                                                                                                                                                                                           | Depends on                                 |
| ----- | ----------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------ |
| 1     | Read and write pointer entries in Gorp                      | `gorp`, `x/go/types`                                                                                                                                                                                                                                              | -                                          |
| 2     | Share the code of typed migrations                          | `gorp/migrate`                                                                                                                                                                                                                                                    | 1                                          |
| 3     | Pin the stored name of each table in a spec                 | `oracle/plugin/go/marshal`, `core/pkg/service`                                                                                                                                                                                                                    | 1                                          |
| 4     | Write pointer entries from the Oracle plugins behind a flag | `oracle/plugin/go/query`                                                                                                                                                                                                                                          | 1                                          |
| 5     | Switch the generated tables to pointer entries              | `oracle/plugin/go/query`, `core/pkg`                                                                                                                                                                                                                              | 2, 3, 4                                    |
| 6     | Use pointer entries in the schematic service                | `core/pkg/service/schematic`                                                                                                                                                                                                                                      | 5                                          |
| 7     | Use pointer entries in the channel and label services       | `core/pkg/service/channel`, `core/pkg/service/label`, `core/pkg/service/color`                                                                                                                                                                                    | 5                                          |
| 8     | Use pointer entries in the task and rack services           | `core/pkg/service/task`, `core/pkg/service/rack`, `core/pkg/service/driver`, `core/pkg/service/bus`                                                                                                                                                               | 5                                          |
| 9     | Use pointer entries in the Arc and group services           | `core/pkg/service/arc`, `core/pkg/service/group`, `core/pkg/service/calculation`                                                                                                                                                                                  | 5                                          |
| 10    | Use pointer entries in the visualization services           | `core/pkg/service/status`, `core/pkg/service/panel`, `core/pkg/service/lineplot`, `core/pkg/service/table`                                                                                                                                                        | 5                                          |
| 11    | Use pointer entries in the range and project services       | `core/pkg/service/ranger`, `core/pkg/service/project`, `core/pkg/service/log`, `core/pkg/service/view`                                                                                                                                                            | 5                                          |
| 12    | Use pointer entries in the access services                  | `core/pkg/service/auth`, `core/pkg/service/access`, `core/pkg/service/secret`, `core/pkg/service/certificate`, `core/pkg/service/user`                                                                                                                            | 5                                          |
| 13    | Use pointer entries in the hardware services                | `core/pkg/service/ni`, `core/pkg/service/legacy`, `core/pkg/service/ethercat`, `core/pkg/service/labjack`                                                                                                                                                         | 5                                          |
| 14    | Use pointer entries in the protocol services                | `core/pkg/service/http`, `core/pkg/service/mqtt`, `core/pkg/service/kafka`, `core/pkg/service/opcua`, `core/pkg/service/modbus`, `core/pkg/service/sift`, `core/pkg/service/pagerduty`, `core/pkg/service/udp`, `core/pkg/service/tcp`, `core/pkg/service/serial` | 5                                          |
| 15    | Use pointer entries in the remaining services and the API   | `core/pkg/service/signals`, `core/pkg/service/icd`, `core/pkg/service/ontology`, `core/pkg/service/resource`, `core/pkg/service/enumeration`, `core/pkg/api`                                                                                                      | 5                                          |
| 16    | Use pointer entries in the service layer specs              | `core/pkg/service`, `core/cmd/purge`, `x/go/testutil`                                                                                                                                                                                                             | 5                                          |
| 17    | Use pointer entries in the Gorp specs                       | `gorp`                                                                                                                                                                                                                                                            | 1                                          |
| 18    | Pass pointer entries to Gorp callbacks as `E`               | `gorp`, `oracle/plugin/go/query`, `core/pkg`                                                                                                                                                                                                                      | 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17 |
| 19    | Reject value entries in Gorp                                | `gorp`                                                                                                                                                                                                                                                            | 18                                         |

Tiers: Phases 1, 2, and 19 are `review/human`, because they change how Gorp reads,
names, and migrates stored data. The rest are `review/bot`: tests, generator logic whose
output does not change, and mechanical type edits that the name pins guard.

Compatibility: no stored key, codec, or channel name changes, so each stable release
upgrades to the next with no migration.

## 6 Resolved decisions

1. **Plain pointer `E` over a pointer constraint**: the constraint form keeps one copy
   per struct type and adds a type argument at each use. Its one strength, a `new(T)`
   without reflection, Gorp gets from the decode helper at the cost of one `reflect.New`
   per entry or per slab.
2. **Value service APIs over pointer service APIs**: changing `Entries(*[]Label)` to
   `*[]*Label` would touch 556 bind sites and their callers for no compile gain, since
   the generated wrappers are not generic. The cost is one copy per returned entry and
   one slice of pointers per retrieve (24.6 kB per 1,000 small entries). The trade is
   real.
3. **Value-facing Gorp over pointer internals rejected**: a Gorp that keeps value `E`
   and calls a pointer core inside would leave every caller unchanged. Go cannot reach
   the methods of `*E` from a type parameter `E` without a second type argument, so the
   shell needs `Table[Key, Label, *Label]` and loses.
4. **Fix names in `types.Name`, not in Gorp**: the signal channel names also come from
   `types.Name`, so a Gorp-only fix would rename stored channels.

## 7 Open questions

1. Should the end state (Phases 17 to 19) ship? It costs about 1,800 mechanical lines
   (1,560 Gorp spec uses and about 240 callback sites) and removes `**T` from the API
   and the chance of a new value table. The recommendation is yes.
