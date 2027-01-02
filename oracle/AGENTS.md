Go development rules for this module: @../docs/agents/toolchains/go.md

# Oracle

Schema-driven code generator. `.oracle` schemas in `/schemas/{synnax,arc,x}/` define
types once; plugins (`oracle/plugin/`: go, ts, py, cpp, pb, enum, domain, primitives,
framework) generate bindings for every language.

## Sync workflow

Claude runs `oracle sync` itself. Before every sync, install the latest CLI first:

```bash
bash oracle/install.sh --cli-only --no-path && oracle sync
```

`./oracle/install.sh` is the ONLY blessed way to install Oracle — never `go install`,
`go build`, or a hand-copied binary. It installs one global binary at
`~/.local/bin/oracle`; always reinstall from the same worktree you sync in, every time,
or generator logic and schemas disagree.

- Never sync on `main` — sync writes generated files repo-wide. Sync only on the branch
  owning the schema changes.
- CI pins buf 1.76.0 and `buf.gen.yaml` pins its plugins. Use the same buf locally.
- `oracle check` verifies generated files match schemas — read-only, safe anywhere.
- Confirm with the user before `oracle migrate` (version-affecting: scaffolds the next
  version file).

## Versioning rules (RFC 0053)

- **Version files are hand-owned and hold the version story.**
  `schemas/<domain>/versions/<resource>/vN.oracle` enumerates the resource's complete
  persisted namespace at N: full declarations for shapes that changed at N, alias lines
  (`Key = v0.Key`, pointing at the defining version) for the rest. Absence means the
  type was removed at N. The versions directory is the sole version authority: there is
  no `@go version` tag; the current version is the highest vN file, and membership in it
  marks a type persisted. Version-owned content: fields, optionality, docs, `@key`,
  `@resource type` (stored ontology keys hold it), and the `@go` persistence set
  (`marshal` incl. field-level `omit`, `wire`, `json`, `hand`, `migrate`, `imex`,
  `entry`). Codecs are explicit: a struct or union gets one iff its declaration carries
  `@go marshal`; references never pull a codec in. `@go marshal hand` marks hand-written
  codec methods: nothing generates, references stay valid. Generation fails when a
  codec's persisted graph reaches a struct or union carrying neither form.
- **A full declaration can be a patch on an earlier version.** `X struct extends vK.X`
  (or a union of the same name) copies vK's declaration, resolved in vN's scope, then
  applies its body: an entry of the same name merges in place, `-name` removes one (a
  field, or a union's variant), and a new entry follows the nearest restated parent
  entry above it (a bare `name` restates a field), or ends the list. A variant omit is
  valid only in such a patch. An `extends` of another name is a plain mixin.
- **The live file is a generated projection, then an annotation surface.** Sync writes
  each versioned resource's live schema by merging chain resolution (version-owned
  content) with the live file's own annotations (outputs, `@ts`/`@py`/`@cpp` bindings,
  `@validate`, `@index`, `@pb`, wire-only types like `APIChannel`, and `action`
  declarations — actions are wire mutations, not persisted content, so the analyzer
  rejects them in version files). Edit shapes in version files; edit live-only concerns
  in the live file. A `@validate` that a version file states on a declaration, a field,
  or an inline union variant field is that member's rule in every language, and so is
  one a patch (`X struct extends vK.X`) carries from vK. A rule copied from another type
  through `extends` is not. Oracle applies these rules when it loads the schemas, so
  write each once, in the version file. A live `@validate` on that member is an error. A
  hand edit to version-owned live content is overwritten by the next sync, and the
  `versions` gate errors on the drift naming the version files as authority. A `@doc` or
  `@resource type` on a kept declaration that the chain lacks fails sync and check, and
  the error names the version file to move it to.
- **A resource is versioned iff its data is Gorp-persisted.** Never version derived
  artifacts. A resource that stops being persisted ENDS its chain with a tombstone: an
  empty v(N+1).oracle (header and a comment only) records that everything was removed at
  N+1. An ended chain keeps every earlier version frozen (packages, codecs, fixture
  tests keep regenerating), has no current version, and its live file goes back to being
  hand-owned — sync no longer projects it. To delete the live file, put its `@go output`
  line in the tombstone, which then names the frozen packages' Go root. Delete the
  outputs that the live file generated too: `oracle check` fails until you do, on each
  file with an Oracle header that no schema generates. Delete it only when no schema
  imports it: an import of a deleted live file fails analysis. Nothing current may hold
  a stored reference into an ended chain; `oracle migrate` refuses it; declare members
  in a new version file to revive it. Example: arc `Program` ended at v1 — arc v0
  records embed its v0 bytes, and arc v1+ resolve the live shape at read time.
- **A resource whose stored data the Core deletes is removed whole.** Delete its live
  file, every version file, and its generated outputs (sync leaves them), and add a Core
  migration that deletes its stored entries. Leave an empty `removed` file as the only
  entry of its version directory: the `versions` gate passes a shipped chain only with
  it. Delete the marker once a stable release ships without the chain.
- **A resource whose live file moves to another path is renamed.** Move the live file
  and its version files to the new path, and leave a `renamed` file as the only entry of
  the old version directory. The file holds the new live import path, such as
  `schemas/synnax/metadata`. The `versions` gate then checks each shipped version of the
  old chain against the same version at the new path. Delete the marker once a stable
  release ships the chain at its new path.
- **Version files pin every versioned dependency.** A stored reference (a range's color)
  and a `@go marshal omit` field (a task's status) both import a pinned version file
  (`import "schemas/x/versions/color/v0"`), and the version package resolves them there.
  Only a chainless or ended dependency (arc's Program) imports its live schema. A live
  schema may import only its own resource's versions directory. The `versions` gate
  enforces placement, and fails the current surface on any stored pin lagging its
  dependency chain's current version.
- **Change workflow**: mint a new version only when the change makes the stored bytes on
  disk different from what a shipped release wrote. Every other change, including one to
  a shipped version, edits the current vN file in place: an unshipped version, an
  `@go marshal omit` field, a doc, or a validation rule. Clients check rules in parse,
  so tightening a rule also needs a Core migration that repairs or quarantines the
  stored rows that break it. Tighten a rule only on `main`, never in a patch release:
  clients and the Core then ship it in one minor, and a client on another minor than its
  Core is unsupported. To mint, `oracle migrate <resource>` scaffolds v(N+1).oracle
  (alias lines to definers, omit-transient declarations redeclared, imports carried),
  then convert the changed types to full declarations and run `oracle sync`. A version
  is shipped when the shipped release holds its file: the newest stable Core tag
  (`core/vX.Y.Z`) on the X.Y train of the newest stable tag that HEAD descends from.
- **Removing a stored enum member** is a rule change too: delete it from the current vN
  file in place and declare `@removed <member> "<migration key>"` on the enum, naming
  each Core migration that deletes or rewrites the stored values. No version is minted,
  so no pin goes stale. The `versions` gate passes the shipped file without the member,
  and fails a key that no non-test Core Go file holds as a string literal. A
  `@pb legacy_numbers` string enum also declares `@pb reserved <n>` with the member's
  old position, so later members keep their numbers. The analyzer refuses `@removed` on
  an enum that a union borrows or that an `@go imex` type reaches through a stored
  field: no Core migration rewrites an export file, so mint a new version there. A type
  marked `@go imex schema` passes, because its service reads the older files.
- `oracle check`'s blocking `versions` gate enforces: live-file consistency (on-disk
  live file == merged projection), import placement, stored-pin currency, and delta
  minimality (a redeclaration structurally identical to its resolved predecessor must be
  an alias; enum member sets compare exactly), and rule parity (a type the current
  version aliases from a frozen definer has the same `@validate`, `@default`,
  `@go validate`, `@go fields`, `@go imports`, and `@go to_any` in the live file and the
  definer; each dependency type such a definer reaches through its pins, at its current
  version, has the same `@validate`, `@default`, and `@go validate` in its live file and
  its version file), and shipped versions (each stored type of a version file the
  shipped release holds must still decode the data that release wrote). The shipped
  check fills in each generic type with its type arguments (defaults included) through
  aliases, distinct types, and bases, then compares the filled-in shapes across pins:
  stored field names and order, field types, optionality, `@key`, defaults, and enum and
  union members. A `create` or `now` boundary default does not count, unless it names an
  enum member or union variant of the field's type. A type may move to another file or
  chain or become an alias with the same filled-in shape, and an enum or union may gain
  members. Docs, rules, codec markers, and omit-transient types may change.
- Frozen `versions/vN` Go packages are regenerated, checked outputs of the version
  files. In current and frozen packages alike, a stored reference resolves to the
  dependency version that the declaring version file imports, so a freeze never moves a
  generated import. A frozen package takes its `@validate` rules, `@default` groups,
  `@go validate`, `@go fields`, `@go imports`, and `@go to_any` from its version files
  only, never from the live file. The current package's alias of a frozen type is that
  frozen type, so Go reads an aliased type's rules from its definer, and Oracle gives
  the other languages the same rules. A live-only rule on such a type fails the rule
  parity gate: move it to the definer's version file. Current and frozen packages keep
  the version file's declaration order, declare every member it records even when the
  live file marks it `@go omit`, and resolve every dependency reference at the version
  it pins, never at the root. A version package therefore reaches only declarations its
  version files fix, so it compiles and stands still until a version file changes. A
  mint demotes the current package, so it loses every live-only rule unless a version
  file restates it. A frozen package also reads a pinned dependency type's rules from
  its version file only, so a live-only rule on that type drops the frozen package's
  `Validate` call into it. Move such a rule to the dependency's version file; the rule
  parity gate fails until you do. Hand-written frozen definer files are marked
  `@go hand` in their version file; hand-ness is version-local — an aliased member whose
  definer is an older version still generates in the current package as a backward
  alias. `migrate.gen.go` is a pure function of the two adjacent version files;
  hand-written transforms live in `migrate.go` (renames and cross-resource moves have no
  generated counterpart).
- Omit-transient members — types reachable from a file's `@go marshal` declarations only
  through omitted fields, e.g. task's StatusDetails — track the live shape: they always
  declare fully, may match their predecessor (exempt from the minimality gate), and
  resolve their references at the pinned version. A transient shape change never
  requires a mint, because it does not change the stored bytes.
- `@go imex` (bare marker) on a versioned resource's root struct emits `imex.gen.go`
  files across the versions tree: a `Version imex.Version` constant in every
  `versions/vK` package the Core has exported (from the earliest version file carrying
  the marker up to the current version), plus `Latest` and an `autoDecodeEnvelope`
  ladder in the versions root that lifts server-era envelopes through the per-bump
  `Migrate<Type>` steps. Version files record the marker, so the chain dates the export
  history. Earlier version packages predate Core export and get no constant. The
  envelope version and migration chain are never hand-maintained; hand
  `versions/imex.go` files route `> legacy.LastVersion` envelopes to the ladder and keep
  only frozen Console-era decoding, which builds the first exported shape and enters the
  ladder through the generated `liftFirst`, so a version bump never edits it.
  `@go imex hand` emits the same files but no `Export` or `Lift`. Use it when the file
  is more than the encoded record: it carries other records, such as the enumerations
  that an ICD links, or the record changes first, as a graph Arc sets a channel key on
  each channel input. The service writes both by hand. `@go imex prepare` emits an
  `Export` that calls `prepareExport` of the service on the record before it encodes it.
  `@go imex body` marks a type another resource exports, such as a task config inside a
  task file: no `Export` or `Lift`, several types may share a package, and each gets an
  exported `<Type>Ladder` (`imex.Ladder`) over body blobs. A version that redeclares a
  marked type must declare its exported `Migrate<Type>` step. `@go imex schema` emits no
  Go: the service writes all the code of the file by hand, `Latest` and `Definition`
  included. Use it for a type that reaches an enum with `@removed`. The versions root
  also gets `Links`, or the `Links` of the ladder: the path and the resource type of
  each `@ref` field that the file keeps, so a tree import reads a path there. A field
  that only some variants of a union link also gets those variants. The `Links` of a
  resource leave out its top-level places, such as its group, because its file does. A
  ladder keeps its places.
- Each `@go imex` mark also puts the type, and each type that it holds, in the one JSON
  Schema document of the files (`oracle/plugin/jsonschema`), which editors use. A rule
  or a doc of a field shows there. When Go writes the JSON of a type by hand, add its
  form to `handForms` in that plugin.
- `@go entry` on a struct or union in a version file emits `entry.gen.go` in every
  `versions/vN` package that declares the type: `GorpKey` from its `@key` field, own or
  inherited (a union reads its shared base), and `ResourceID` when it has
  `@resource type`. `@go entry "name"` also emits `CustomTypeName`, which sets the Gorp
  key prefix, so the name is storage: change it only with a Core migration that moves
  the stored rows and the table's migration record. A computed or composite key stays
  hand-written.

## Field optionality

Five states. Pick by asking whether the field always means something, and when it does
not, whether the schema itself can tell.

- **`X = value`**: always meaningful, and absence is harmless, because absence and the
  default were always the same value. Most fields.
- **`X`** (bare, no `?`, no default): always meaningful, but no value is a safe guess.
  Required everywhere: TS parse fails, C++ raises "this field is required", and Python
  raises. Use for values only the author knows, such as a timestamp encoding.
- **Union variants**: the field applies only in some cases, and the deciding fact is in
  the same message. Split the type so the field exists only where it applies, then apply
  the two rules above inside each variant. Restructuring beats a validation rule. A new
  client forgets a rule, but cannot forget a shape.
- **`X?`**: the field applies only in some cases, and the deciding fact is outside the
  message, such as a channel data type. No schema can settle it, so absence is the
  honest encoding. On the wire, an absent field is left out of the JSON, never sent as
  `null`.
- **`X = default`, the default means "not applicable"**: as `X?`, but no valid value can
  equal the default or the type's zero value (`0`, `""`, or an enum member that this
  field never holds). Go fills a default only over the zero value. A sample rate is
  never `0` Hz, so `0` can mean "not supported". A client that leaves the field out
  sends "not applicable", so use this only where that guess is harmless. The doc comment
  says what the default means.

Outside that case, never fake absence with a value. No `none` enum member, no `""`
meaning "not applicable" where `""` is a real value, no `-1` meaning "inherit" (that is
a behavior, not "not applicable"). A sentinel claims the question was answered when it
was not, and it makes the "did you forget" check impossible to write. Never add a value
to a type so that it can mean absence.

A key that can be absent, such as a draft task's rack, is `X?`, with a rule on the field
(not on the key type) that refuses the zero of the key type: `@validate min 1` on a
number key, `@validate min_length 1` on a string key, and `@validate non_nil` on a UUID
key. The rule refuses a zero key from an old client loudly. Go, Zod, and Pydantic check
`non_nil` on an `X?` UUID when it is present; `required` checks nothing there, so the
analyzer rejects it, and it rejects `non_nil` on a type. `min` is a number rule: on a
string or UUID key, no language checks it and the analyzer does not reject it. Never
give a new `@ref` key a zero default (`= 0`, `= ""`) to mean "no target". Clear an
optional key with a patch remove, never with a write of `0`. Old fields with a zero
default keep it until they move to `X?`. A key where `0` asks the Core to assign one,
such as a new channel's key, is not absence and keeps its zero. A `detach` reference
needs `X?`, an array, or (on an old field only) a zero default. A required field in an
array element or a map value also detaches: the detach drops the element or the entry.
When the field is in a union variant and the field that holds the union defaults to an
empty variant (`command Command = none`), the detach resets the union to that default
and keeps the element. An array or map between the union and the field still drops its
own element. An `on_delete inline` reference sits in a union, and its detach replaces
the union: an optional one becomes absent, and a required one takes the default of its
field. With no default, an import that misses the target is refused. The same rules hold
for top-level and nested fields. A nested `map<K, Key>` holds one target per value, and
its detach drops the entry. A walk also reaches through the values of a map of structs.
A walk skips a `@go marshal omit` field, because no stored entry holds it. Drop the
`@ref` of a field that only such a field reaches.

`?` and `= value` are mutually exclusive; the analyzer rejects a field carrying both.

`@py optional` makes a field optional in Python alone. Use it for an `any` field that
must read an absent key as `None`, because the Python JSON codec drops `None` fields.

## Action aliases

`action Set = patch.Set` takes an existing struct as the payload, with the struct's doc.
A body of domains only, `action Set = patch.Set { @doc value "..." }`, gives the action
its own doc in place of the struct's. Generators keep the `SetPayload` name as an alias
(in Go, a defined type that can carry `Handle`). The target must be a struct with no
type parameters, and no two actions of a type may share one.

## Unit literals

A `telem.TimeSpan` default or `@validate` value takes Go-style units: `ns`, `us`, `ms`,
`s`, `m`, `h`, and compounds such as `1m30s`. Write
`staleness_timeout telem.TimeSpan = 30s`, never `= 30000000000`. A `telem.Rate` value
takes `Hz`, `kHz`, or `MHz`: `sample_rate telem.Rate = 1kHz`. Struct and array literals
take no units. The analyzer stores nanoseconds and Hz, so generated code does not
change. It rejects a unit on any other type and a duration that is not whole
nanoseconds.

## Union discriminators

A union's discriminator is a generated `<Union>Type` with one constant per variant. When
a declared enum already names the same set, borrow it:
`Proof union on method Method { ... }`. The discriminator then has the enum's type in
every language, the variant constants are the enum's members, and no `<Union>Type` is
emitted. The enum must be a string enum whose values are exactly the variant names; the
analyzer rejects a variant without a member and a member without a variant.

## Integer enums

An integer enum's underlying type is the smallest one that holds all its values:
unsigned, or signed when a value is negative (`std::uint32_t` and `uint32` for baud
rates up to 230400). A field may default to any member. When a member has the value 0,
the default must be that member, because 0 is also the type's zero value.

## Enum subsets

`Kept enum of Base { ... }` narrows the enum `Base` to the members its body names.
Members are bare names and take their values from `Base`. A member's own `@doc` replaces
the one from `Base`. Every language generates `Kept` as a plain enum: a Go type with
constants and `IsValid`, a Zod `enum`, a Python `Literal`, and C++ constants. Zod
parsing, Pydantic, and Go validation reject a value outside the subset, and a new `Base`
member never joins it silently. Use a subset instead of a hand copy of part of a shared
enum. An enum can narrow or extend, never both. `Kept enum of Base omit { ... }` keeps
every member of `Base` except the ones its body names, so a new `Base` member joins it.

## Enums that drop unknown values

`@unknown drop` on a string enum makes every reader of a list of it drop each value that
no member has: Zod, Pydantic, the C++ JSON and protobuf readers, the Go protobuf
translator, the Go stored codec, and a generated migration from a string list. Use it
when a newer writer can add a member that an older reader does not know, such as the
integrations a newer Driver reports to an older Core. Protobuf holds the values as
strings, and the shipped check reads a `string` that becomes such an enum as the same
bytes. The analyzer refuses the enum anywhere but as the element of a `T[]` field or as
the type argument of a filter operator, such as `filter.Contains<Tag>` in a `filter`
type. An operator holds query values, and a reader matches an unknown value against
nothing. It refuses the enum as a union discriminator too. It also refuses `@validate`
rules on such a list, since a reader can drop elements after a writer checked them. The
domain is version-owned, so write it in the version file.

## Union bases

When a union extends one base struct and every variant inherits it, Oracle generates
accessors for the base: `Base()` and `SetBase(b)` on the Go wrapper, and a read-only
`base(const U&)` in the C++ namespace. Never write these by hand. A union with no base,
with two or more bases, or with a variant that drops a base field (`-port`) gets none.

- `Base()` returns the zero base when `Variant` is nil. A nil variant is valid decoded
  input (`null`), and readers such as validators must not crash on it.
- `SetBase` panics when `Variant` is nil. There is no variant to hold the base, and a
  dropped write would lose data with no error.
- C++ has no nil case, because a `std::variant` always holds an alternative.

## Default groups

`@default group "<name>"` on two or more fields makes their defaults fill as a unit: the
generated fill runs only when every member holds its zero value. Use it when a field's
zero is valid on its own but the group's all-zero state is not, such as a `min_val` /
`max_val` pair, where an all-zero range means "unset" but a `max_val` of 0 is a real
bound the fill must not overwrite.

Grouping only changes Go. TypeScript, Python, and C++ fill from key presence at decode
and never overwrite a value the caller sent.

## Cross-field rules

`@<lang> validate lt <field> ["message"]` on a number field, for `go`, `ts`, `py`, or
`cpp`, requires it to be less than another required number field of the same type in its
struct, such as a `min_val` below a `max_val`. Each language checks only the rules
tagged for it: Go in `Validate`, Zod with a `.refine`, Pydantic with a model validator,
and C++ in `parse`. Tag a language only when its clients may refuse a stored value that
breaks the rule. The analyzer rejects it on a type, in a struct with a type parameter
that has no default, and on fields it cannot compare.

`@validate max_samples_per_read <max> <sample rate> <stream rate> <items> [if|unless <flag>]`
on a struct bounds the samples in one read of a read task config. One read holds
floor(sample rate / stream rate) samples of each counted item of the `T[]` field
`items`, and of one item when none counts. The total must be at most `max`. `if <flag>`
counts an item whose bool field `flag` is true, and `unless <flag>` one whose `flag` is
false. With no flag, every item counts. The rule holds no bound while the stream rate is
not positive, and its error is on the sample rate field. Go, Zod, Pydantic, and C++
check it. The analyzer requires two required number fields, a required `T[]` field, and,
when a flag is named, a required bool field of that name in each struct item or in each
variant of a union item.

`@validate lte <field>` on a float field bounds it by another required float field of
the same type in its struct, such as a stream rate by its sample rate. Both fields need
a default. A decode never fails on the rule, so a stored value that breaks it still
opens. When only one of the two fields is present and the default of the other breaks
the rule, the default takes the value that is present. A number that is present never
changes. Every struct that extends the struct takes the rule, with its own defaults. A
separate generated check refuses the pair on a save: `ValidateSave` in Go,
`validate_save` in Python and C++, and `validate<Struct><Field>` in TypeScript, a check
to add to the schema. Zod cannot omit fields from a schema with a check, so a child that
overrides a field of such a parent uses `.safeExtend`.

`@validate pattern "<regex>" ["message"]` on a string field requires it to match, and an
optional field only when present. Go, Zod, Pydantic, and C++ check it, and Zod with the
`u` flag. The analyzer allows only syntax that RE2, JavaScript in `u` mode, the Rust
`regex` crate, and C++ ECMAScript read the same way: ASCII literals, classes, `(?:...)`
and other groups, `|`, `^`, `$`, greedy or lazy `*`, `+`, `?`, `{n}`, `{n,}`, and
`{n,m}` after an item, escapes of `\^$.|?*+()[]{}/` and `\t\n\r\f\v`, and `\-` in a
class. It refuses `.`, a negated class, non-ASCII text, other escapes such as `\d`,
`\s`, `\b`, `\x`, and `\-` outside a class, other `(?` groups, `[` in a class, `&&`,
`--`, and `~~` in a class, a lone `]`, `{`, or `}`, and a repeat after an anchor. Write
`[0-9]`, `[A-Za-z0-9_]`, `[.]`, and explicit whitespace sets. Use it for a format that
every client must refuse, such as a host.

`@go validate pattern`, `@ts validate pattern`, and `@py validate pattern` are the same
rule for one language, so other clients still read a stored value that breaks it. Use
one for a format that a portable regex cannot state, such as a JSON Pointer or a
username without invisible characters. A `@go` pattern is any regex Go compiles. A `@ts`
or `@py` pattern also takes non-ASCII text, a negated class, and `\p{X}` or `\P{X}` for
a general category other than `C`, `Cn`, and `Cs`. It refuses a `-` after `\p{X}` in a
class unless the `-` ends the class. Write a code point as an Oracle string escape
(`"\u200C"`), which gives the literal character. On an alias or a distinct string type,
such as `payload.Pointer`, a pattern applies to every field of that type. One field can
set a pattern for each language. The analyzer rejects a field or type with both a
portable and a language pattern, and a language pattern on a field or type whose type
already sets one for that language, or a `@ts` pattern on a value whose TypeScript
schema is hand-written.

`{Name}` in a pattern stands for the pattern of the type `Name` in the same file,
without its outer `^` and `$`, as a `(?:...)` group. Write a regex once on a type, such
as `net.IP`, and reference it from others. The analyzer expands it, so every generator
emits the full regex. It rejects a name that the file does not declare, a type with no
pattern or with one that is not a single `^...$` match, and a cycle. Escapes such as
`\p{Greek}` and character classes are not references.

## List rules

`@validate min_length <n>` on a `T[]` field requires at least `n` items, so an absent
list fails and the analyzer refuses a default. `@validate increasing` on a number list,
or `@validate increasing <field>` on a struct list with a required number field,
requires each item to be greater than the item before it. Go, Zod, Pydantic, and C++
check both.

## Contextual validation

A rule that needs facts outside the config, such as the data type of a referenced
channel, belongs in the Core service, on the write path only.

- The Core is the one layer every client passes through, so Python and TypeScript
  inherit the rule without writing any validation of their own.
- Never check a contextual rule on read. Its facts, such as a channel's data type, drift
  after the write.
- The Driver keeps its own check as a second line, because channels drift between config
  time and deploy.
- The Console duplicates a rule only for better messages, never as the guarantee.

## Tag minimization

Prefer the tagging that minimizes total tag count. When only a few types in a file need
a domain (@pb on control.Subject), tag those types and omit the file-level declaration;
when most types need it, declare it file-level and omit the exceptions.

## Omit vs hand

- `@<lang> omit`: the type does not exist in that language. References to it from
  generating types are analyzer errors; a language output whose types are all omitted is
  an analyzer error (remove the output). One exception: a live `@go omit` on a member
  that a version file records only keeps it out of the root package. Its `versions/vN`
  package still declares it.
- `@<lang> hand`: the type exists, hand-written at the declared output path. No
  declaration is generated, but references resolve to it, pb translators generate
  against it, and it anchors the language output.
- Field-level `@<lang> omit` (ts, py, cpp, pb): the field does not exist in that
  language's type, codecs, translators, or action payloads. An override inherits its
  parent field's omit and cannot add one; a pb message reserves the omitted number.
  Never on a `@key` field, never in a language the type does not generate, and never in
  every language the type generates.
- Go has no field-level omit. `@go marshal omit` keeps a field out of the codec;
  `@go wire omit` keeps it out of JSON and msgpack (`json:"-" msgpack:"-"`), so the API
  can return a stored record without a secret. `@go imex omit` keeps a field in the
  Core: an exported file leaves it out, at any depth of the exported type. Use it for a
  field that the Driver or the Core writes, and for a link to a record that no file
  holds, such as a range. It has an effect only in a type with a bare or `body`
  `@go imex`, and in the types that such a type holds. All three are version-owned.

## Secrets

`@sensitive` on a field keeps its value out of errors and logs. TypeScript wraps the
schema of the field in `zod.sensitive`. Python leaves the field out of the repr and
gives `SensitiveModel` as the base to each model that contains the field at any depth.
Go and C++ do not read the mark. A child field drops it with `-@sensitive`.

## Protobuf field numbers

A message numbers its fields by position. To change a field's wire type, give it a new
number with `@pb number N` and reserve the old one with `@pb reserved N` on the struct
or inline union variant, so old and new readers skip each other's field. One
`@pb reserved` line lists every reserved number. A number two fields share, or a field
on a reserved number, fails generation.

An enum starts with `<ENUM>_UNSPECIFIED = 0`, so an unset field fails to decode, and
numbers its members from 1. An enum whose first member is `unspecified` keeps that
member as 0, so an unset field decodes as that member. `@pb legacy_numbers` keeps the
numbers a stable release shipped instead. Use it only for an enum that must cross a
minor-version boundary: the Driver's version-mismatch status carries the status
`Variant` and the resource `Type`.

## Path actions

`@patch` marks a field of a document (a struct with `action Set = patch.Set`) that path
actions may edit. A path to any other field fails, so a Core-owned field such as `key`
gets no tag. Go generates a `Patch` method for the document and for every struct that a
`@patch` field reaches, in the version package that declares the struct. A struct with a
type parameter that has no default fails generation there.

A struct that Go does not write to JSON as its fields, such as `color.Color`, declares
`@go json hand` and gets no `Patch` method. Only a whole set changes it, and that set
runs the decoder. Leave the tag off a struct that Go writes as its fields, such as
`border.Radius`, even when its decoder takes short forms: the client's diff sends a path
to each field that differs, and the Core would refuse it.

A path names an entry of a list of strings, UUIDs, or string enums by its value, so an
insert or remove of one value keeps a concurrent edit of another value.

`@patch` on a field of a list entry, such as `Node.config`, limits the paths into that
entry to its `@patch` fields. A path that ends at the list or at one entry then fails,
so only a declared action adds, removes, or replaces an entry. A struct with `@patch`
fields that a document reaches outside a list fails generation.

## Constants

`Units const Unit[] = [{ symbol = "psi", ... }, ...]` declares a list of values that
every language shares, such as the units and their factors. Use it for a table that more
than one language reads, instead of a copy in each language or a generator of its own.
Go gets a function, `func Units() []Unit`, that returns a new list on each call, so no
caller can change another caller's list. TypeScript gets `UNITS`, a read-only array. C++
gets a function, `const std::vector<Unit> &units()`, that builds the list on the first
call. Each goes in `constants.gen.*` next to the types.

- The value is a list of any length. It holds text, numbers, booleans, members of a
  string enum, or structs of these and lists of these. The types are in the same file as
  the constant. The analyzer refuses every other type, a struct with `extends`, and an
  optional field.
- The analyzer checks each value against its type. A struct value names every required
  field, and Oracle writes the default of each field it leaves out.
- Python has no generator. In a file with a `@py` output, put `@py omit` on the
  constant.
- A constant is not stored, so it goes in a live schema, never in a version file.
- A float is written so that it reads back exactly. A spec SHOULD check the values
  against a source other than the constant.

## Filters and sorted indexes

A typed line of a `filter` calls `Match<Line>` in the Go package of its target, with the
line's value. A typed line of an operator type (`builtin filter.Bool`) reads as a bare
line in every client, and Go calls `Match<Line>` once per value of the operator.
`@go match <Func>` on a typed line calls an existing matcher instead, such as
`nested bool { @go match MatchHasParent }`. A bare line cannot carry it.

`@request <name> "<doc>"` on a filter adds a retrieve option to its request: a bool that
is false by default, with doc as its doc comment. `@request <name> <Type> "<doc>"` adds
an optional field of that type instead, such as a key.

`@search secondary` on a field puts its text in a second text function: a match in it
ranks below the same match in the other `@search` fields, and an empty value indexes
nothing. A type needs one `@search` field that is not secondary.

`@search` can go on a field below the top-level fields, through struct fields, optional
structs, and arrays of structs, such as `Message.name` in `ICD.messages`. Its text joins
the text of the entry. The type still needs a top-level `@search` field, because only
that gives the retrieve request a search term. A `@search` field below a map, a union,
or a recursive type fails generation.

`@index sorted` with several values on a struct field declares one sorted index per
sub-field: `@index sorted start end` on `time_range` gives `OrderByTimeRangeStart` and
`OrderByTimeRangeEnd`. Hand-written matchers filter each index by a range of values with
`SortedIndex.FilterRange`.

`@index sorted` on a string enum field lists every member in order, because the
declaration order of an enum is not a sort order. `@index then name` is then required:
it names the `@index sorted` text field that orders records with the same member. A
status `variant` gives `OrderByVariant`, and its cursor holds the variant and the name.

`@index fallback handle` beside `@index sorted` on a text field orders a record whose
own text is empty by the text of the named field, which people see in its place. A
channel with no name sorts by its handle. The cursor holds the text that sorted.

`@index sibling` on a record's `name`, a `string` or an alias of it, makes the name
unique at the record's place. The values name the fields that hold the place:
`@index sibling group project` is the group, or the project with no group,
`@index sibling project` is the project, and a mark with no value is the whole Core. The
name of a global record is also taken in each project. `@index exempt <field>` beside it
leaves out each record whose `field` is set, such as the drafts of panels, and
`@index exempt <field> "<value>"` each record whose string `field` has the value. One
mark can name several fields. `@index space "<name>"` beside it shares the names with
every type that has the same space: the device types share `"device"`, so an NI device
and an OPC UA server in one project cannot have one name. Go gets an index and a `named`
method that returns a `group.NamedTable`: the writer of the service creates records
through it, and its service adds `NumberDuplicateNames` to the list in
`core/pkg/service/layer.go`.

The same marks on a record's required `handle` keep its handle unique, apart from its
name: each field has its own place, exemptions, and space. Go gets a second index and a
`handled` method that returns a `group.HandledTable`. The writer calls its `Take` before
`Validate`, which makes a handle from the name when a create has none, and the service
adds `FillHandles` to the handle migration in `core/pkg/service/layer.go`.

## Owners of records

`@ref owner` on a record's `project` field, or on the field that names the record it
belongs to, such as `Calculation.output`, says that the target owns the record. Gorp
follows owners up to a record that has none, and refuses a `kind use` link to a record
of another owner. A record type can have one owner field: one key, directly on the
record, with `kind place`. Give each new record type that belongs to a project the mark.
A `kind use` link needs no mark. A table whose records can use those of any owner sets
`LinksAnyOwner` in Go, as ranges do.

## Links that share a field

`@ref same rack` on a key says that the target must have the same `rack` as the record.
The store checks it on every write, so no service checks it by hand. A target whose
variant has no `rack`, such as a stored secret, passes. A record with no `rack` of its
own takes it as an input: `newIndexes(ownRack)`, or `<type>References(ownRack)` under
`@retrieve references`. PagerDuty alerts pass the rack of the Core. The target must be a
union with a `name`, and the field a required one of the same type on both records. The
link cannot be `on_delete weak`, since the check reads the target.

## Rules

- Never hand-edit generated output — edit the schema, then sync (see Sync Workflow). For
  a versioned resource's live schema this means: shapes in the version files,
  annotations in the live file.
- Before changing plugin output, mirror the nearest existing `.gen` analog — never
  invent new generated shapes.
- Wire-format or generator-wide changes hit every language at once. Fix the schema
  declaration first, then name every language and package the change reaches in the PR
  description.
- Schema migrations: `oracle migrate` scaffolds the next version file; sync then
  regenerates `migrate.gen.go`, the frozen packages, and the live projection.
- A task schema may import a device schema, never the reverse; protocol types that both
  use (HTTP methods, headers) live in `schemas/x`.
