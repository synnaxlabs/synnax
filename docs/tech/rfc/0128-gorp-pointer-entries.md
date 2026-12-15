# 128 Gorp - Pointer entries

- **Author**: Patrick Dotson
- **Date**: 2026-12-08
- **Related**: [RFC 0034 - Gorp in-memory indexes](0034-gorp-indexes.md),
  [RFC 0048 - Oracle predecessor-chain type versioning](0048-oracle-predecessor-chain-versioning.md)

## 0 Summary

Gorp tables take a pointer entry type, such as `gorp.Table[label.Key, *label.Label]`. Go
compiles one copy of generic code for all pointer type arguments, so a table stops
adding its own copy of the Gorp query, index, and writer code. Stored keys and channel
names do not change. Generated service APIs keep value types, and Gorp decodes straight
into the caller's values, so reads copy less than today. One PR switches the whole Core,
so `main` never holds both forms. The same PR makes Gorp take pointer entries only. This
RFC plans 8 PRs, and none may regress a benchmark under the gate of §4.1.

## 1 Motivation

- **Each package compiles its own Gorp**: Go stencils generic code once per GC shape and
  compiles each instance again in every package that needs it. Each struct type is its
  own shape, and all pointer types share one. A package that names `*service.Layer`
  compiles every Gorp instance of the service layer. Measured on `main` with
  `go tool nm` on the package archives (`gorp/zzproto/scripts` on
  `spike/sy-7431-pointer-decode`):

  | Package build                  | Functions | Shaped Gorp bodies | Removed by pointers |
  | ------------------------------ | --------- | ------------------ | ------------------- |
  | `pkg/api/config`               | 66,482    | 32,532             | 17,147              |
  | `pkg/api/label` external specs | 66,805    | 32,663             | 17,147              |
  | `pkg/service` external specs   | 82,557    | 40,727             | 23,234              |
  | `pkg/service/schematic` specs  | 14,841    | 6,412              | 3,539               |
  | 436 sampled builds, in total   | 1,632,232 | 662,879            | 228,703             |

  "Removed" counts the bodies that differ only in a struct shape argument; with pointer
  entries they become one body. Per-type wrappers and the other bodies stay.

- **The removed bodies cost 13 to 17 CPU minutes per build**: the probe in
  `gorp/zzproto` (`-race`) compiles one removed body in 0.48 ms (each added table: 0.19
  s for 396 bodies). The Core test build has 79 test builds that import the service
  layer or its test helpers (about 17,100 removed bodies each, 1.35 million in total),
  417 other test builds (0.1 to 0.56 million, from the sampled specs), and about 180,000
  in the 430 sampled non-test packages. That is 1.65 to 2.1 million bodies, or 13 to 17
  minutes of compile CPU, summed over parallel package builds, not wall time. For scale,
  SY-7423 measured 100 to 178 CPU minutes of Core compile per CI shard.
  `gorp.BindValues` (§3.2) adds a small copy per `T` back. Phase 1 measures the real
  figure on CI, and Phase 7 measures it again.

- **Four faults block a switch**, each seen on `main`:
  - `types.Name[*T]` returns `*pkg.T` (`x/go/types/name.go:30`), so a pointer table
    stores under a new key prefix (`gorp/internal/key/key.go:29`) and finds no data.
  - `types.Name` calls `CustomTypeName` on a nil `*T`, which panics for value receivers,
    such as `core/pkg/service/ni/device/versions/v2/entry.gen.go:17`.
  - The Orc codec (`x/go/encoding/orc/codec.go:93`) cannot decode into `**T`.
  - A writer that no table built finds its indexes with `t.(*Table[K, E])`
    (`gorp/writer.go:155`) and skips a table of the other form with no error, so it
    stages no index, unique, or reference change.

## 2 Principles

1. **Stored keys never change** (principle 10): specs pin every stored name before Gorp
   changes and stay green through every phase.
2. **The simple call stays simple** (principles 8 and 9): one type argument for the
   entry, and value types at the service APIs.
3. **Gorp hides the pointer work** (principles 2 and 4): Gorp allocates or reuses the
   value it decodes into. Callers neither allocate for Gorp nor copy its results.
4. **No regression at any phase**: no benchmark gets more allocations, or slower in time
   or bytes past the floor of §4.1, and the plan names the gains it must show (§4.2).
5. **Generate, never hand-edit**: the Oracle `query` plugin writes the generated half.

## 3 Design

### 3.0 API

The entry type argument becomes a pointer: `gorp.Table[Key, *Label]`. A pointer
constraint, `[T any, E interface{ *T; Entry[K] }]`, loses: a probe showed one compiled
copy per `T`, and Go infers no type arguments for a generic type, so each use would read
`Table[Key, Label, *Label]`.

The constraint form fits a thin generic function whose callers rely on inference. Phase
8 changes `migrate.NewEntry` and `migrate.NewInstrumentedEntry`
(`gorp/migrate/migrate.go:56`, `:82`, 148 callers) to take
`[IK, OK Key, I Entry[IK], O Entry[OK], PI interface{ *I; Entry[IK] }, PO interface{ *O; Entry[OK] }]`.
Inference fills `PI` from `I`, so callers keep value transforms and the reader and
writer use the shared copy. `I` and `O` keep the `Entry` constraint: with `I, O any`, Go
does not infer `IK` and `OK` from the methods of `PI` and `PO`. `migrate.Codec` and
`migrate.NormalizeKeys` change the same way, and `Codec[Key, Label]` still compiles.

### 3.1 Names

`types.Name[*T]` returns `types.Name[T]`. For a value `T` it keeps today's path: it
reads `CustomTypeName` from `var t T` with no reflection. For `*T` it reads it from a
zero `T`, never from a nil pointer. This fixes the key prefix (`gorp/table.go:126`), the
table name (`:135`), the migration namespace (`:149`), and the signal channel names
`sy_<name>_set` and `sy_<name>_delete` (`core/pkg/service/signals/table.go:78-81`). A
Gorp-only fix would rename those stored channels.

### 3.2 Reads

- **Value binds decode in place**: the generated `Entry(*Label)` and `Entries(*[]Label)`
  (`core/pkg/service/label/retrieve.gen.go:241`, `:248`) call a thin Gorp function in
  the constraint form, `gorp.BindValues(r, dst)`, inferred from `dst *[]T`. Gorp zeroes
  the next element of `*dst`, decodes the candidate into it, tests the filter on it, and
  reuses the element when the filter rejects it. A read by keys grows `*dst` once to the
  key count. Gorp holds element indexes until the last decode, then sorts or validates
  on the final array. There is no `[]*T` and no copy after `Exec`.
- **One-key `Entry` reads decode into the caller's variable**: this applies to a read of
  one key with no other filter, no `Limit`, and no `OrderBy`, which nothing can reject
  after the decode. Gorp zeroes the variable only after it finds the key, so a miss
  (`ErrNotFound`) leaves the variable as it was. The variable is unspecified only when
  `Exec` returns a decode error. Other `Entry` reads decode each candidate into a
  scratch value and copy it to the caller's variable only on a match. A Phase 4 spec
  covers the miss, `Where(MatchKeys(a, b)).Limit(1).Entry(&e)`, and an ordered read.
- **Pointer binds use blocks**: Gorp decodes a `[]*T` result into blocks of 32 values,
  made with `reflect.MakeSlice`. It keeps the block slice and an index and takes the
  address of an element only below the length, so no pointer passes the end. A rejected
  entry reuses its slot, which Gorp zeroes before the next decode, so a block holds only
  returned entries. A key read sizes its last block to the keys left. A kept entry pins
  at most its 31 neighbors, which the caller also received.
- **Reads that keep nothing reuse one value**: count, exists, reference checks, and
  rejected candidates decode into one scratch value, as `Iterator.Value` does on `main`
  (`gorp/reader.go:163`). On `main`, count and exists by keys build a slice of the key
  count (`gorp/retrieve.go:298`, `:345`); Phase 4 drops it when the query has no
  validator. With a validator, they keep their matches on the keys path (`:517`), the
  count scan (`countScan`, `:371`), and the exists scan, which binds one entry and sets
  a limit of 1 (`:308-314`). A Phase 4 spec covers each of the three. Gorp zeroes the
  scratch value before each decode, because a generated decoder leaves an absent
  optional field as it was (`core/pkg/service/channel/versions/v2/codec.gen.go:99`). A
  spec rejects a candidate with an optional field set, then keeps one without it, and
  checks the field is empty.
- **Deletes**: `EntryChange.Value` is nil for a delete. The switch audits each reader of
  `Value` on the delete path, such as `core/pkg/service/calculation/graph/graph.go:658`,
  which reads `ch.Name` today.

### 3.3 Writes

A writer encodes `any(e)`. A value `E` boxes a heap copy of each entry; a pointer does
not. An update change gets the decoded pointer, so it edits in place with no copy in or
out. Create and set return a validation error for a nil entry, with its index.

A single write builds a one-element slice in `Entries.All` (`gorp/entries.go:116`) in
both forms. Phase 4 gives `Create` with one bound entry a single-entry path to the
writer that builds no slice. The Phase 4 benchmark shows whether the bound variable
still moves to the heap; the gain is claimed only as that benchmark measures it.

### 3.4 One form at a time

Phase 3 makes `openTables` (`gorp/writer.go:155`) return an error when an open table
under the prefix holds `*T` and the writer holds `T`, or the reverse. Other types share
a prefix on purpose, such as `Status[json.RawMessage]`
(`core/pkg/service/status/versions/v2/migrate.go:77`) under the `Status[any]` table
(`core/pkg/service/status/service.go:89`), and keep today's behavior. Specs cover both
cases. Phase 7 then switches every table and every Core caller in one PR, so no release
holds both forms. A hand-written JSON decode into `var e E` now gives a nil entry for
`null`. The task config `Service` takes the record type `T` and its pointer `E`, and
decodes into a new `T`, so `null` still gives the zero config.
`signals.UnmarshalEntryKey` (`core/pkg/service/signals/records.go`) returns a validation
error for `null`, with a spec.

### 3.5 Oracle

Every generic Gorp use in generated code is in the 60 `retrieve.gen.go` files of the
`query` plugin (`oracle/plugin/go/query/query.go:1283` and the rest of its templates,
the reference callbacks at `:1823`, and `ref_walk.go:1232`). The plugin writes pointer
type arguments and `gorp.BindValues`. The generated `Match` keeps
`func(ctx, r, e *Label)`, so `where.gen.go` does not change. The `entry`, `filter`,
`imex`, and `marshal` plugins name no Gorp generic type.

### 3.6 End state

Phase 7 also passes `E` to the callbacks that take `*E` today (filters, index and
reference functions, `Iterator.Value`): about 240 sites, so no caller writes `**T` and
each filter call loses one dereference. It also makes `Create.Entry` take `E` (112 sites
in 79 Core files), and `Entries` holds a single entry by value, so a caller writes
`Entry(l)`. It makes `OpenTable`, `WrapReader`, and `WrapWriter` panic on a value `E`, a
programming fault, so no new table brings the per-type copy back. Gorp has no outside
callers, so Phase 7 keeps no compatibility layer.

## 4 Performance

### 4.0 Benchmarks

Phase 1 adds these before any change, with the Orc codec, small (about 40 B) and large
(about 1 kB) entries:

- **Gorp**: retrieve by 1 key, by 100 and 10,000 keys, scan of 100 and 10,000, filter
  scan that keeps 10 %, lookup and sorted index reads, ordered read with a limit, count,
  exists, create, update, and delete of 1 and 1,000, a 10,000-entry migration, and
  `OpenTable` that loads the indexes of a 100,000-entry table.
- **Generated retrieve**: `Entries(*[]Label)` and `Entry(*Label)` through a generated
  wrapper, by keys and by filter.
- **Core**: channel reads by 1,000 and 10,000 keys, the path that opens a writer and an
  iterator (`core/pkg/service/framer/writer/service.go:121`,
  `core/pkg/service/framer/iterator/service.go:381`); the existing channel search,
  retrieve-by-path, match-indexes, and writer benchmarks (`core/pkg/service/channel`);
  `core/pkg/api/channel` uses, path, and delete; resource reads of dependents and uses
  (`core/pkg/service/resource/resource.go:62`, `:79`); and the access check that each
  request runs, which reads the subject's policies
  (`core/pkg/service/access/rbac/service.go:316`).
- **Build**: Core `go build -race` and `go test -race -run XXX` time from a clean cache.

### 4.1 Gate

Each phase runs `main` and the branch in the same CI job, interleaved, with `-count 10`,
and compares them with `benchstat`. The rule is no regression:

- **Allocations**: a change fails when it is significant (`p < 0.05`) and more than 0.5
  %. Go scheduling moves counts by a few allocations on rows of thousands.
- **Time and bytes**: a change fails when it is significant (`p < 0.05`) and also passes
  a real-size floor: 2 % and 20 ns per operation for time, 2 % and 16 B for bytes.
- **Rerun**: a flagged benchmark runs again in a new job, and fails the gate only when
  it regresses again. About 100 benchmarks times 3 measures at `p < 0.05` would
  otherwise fail about 15 times per run by chance.

Each PR body gives the deltas as real sizes, not only percents. Coverage flags do not
change.

### 4.2 Expected gains

| Gain                                                     | Expected                                          | Phase |
| -------------------------------------------------------- | ------------------------------------------------- | ----- |
| One shared copy of Gorp code per key shape               | 13 to 17 CPU minutes per `-race` Core test build  | 7     |
| Value binds decode into the caller's elements            | one entry copy less per read entry                | 4, 7  |
| A one-key read decodes into the caller's variable        | one allocation less per one-key read              | 4, 7  |
| No boxing in the writer                                  | one allocation less per entry in a batch write    | 4, 7  |
| No slice for a single write                              | one allocation less per single write, as measured | 4     |
| No slice for count and exists by keys, with no validator | one allocation less per call                      | 4     |
| Update edits in place                                    | two entry copies less per update                  | 7     |

The prototype already shows the batch write gain: create of 100 is level in allocations,
although its pointer benchmark allocates its 100 entries itself. Phase 8 gives no
runtime gain: shared code calls through a dictionary, so the 10,000-entry migration and
`OpenTable` benchmarks hold it to no regression.

## 5 Stored keys

1. Phase 2 pins value names on `main`: the `marshal` test generator
   (`oracle/plugin/go/marshal/test_gen.go`) writes, into each version's
   `codec_gen_test.go`, a spec that `types.Name[T]` is the stored name in the schema.
   Old versions are pinned too, since migrations read them. Hand specs cover
   `core/pkg/service/task/config/config.go:328` (one table per task config type) and
   `core/pkg/service/secret/grant/service.go:93`. A signals spec pins `sy_<name>_set`
   and `sy_<name>_delete`.
2. Phase 3 adds `types.Name[*T]` to each pin, and a Gorp spec: for a plain type, a
   `CustomTypeName` type, and a type with no name, both forms write equal keys under the
   same namespace and table name, and a nil `*T` does not panic.
3. Phase 7 lists all 54 `OpenTable` sites below, which open 97 tables. Paths are under
   `core/pkg/service`. A pin is the `codec_gen_test.go` of the package unless a file is
   named. The task config site (`task/config/config.go:334`) opens 44 tables, one per
   task type, each named `<type>_config`: `task/config/config_test.go` pins the name,
   and the generated spec of each config type pins its prefix. Phase 7 adds the missing
   pin of `calculation` and the `*T` pin of `labjack_device`.

| Site                               | Entry                      | Pin                                           |
| ---------------------------------- | -------------------------- | --------------------------------------------- |
| `sift/environment/service.go:112`  | `*environment.Environment` | `sift/environment/versions/v0`                |
| `ranger/service.go:95`             | `*ranger.Range`            | `ranger/versions/v5`                          |
| `ranger/kv/service.go:75`          | `*kv.Pair`                 | `ranger/kv/versions/v0`                       |
| `websocket/server/service.go:103`  | `*server.Server`           | `websocket/server/versions/v0`                |
| `can/bus/service.go:89`            | `*bus.Bus`                 | `can/bus/versions/v0`                         |
| `schematic/service.go:132`         | `*schematic.Schematic`     | `schematic/versions/v14`                      |
| `schematic/symbol/service.go:117`  | `*symbol.Symbol`           | `schematic/symbol/versions/v5`                |
| `ni/chassis/service.go:97`         | `*chassis.Chassis`         | `ni/chassis/versions/v1`                      |
| `ni/device/service.go:104`         | `*device.Device`           | `ni/device/versions/v2`                       |
| `panel/service.go:81`              | `*panel.Panel`             | `panel/versions/v6`                           |
| `access/rbac/role/service.go:77`   | `*role.Role`               | `access/rbac/role/versions/v0`                |
| `access/rbac/policy/service.go:83` | `*policy.Policy`           | `access/rbac/policy/versions/v2`              |
| `certificate/service.go:163`       | `*certificate.Certificate` | `certificate/versions/v1`                     |
| `udp/socket/service.go:89`         | `*socket.Socket`           | `udp/socket/versions/v0`                      |
| `auth/password/service.go:96`      | `*password.Password`       | `auth/password/versions/v0`                   |
| `auth/service.go:144`              | `*auth.Session`            | `auth/versions/v3`                            |
| `auth/oidc/service.go:244`         | `*oidc.Link`               | `auth/oidc/versions/v0`                       |
| `auth/oidc/invite/service.go:84`   | `*invite.Invite`           | `auth/oidc/invite/versions/v0`                |
| `group/service.go:118`             | `*group.Group`             | `group/versions/v1`                           |
| `opcua/server/service.go:102`      | `*server.Server`           | `opcua/server/versions/v0`                    |
| `auth/apikey/service.go:90`        | `*apikey.APIKey`           | `auth/apikey/versions/v1`                     |
| `color/service.go:83`              | `*color.Named`             | `color/versions/v0`                           |
| `enumeration/service.go:77`        | `*enumeration.Enumeration` | `enumeration/versions/v0`                     |
| `ethercat/slave/service.go:92`     | `*slave.Slave`             | `ethercat/slave/versions/v0`                  |
| `ethercat/master/service.go:92`    | `*master.Master`           | `ethercat/master/versions/v0`                 |
| `label/service.go:82`              | `*label.Label`             | `label/versions/v2`                           |
| `legacy/device/service.go:111`     | `*device.Device`           | `legacy/device/versions/v2`                   |
| `user/service.go:89`               | `*user.User`               | `user/versions/v1`                            |
| `status/service.go:87`             | `*status.Status[any]`      | `status/versions/v2 (as `Status[string]`)`    |
| `project/service.go:77`            | `*project.Project`         | `project/versions/v3`                         |
| `icd/service.go:100`               | `*icd.ICD`                 | `icd/versions/v1`                             |
| `channel/service.go:206`           | `*channel.PendingDrop`     | `channel/versions/v2`                         |
| `channel/service.go:252`           | `*channel.Channel`         | `channel/versions/v2/channel_test.go`         |
| `calculation/service.go:151`       | `*calculation.Calculation` | `calculation/versions/v0/calculation_test.go` |
| `tcp/server/service.go:89`         | `*server.Server`           | `tcp/server/versions/v0`                      |
| `channel/tombstone.go:89`          | `*channel.Tombstone`       | `channel/versions/v2`                         |
| `table/service.go:101`             | `*table.Table`             | `table/versions/v7`                           |
| `kafka/cluster/service.go:112`     | `*cluster.Cluster`         | `kafka/cluster/versions/v0`                   |
| `lineplot/service.go:116`          | `*lineplot.LinePlot`       | `lineplot/versions/v11`                       |
| `http/server/service.go:104`       | `*server.Server`           | `http/server/versions/v0`                     |
| `view/service.go:76`               | `*view.View`               | `view/versions/v3`                            |
| `task/service.go:170`              | `*task.Task`               | `task/versions/v4`                            |
| `labjack/device/service.go:91`     | `*device.Device`           | `labjack/device/versions/v0/device_test.go`   |
| `secret/service.go:129`            | `*secret.Secret`           | `secret/versions/v1`                          |
| `secret/grant/service.go:93`       | `*grant.Grant`             | `secret/grant/versions/v1`                    |
| `rack/service.go:150`              | `*rack.Rack`               | `rack/versions/v3`                            |
| `log/service.go:100`               | `*log.Log`                 | `log/versions/v6`                             |
| `arc/table.go:106`                 | `*arc.Arc`                 | `arc/versions/v5`                             |
| `arc/table.go:131`                 | `*drift.Record`            | `arc/drift/versions/v1`                       |
| `modbus/server/service.go:91`      | `*server.Server`           | `modbus/server/versions/v0`                   |
| `mqtt/broker/service.go:112`       | `*broker.Broker`           | `mqtt/broker/versions/v0`                     |
| `arc/directory/table.go:75`        | `*directory.Directory`     | `arc/directory/versions/v0`                   |
| `serial/port/service.go:89`        | `*port.Port`               | `serial/port/versions/v0`                     |

No stored key, codec, or channel name changes, so each stable release upgrades to the
next with no migration.

## 6 Implementation phases

Phase 7 is one PR: the regenerated code, every hand-written Gorp use in the Core, specs
included, the callback API of §3.6, and the check that rejects value entries. The user
chose one PR so that no commit on `main` holds both forms (§7.3), and put the callback
API and the check in it (§7.8). Phases 2 and 6 can start at once. Phase 8 goes before
Phase 7, because the check panics on the value readers and writers that
`migrate.NewEntry` opens on `main`.

| Phase | Scope                                                                                               | Touches                                                                                                                                            | Depends on |
| ----- | --------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Add Gorp and Core benchmarks and record a baseline                                                  | `gorp`, `core/pkg/service/channel`, `core/pkg/service/framer`, `core/pkg/api/channel`, `core/pkg/service/resource`, `core/pkg/service/access/rbac` | -          |
| 2     | Pin the stored name of each table in a spec                                                         | `oracle/plugin/go/marshal`, `core/pkg/service`                                                                                                     | -          |
| 3     | Read and write pointer entries in Gorp                                                              | `gorp`, `x/go/types`, `oracle/plugin/go/marshal`, `core/pkg/service`                                                                               | 1, 2       |
| 4     | Decode Gorp reads into the caller's values                                                          | `gorp`                                                                                                                                             | 3          |
| 5     | Write pointer entries from the query plugin behind a flag                                           | `oracle/plugin/go/query`                                                                                                                           | 4          |
| 6     | Use pointer entries in the Gorp specs                                                               | `gorp`                                                                                                                                             | 3          |
| 7     | Switch the Core to pointer entries, pass entries to Gorp callbacks as `E`, and reject value entries | `gorp`, `oracle/plugin/go/query`, `core`                                                                                                           | 5, 6, 8    |
| 8     | Share the code of typed migrations                                                                  | `gorp/migrate`                                                                                                                                     | 3          |
| 9     | In Phase 7 (§7.8)                                                                                   | -                                                                                                                                                  | -          |
| 10    | In Phase 7 (§7.8)                                                                                   | -                                                                                                                                                  | -          |

## 7 Resolved decisions

1. **Plain pointer `E` over a pointer constraint**: §3.0. The constraint form keeps one
   copy per struct type and adds a type argument at each use.
2. **Value service APIs** (user decision): `Entries(*[]Label)` stays. Pointer service
   APIs would touch 556 bind sites for no compile gain, since the wrappers are not
   generic. Decoding in place (§3.2) avoids the copy and the `[]*T` that a copying
   wrapper pays: 24.6 kB more per 1,000 small entries in the prototype.
3. **One switch PR** (user decision): per-package switches would leave both forms on
   `main` between PRs, and a writer of one form would miss the indexes of the other.
4. **Pointer-only Gorp** (user decision): Phase 6 and the callback API of Phase 7 cost
   about 2,100 mechanical lines (1,560 Gorp spec uses in Phase 6, about 240 callback
   sites and 112 `Create.Entry` sites in Phase 7). They remove `**T` from the API and
   keep new tables from compiling their own copy.
5. **Value-facing Gorp over a pointer core rejected**: Go cannot reach the methods of
   `*E` from a type parameter `E` without a second type argument.
6. **Names fixed in `types.Name`, not in Gorp**: the signal channel names come from it.
7. **Refuse mixed forms, not match them**: matching both forms in `openTables` would
   keep a second path alive for a state that §3.4 never lets `main` reach.
8. **Callbacks and the check in the switch PR** (user decision): the callback API of
   §3.6 was Phase 9 and the check was Phase 10. With the switch alone, about 1,100 lines
   of Core callbacks and `Create.Entry` calls would change to `**T` and `(*e).X`, and
   Phase 9 would change them back. With the callback API in the same PR, those lines do
   not change. The check needs Phase 8 first: each table's own migrations run in
   `OpenTable` before it registers its indexes, so Phase 8 alone meets no open table of
   the other form.
