# Domain model decisions

Where each domain keeps its facts. Read this file before you design a stored shape,
place a new fact, or review such a design. The principles behind it are in
`stored-data.md`.

<!-- R-7587bc ruled Q0601 Q1094 Q1603 Q1492 Q2166 Q2167 Q2168 Q2169 Q2171 Q2172 Q2173 -->

**A design SHOULD keep each fact where these decisions put it**

- Default: a design that moves one of these facts is a deviation.
  - Records and integrations:
    - Commands and config stay apart. The owner stores a command's lasting result, and a
      deploy always builds from config. So a task holds its tares outside its config,
      and only its Driver writes them.
    - The ICD, the device record, and the task split a device's facts by one test:
      picture a second unit of the same kind, set up the same way, on another stand.
      What stays the same goes in the ICD, what changes with the unit goes on the
      device, and what the rig chooses goes in the task. The ICD holds each message on
      the wire: its layout, framing, how to find it in a shared stream (CAN ID and FD
      flags, line prefix, JSON match), what the sender promises (cycle time, min and
      max), and each request the device answers, which names the messages that answer
      it. The device holds the unit's address, ID, and credentials. Where the device
      record is a shared connection, such as an MQTT broker, a Kafka cluster, or a CAN
      bus, the task entry stands for the unit and holds its facts, such as its topic or
      node ID. The task holds which messages it reads or sends, which requests it sends
      and how often, values for open fields, the send period, and the channels.
      Transports move bytes, and the shared ICD engine parses JSON, text, or binary. The
      ICD holds no channel facts, and a task never changes how a field is parsed. Modbus
      keeps its register map on the task for now. Its direction is ICD messages located
      by register table and address.
    - Device and integration health lives in statuses, never in a second model such as
      health channels. A status belongs to the process tied to a channel (a calculation,
      a task, a device), not to the channel.
    - One generic mechanism serves every record type: one reference-change signal
      carries the type and the key.
    - No generic layer goes over the resource services. Enumerations and limits are
      plain resource types with their own services.
    - A copy of another system's data, such as an OPC UA node index, gets its own table.
  - Channels:
    - A channel has no sample rate and no link to a clock. Storage picks the clock of
      each stored data channel, and no channel record holds it.
    - Any type change is allowed, narrowing included. Reads return each segment in its
      stored type, every reader handles mixed types, and the Core never casts to the
      current type. A whole-array read of mixed types widens by NumPy's rule, text
      against numbers is an error, and a read per series keeps exact types.
  - Shared items:
    - Scales, limits, single colors, text styles, enumerations, and ICDs are each their
      own data structure, never fields on the channel. A named item binds to a channel
      or to a symbol. A channel holds its unit: `unit` is a key into `units`, the text
      of each unit that the channel has had. Limits, and a link from a channel to an
      enumeration, wait for a design of their own.
    - A scale turns one raw reading into one scaled value with a line, two points, a
      table, or a polynomial. Math that needs more than one input is a calculated
      channel. The scale is also the calibration sheet of its sensor: units, serial
      number, and dates.
    - Enumerations and named colors are separate records. An enumeration is the state
      map: each entry has an optional color, named or fixed, and with none the theme
      picks. A palette is a group of named colors, not its own record. A symbol refers
      only to its enumeration, and no link goes from a channel to an enumeration.
    - A named color holds a required light value and an optional dark value, which the
      theme derives when absent. Values are opaque: the region that uses one applies
      alpha. A fixed color keeps one value, and a deleted named color becomes its light
      value. A color field is optional, and no derived color is stored.
    - One `color.Ref` union, named or fixed, is used everywhere. The record is
      `color.Named`.
    - A text style holds a size in pixels, a weight, and an optional color. It has no
      group and no position: every list sorts by size. Fill, lines, and spacing stay on
      the table that draws them, never in a text style.
    - Enumeration entry values are `float64` for now. An entry stays one exact value;
      ranges wait for the `limit` type.
    - Code, schemas, and tables say `enumeration`, never `enum`, a reserved word in
      TypeScript and C++.
    - A setting that means the same on a schematic symbol and in a table cell, such as
      the channels and the actuation of a button, is written once, in `vis`. Each view
      extends it with only its own layout and style.
  - Standing rules, which a person sets once and the Core then applies on its own, such
    as a retention rule:
    - Each kind has its own record type and service. No general policy record or engine
      goes over them. In code, `policy` alone means the access policy. A replication
      policy lives in `service/link/replication/policy`, and every stored and wire name
      of it starts with `replication_policy`.
    - A kind has up to three parts, each with one writer. The rule holds only what a
      person chose. The memory holds only the past facts that the next step needs and
      that the Core cannot work out again. The Core alone writes it, it has no API, and
      it goes with its rule. When it is lost, the Core takes the safe side. The status
      tells people what happened, and the Core never reads it back.
    - A rule points at its target: a channel, a folder, a project, or the whole Core.
      The channel stores nothing, and a target with no rule inherits. A replication rule
      can point at several. A deleted target leaves it, and with none left the rule
      stays and copies nothing.
    - A kind answers one question for one channel, and the nearest rule answers it
      whole. The fields of two rules never merge.
    - A person can ask which rule applies to a channel and what it does next. The
      preview and the real pass use the same code.
    - Kinds meet through a question, never through each other's records. A kind that
      deletes asks the others whether they still need the time. A hold shows in the
      status, and it ends when its task or link goes or when the disk is full. A delete
      says whether a person or a rule caused it.
    - Safety grows with what cannot be undone. A kind that deletes waits a day, shows a
      preview, and stops on a sudden jump in what it would delete.
  - Schematic symbols:
    - Writes to several channels, interlocks, and pulses belong in Arc or the Driver,
      never in a schematic.
    - The drawing is the design: shapes, named parts, handles, inputs, looks, and
      clicks. The placed copy is the wiring: the drawing reference, one binding per
      input, label, color, size, and rotation. A copy stores no drawing data.
    - Each node and line stores one name, beside its config. Its label draws the name
      and stores only text that replaces it.
    - Every equipment drawing, built-in or custom, uses one `symbol` node variant,
      except a vessel. A tank keeps its own `tank` variant, because each copy places its
      own nozzles, and `symbol` holds no geometry for one copy (RFC 0114 decision 9).
      The tank stores its `shape`, `heads`, and `supports` as optional fields, and a
      tank with none of them draws as it did before them. Built-in drawings stay Pluto
      files, not Core records. An image is its own Core document with a size limit,
      referred to by key.
    - Each state binding stores its match (a band or an exact value) and its number
      format, beside its `bounds` override. The symbol keeps only default bounds.
    - Part selectors are names only. The Core refuses positional selectors at save.
    - A symbol stores no indicators; Pluto draws them. `spin` and `flow` take a `rate`,
      and `blink` takes a `period`.
  - Templates, agreed for a design not yet built:
    - One shared engine holds the signature, bindings, keys, revisions, where-used, and
      errors, with a small plug-in for each kind.
    - The Core gives a stable key to every definition, input, option, and body part.
      Names are labels only.
    - An input is typed and binds to a typed field, never into text. Every field is
      fixed, overridable, or required. Visual kinds start overridable, and hardware
      kinds start fixed.
    - The Core computes breaking signature changes from the diff, and renames are free.
      A nested template passes its inputs explicitly, with a hard depth limit.
  - Console documents and plots:
    - A document has no parallel collections. References name keys, undo data included.
      Order is a sortable position value. The Core makes structure edits. Views are
      computed, and writes are actions. A type changes shape all at once.
    - Logic stays in the reducer, so hooks stay simple.
    - A stored schema belongs to the Console that stores it: the session slice defines
      its own Zod schema, not a Pluto one.
    - An optional panel `owner` marks a draft. No owner means shared.
    - A custom T0 is an optional `t0` on the `key` variant of `ranger.Ref`, saved with
      the plot. Add and remove match on the range and ignore `t0`.
    - An iterator's reduction is one union: `stride` (a factor), or `limit` (an
      aggregation of min and max, average, or decimate, and a point limit).
  - You MAY follow these proposals, which have no ruling yet: cluster state that a user
    could observe goes on a channel; live data never waits for history; display data
    never changes parsing; every refusal is a path error that a spec pins; code is
    generated or interpreted at run time, not half of each.
- Why: each decision settled a fact's home after a long design pass. Moving it again
  costs a migration and a review.
- Deviate when: new evidence shows that a decision fails a real user need. Bring the
  evidence to the founder.
- Generalizes to: every new record type and integration.
- Checked by: the plan review.
