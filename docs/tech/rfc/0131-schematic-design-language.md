# 131 Schematic design language

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-12
- **Related**: [RFC 0069 - Redline threshold bands](0069-redline-threshold-bands.md),
  [RFC 0114 - Schematic symbol model](0114-schematic-symbol-model.md),
  [RFC 0130 - Visualization rendering](0130-visualization-rendering.md)

Plan review: 2026-12-12, the shape holds with fixes in place (symbols read their lines
through the handle context, the Core work for line bindings, outlines, and pump rates,
stored meaning kept for scale, label, and control flags, version files, two false
claims); the guide's controller cells got a phase (30), and their stored shape is open
in §9.

## 0 Summary

The schematic gets a new look in 41 PRs and 10 stages. Pipes become tubes whose tees,
flanges, and tanks join as real fittings do. Valves, pumps, and vessels are redrawn, and
about 180 built-ins are added in nine families, with about 65 more from the valve grid.
Groups can draw walls. Values, states, and control get one look. Lines move with their
measured flow, and lenses fade what an operator does not need.

Joints come first, because every existing schematic gets better with no stored change.
Each stage that changes only Pluto ships before the stored change it leads to. Five
stored changes are locked, all additive, and the sparkline adds one optional flag: a
part with no new field draws as it does today, and no stored value converts. One later
change does convert: three display variants become one `readout` (decision 14). Three
decisions stay open (§9).

## 1 Motivation

A design guide, kept outside the repository, records the target look as numbered
decisions (D3 to D26), each built and locked on a live board. The schematic on `main`
falls short of it in five places:

- **Joints**: A tee is a junction node, and the line layer draws a disc where the pipe
  ends meet (`hubs` in `pluto/src/schematic/edge/common/lines/joints/joints.ts`). Size
  changes step, and bends at a junction break the tube.
- **Vessels**: A tank is a DOM box with a CSS border and eight fixed handles
  (`pluto/src/schematic/node/vessels/tank`). A pipe stops at the wall, and the wall
  never opens.
- **Valves**: Each valve is its own SVG file (24 in `pluto/src/schematic/node/valves`).
  Bodies and actuators cannot mix, and three check valves draw three ways.
- **States**: Staleness and unknown data draw indicators, and control draws a chip and a
  bar, below a symbol (`node/common/indicator`, `node/common/control`), in three styles.
- **Flow**: No line moves, and no line binds to a channel (`SegmentedEdgeConfig`,
  `schemas/synnax/schematic.oracle:130`).

## 2 Vocabulary

- **Tube**: A pipe drawn as two walls and a tinted bore between them.
- **Fillet**: The small curve where a pipe wall meets another pipe wall or a tank wall.
- **Nozzle**: The short pipe in a vessel wall where a pipe connects.
- **Head**: The top or bottom end of a vessel: flat, dished, round, or cone.
- **Ends**: The look of a connection between a pipe and a part: plain, welded, flanged,
  socket weld, tri-clamp, grooved, or compression.
- **Wall**: The outline a container draws around its members, of one of four kinds.
- **Band**: A stretch of light that moves through a bore at the measured rate. Code
  names it after the `flow` motion of symbols, which does the same job, because
  `color.Band` and the `redline` bands of RFC 0069 already use the word.
- **Lens**: A view that keeps some parts at full strength and fades the rest.

## 3 Principles

1. **Joints first**: How tees work, how flanges mate, and how tanks meet pipes rank
   above every other item.
2. **Pluto before storage**: A stage that changes only Pluto ships before the stored
   change it leads to, so every schematic improves with no migration.
3. **Draw what the lines already know**: Tank openings, mating flange rings, and wall
   crossings are computed when drawing, from the connected lines. A stored copy would go
   stale when a line moves.
4. **Built-ins are kinds of equipment**: A particular machine, such as a dilution
   refrigerator or a launch vehicle, is a container of built-ins whose outline is the
   customer's custom symbol (locked 2026-12-10).
5. **Flair is the customer's choice**: Plain is the default. Decoration must look good
   and must never read as state (D18).
6. **Additive stored changes**: Every new field is optional. Absent, it draws today's
   look. A shipped built-in name never changes (RFC 0114 §4.3).

## 4 Design

### 4.0 Pipe joints

A tee's main pipe is the two arms that line up; at a cross it is the wider pair, then
the more level one, the order crossings use. Each inside corner rounds with a 3 px
fillet in the branch's color, and the branch's tint stops at the main bore (D16). A size
change tapers over 6 px (D17). Two lines that meet at a corner with nothing else draw as
one bend. Widths 1 to 4 draw tubes 6, 10, 14, and 20 px wide. Only width 4 changes, from
18 px, and width 5 and up keeps `tubeWidth` in `lines/layout.ts`. The joint geometry
replaces `hubs` and is computed when lines change.

### 4.1 Tanks meet pipes

The tank wall becomes an SVG path built from the tank's size. `occupiedOf`
(`node/common/handle/occupied.ts`) grows from a set of occupied handles to a map from
each handle to the key and tube width of its line. `Diagram` fills it from the edges, as
it fills occupancy today, and the tank reads it through the handle context, so `node`
does not import `edge` (§8). Where a pipe connects, the wall opens between the pipe
walls, and each pipe wall fillets into the tank wall in the tank's color (D9). The level
stays on the canvas and is clipped to the wall. `cylinder` gets the same wall. `box`
draws through the tank's primitive and takes the new wall, which draws as its CSS border
did, but a box never opens: it is a shape, not a vessel (§4.6).

### 4.2 Flanges, parts, and ends

One flange drawing serves every place a flange appears (D14): two rings 2.5 px wide, 3
px out of the walls, with a ground seam. A flange in the middle of a pipe is a part.
Dropping it on a pipe splits the pipe through `splice` (`pluto/src/schematic/tee`), and
deleting it joins the pipe through `heal`. About 20 inline parts are added or redrawn
(D19). Where a pipe meets a symbol with flanged ends, the pipe draws the flange in the
pipe's color, as PIP PIC001 §4.2.2.2 shows a mating flange at a nozzle. A symbol's color
shows its state (§4.3), so a ring in that color would read as state. At a valve, the
flat end of the body is the flange face: it is part of the body and draws with it, not
as a ring, so the pipe adds only its mating ring. At any other symbol the pipe draws
both rings. A line part, such as the flange part, draws its own ends, so no ends look
applies to it, the schematic's included. A tank draws both rings of the flange of each
nozzle it opens, in its own color, since the nozzle is part of its wall, and the pipe
adds no ring there. A blind nozzle (§4.4) with flanged ends is a blind flange: the tank
draws the flange pair on the end of its stub, in its own color. A symbol's port with no
pipe draws no ring. Flanges never draw at a size change, a bend, on a wire, or as state.

The connection look is one optional field in three places:

```
symbol  { ..., ends? Ends }      tees are symbols: t_junction, cross_junction
tank    { ..., ends? Ends }      every nozzle; a nozzle may override it (§4.4)
Schematic { ..., ends? Ends }    the default for a symbol or tank with no setting
Ends = plain | welded | flanged | socket_weld | tri_clamp | grooved | compression
```

A line part (D19), such as the flange part, is a built-in `symbol` that splits its pipe
in two at its ports. It stores `ends` like any symbol, but ignores it and the
schematic's, and no form offers it, since the part draws the ends of the two pipes that
meet its ports. Olet and block are tee bodies, so they ship as built-in tees, not as
`Ends` values, and draw their body in place of an ends look.

### 4.3 Valves and pumps

A valve is a body, a mark, and an actuator (D20). Code builds each drawing once, at
load, from a grid of 7 bodies by 7 actuators, plus the angle, three-way, and four-way
bodies, the self-acting valves, and the controllers: about 85 drawings. Each pair is a
built-in name, such as `globe_valve_pneumatic`, so a node still stores one name, and the
Core's list in `core/pkg/service/schematic/symbol/builtin.go` keeps each name's states
and commands. Today's 18 valve names stay as the names of their pairs: `solenoid_valve`
draws a gate body with a solenoid. The properties panel shows a body picker and an
actuator picker, and a pick swaps the name and keeps every binding whose state still
exists. A valve's ports take the tube width of its pipe, through the handle context of
§4.1, and its stored `scale` multiplies the size that its pipe gives, so a copy that
someone scaled keeps its ratio.

Under the brightness model (locked 2026-12-04), an open valve fills 1.35 times brighter
than its pipe's tint, a shut valve keeps its color with a hollow body (decision 10), and
a valve with no position sensor keeps a hollow body in its medium's color. Centrifugal
pumps draw a volute, and every rotor is white while running. A pump needs a State
reading (`active`) that matches Running to turn. State alone turns the rotor at nominal
speed. An optional signed `rate` controls speed and direction while State is on. The
nominal rate comes from `bounds.upper`, as for a line (§4.8). Until the decision in §9
is made, actuators draw from the state alone.

### 4.4 Vessels

`tank` keeps its own variant and gains optional fields:

```
tank {
  ...today's fields
  shape?    vertical | horizontal | sphere
  heads?    flat | dished | round | cone       cone: a cone bottom, a dished top
  supports? legs | skirt | saddles | lugs
  ends?     Ends                               §4.2
  nozzles?  map<string, Nozzle>
}
Nozzle { edge spatial.OuterLocation, at float64, blind bool = false, ends? Ends }
```

`edge` is the edge of the vessel a nozzle leaves from; it is not `side`, which on `tank`
already names the scale's axis edge (RFC 0114 §8). `at` is a fraction along that edge,
as handle positions are. A tank that stores `heads` draws those heads, and its form
hides `border_radius`; a tank with no `heads` keeps drawing its corners from
`border_radius`, as today. With no `nozzles`, a tank keeps today's eight points, keyed
"1" to "8", so stored edges stay attached. The first nozzle a tank gets also writes a
nozzle under the key of each of those points that holds a pipe, so no stored edge
detaches. A nozzle forms where a pipe end drops on the wall, snapping to the grid and to
the center of each side, and leaves with its pipe unless it is blind: the removal joins
the same actions, as `heal` (`pluto/src/schematic/tee`) closes up a pipe today. Supports
count as keepouts (`pluto/src/schematic/keepout`), so lines route around them.

Nozzle positions differ on every copy, so moving vessels into `symbol` would put
per-copy geometry there, which RFC 0114 decision 9 rejected. This RFC amends RFC 0114
§4.3 to match, and phase 14 amends the line in `docs/agents/domain-model.md` that puts
every equipment drawing in `symbol`.

### 4.5 Built-in families

Nine families arrive, one PR each: sensors, test stands, cryogenic parts, meters, heat
exchangers, control, power, agitators, and the ISO set (D21), about 180 names. Today's
built-ins in a family are redrawn in its PR, so old schematics take the new look by
name. A new family gets its own folder under `pluto/src/schematic/node`, as `pumps` and
`flowmeters` have, and its names join the Core's list. Each name passes the library rule
(§3). An agitator is its own symbol on a top nozzle. Moving parts use the stored motions
`spin`, `rotate`, and `move` (`schemas/synnax/symbol.oracle`). Drawing snapshots in
Chromium and WebKit pin each look.

### 4.6 Containers

```
group_box {
  wall?  { kind: sealed | shield | enclosure | scope,
           outline: symbol.Ref, dimensions: spatial.Dimensions }
}
Paint = entry | contrast | node | color | theme { role }
role  = ground | box | wall | quiet | line | rest | text | key
```

A group with a wall is a container. Its name is the name that every node has (decision
13). Adding a wall fixes its size, and a part joins by a drop inside the outline and
leaves by a drag out, setting `parent`. The nearest container wins when containers nest.
The outline is a built-in box, can, or cabinet, or a custom symbol, so deleting that
symbol is refused while a container uses it. The three outlines join the Core's built-in
list. The Core checks an outline's name and turns an imported outline that it does not
have into `missing`, as it does for a symbol node's `spec`
(`core/pkg/service/schematic`, `binding.go` and `imex.go`). The wall kind sets the mark
where a line crosses it: a port or feedthrough, a gland, or nothing. A scope draws no
mark until lines carry a flow direction (§4.8), because its flag points along the flow;
SY-7706 adds the flag after phases 33 and 34. Crossings are computed, as in §4.1.
`theme { role }` paints by the guide's gray roles (Ground, Box, Wall, Quiet, Line, Rest,
Text, Key), so a custom outline follows the theme. `box` stays a shape and gains
"Convert to container". Three examples (a dilution refrigerator, an engine stand, and a
vehicle) ship as schematics a customer copies.

### 4.7 Values and states

The value box takes the locked size (D11). Name type by kind sets each kind's weight,
tracking, and color, and the default `level` of a new part; a stored `level` keeps its
size. A symbol that reads a state channel can show its state word in a box beside it,
and a pump that reads a rate channel shows the rate (decision 12). The box of a valve's
state and of a rate shows by default, and every other box hides by default. `readout` on
a symbol node stores a choice that differs from the default, and the side a person drags
it to. One indicator, a 21 px square in the theme's warning color, marks stale data, no
data, no channel, and a deleted channel. A control square of the same size replaces
`Control.Chip` and `Control.Indicator`, keeps the chip's click to take or release
control, fades over about 10 s on a change of holder, and blinks when taken from you
until a click acknowledges it. That click only acknowledges: it never takes control
back, so another operator keeps a valve they took in the middle of a sequence. The
stored flags keep their jobs: `hidden` hides the square, `orientation` places it,
`chip_hidden` turns off the click, `indicator_hidden` turns off the holder color, and
with both of those set no square draws. A square with no click never blinks, since
nothing could stop it; its holder color still fades to the new holder. One readout shows
a number, text, or the name of a state, as its own symbol or beside a valve (decision
14). A controller's readout adds a setpoint cell and a mode cell behind 1 px dividers
(guide chapter 05). They read their own channels, so phase 30 stores more bindings on
`readout`; §9 holds the shape.

### 4.8 Live lines

```
SegmentedEdgeConfig extends StalenessConfig {   staleness_timeout, 5 s by default
  ...today's fields
  states StateBinding[] = []
}
EdgeConfig += vacuum, power
```

Each line kind names its states, as a built-in symbol does. Tubes take `flow` and
`contents`. One channel drives `flow`, and its data type decides what the line shows
(decision 11). A boolean or uint8 channel is a state: on moves the bands at nominal
speed from source to target. Any other channel, or a local value, is a signed rate that
controls speed and direction. Contents sets the tint independently, and Empty hides the
bands.

Vacuum, power, signal, and connection take `flow`. Data takes `messages`, which reads
its channel the same way. A capillary takes `contents`. Both `flow` and `messages` are
number states. The `contents` state is an enumeration state on a new built-in
enumeration whose entries are empty, gas, liquid, and two phase, which set the bore tint
(guide chapter 3). The Core lists each kind's states beside the built-in symbols, checks
a line's bindings, and drops orphan bindings on import, as it does for a symbol node
(`binding.go`, `imex.go`). The flow binding's `bounds.upper` is the nominal rate, and r
is the value over it, so a negative value reverses the motion; `bounds.lower` does not
apply to a rate. A binding that sets no bounds reads the default {0, 100}, so 100 is
nominal, and an upper of zero or less draws no motion. A state channel has no nominal
rate. Bands move at 66 × √|r| px/s, stop where |r| is under 5%, cap at 150%, ease over
250 ms, freeze and dim to 40% when stale, and fade at zero (D12). A missing or deleted
channel clears the tint and the bands, and the line keeps its color under a badge at its
middle (decision 10). One loop drives every band, and bands hold still under the
system's Reduce motion setting, as symbol motion does (`MotionProvider`). A liquid tints
the bore at 10% at rest and 40% while it moves (decision 9).

### 4.9 Operation

A lens picker fades parts by color, not opacity: saturation 0.45 and a map 25% of the
way from the ground (locked 2026-12-06), over 160 ms. The lenses are All, Active, and
Controls (locked 2026-12-22). Active keeps open and running symbols, moving lines, and
off-nominal readings: those in a band with a color that is not marked `normal`. Controls
keeps every reading and every symbol that a person can command. Lost data never fades.
The kept lens is window view state, never stored in the schematic. A sparkline cell
shows the last 120 s of a readout that sets `sparkline_visible`, a new optional flag on
`value` that is false by default, as `caret_visible` is on `tank`. Inputs show a send: a
blue border while typing, a sweep after 1 s, and "Not applied after 5 s" after the
input's staleness timeout. The valve command look and the limits chamber wait on §9.

## 5 Performance

- **Joints, walls, flanges, and crossings** are computed with the line layout, when
  lines change, which is each frame of a drag, as `hubs` is today. An idle frame
  computes none of them.
- **Flow bands**: A benchmark on 2026-12-10 in WebKit held 60 fps with SVG bands up to
  about 1,000 flowing lines on a 16-core Mac, and with Canvas 2D at 2,000 lines under 3
  ms a frame. Phase 34 reruns it inside the dev Console with a real schematic, and on
  Windows, before it picks the renderer.
- **Bands stay on the main thread** as SVG, a stated exception to RFC 0130 §4.10, which
  puts work that changes with time on the worker. A band must draw over the pipe's tint
  and under the DOM symbols, and the worker canvases sit outside that order. The canvas
  fallback, if the benchmark needs it, is a layer between the two.
- **The fade** is a CSS filter on each faded symbol. A line draws in several shared
  passes, so it takes faded colors computed from the same fixed map. Phase 37 measures
  the filters first; the fallback computes symbol colors too.
- **The sparkline** keeps one minimum and one maximum for each pixel column of its 40 px
  cell, as the line plot's min and max reduction does, so its memory and draw cost stay
  fixed at any sample rate.
- **Bundle size** grows with about 180 drawings, since the valve grid builds its
  drawings from shared parts at load, estimated at 300 to 600 kB before compression and
  not measured. Families load on first use if it measures large.

## 6 What this RFC does not cover

- **Color inheritance**, where a symbol takes its pipe's color: deferred.
- **Templates** for fleets of one machine: their own design
  (`docs/agents/domain-model.md`).
- **Alarms**: their own design.
- **Limit records**: the channel work designs them (D4).

## 7 Implementation phases

The stages group the phases: stage 1 is phases 1 and 2, stage 2 is 3 to 5, stage 3 is 6
to 9, stage 4 is 10 to 13, stage 5 is 14 to 16, stage 6 is 17 to 25, stage 7 is 26 to
28, stage 8 is 29 to 32, stage 9 is 33 to 36, and stage 10 is 37 to 41.

Stages 1 and 2 (phases 1 to 5) change only Pluto. Phases 8, 14, 15, 16, 26, 30, 33, 36,
and 40 change stored shapes, each with optional fields or new variants, so no stored
value converts. Decision 14 is the one change that converts stored nodes. Each edits the
current version file (`schemas/synnax/versions/schematic`, and `symbol` for phase 26),
or mints the next version once the current one has shipped in a stable release, and
regenerates the Oracle output in every language. Phases 38 and 39 wait on §9 and may
change stored shapes too. Each phase that changes a look is shown live in the dev
Console, in both themes, before code review, and adds its locked rule to
`docs/agents/ux/symbols.md`.

| Phase | Scope                                                  | Touches                                                                                                                                                                                                                                                                                                                                         | Depends on     |
| ----- | ------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------- |
| 1     | Replace the joint disc with fillets, tapers, and bends | `pluto/src/schematic/edge/common/lines`                                                                                                                                                                                                                                                                                                         | -              |
| 2     | Set the four bore widths                               | `pluto/src/schematic/edge/common/lines`                                                                                                                                                                                                                                                                                                         | 1              |
| 3     | Draw the tank wall as a path                           | `pluto/src/schematic/node/vessels`                                                                                                                                                                                                                                                                                                              | -              |
| 4     | Open tank walls into connected pipes                   | `pluto/src/schematic/node/vessels`, `pluto/src/schematic/node/common/handle`, `pluto/src/schematic/Diagram.tsx`                                                                                                                                                                                                                                 | 1, 3           |
| 5     | Add the tank level line                                | `pluto/src/schematic/node/vessels`                                                                                                                                                                                                                                                                                                              | 3              |
| 6     | Add the flange drawing and the flange parts            | `pluto/src/schematic/node/fittings`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                                                        | 1              |
| 7     | Add and redraw the inline line parts                   | `pluto/src/schematic/node/fittings`, `pluto/src/schematic/node/safety`, `pluto/src/schematic/node/process`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                 | 6              |
| 8     | Store the ends look on symbols, tanks, and schematics  | `schemas/synnax/schematic.oracle`, `schemas/synnax/versions/schematic`, `pluto/src/schematic/node`, `pluto/src/schematic/edge/common/lines`, `console/src/feature/schematic`                                                                                                                                                                    | 4, 6           |
| 9     | Draw fitting looks at tees and add olet and block tees | `pluto/src/schematic/edge/common/lines`, `pluto/src/schematic/node/vessels`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                | 8              |
| 10    | Generate valve drawings from a body and actuator grid  | `pluto/src/schematic/node/valves`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                                                          | 2              |
| 11    | Restyle valve states and size valves to their pipe     | `pluto/src/schematic/node/valves`, `pluto/src/schematic/node/common/custom`, `pluto/src/schematic/node/common/handle`                                                                                                                                                                                                                           | 4, 10          |
| 12    | Redraw pumps with volutes and rotors                   | `pluto/src/schematic/node/pumps`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                                                           | 10             |
| 13    | Pick valve body and actuator in the properties panel   | `pluto/src/schematic/node/symbol`, `console/src/feature/schematic`                                                                                                                                                                                                                                                                              | 10             |
| 14    | Store vessel shape and heads on tanks                  | `schemas/synnax/schematic.oracle`, `schemas/synnax/versions/schematic`, `pluto/src/schematic/node/vessels`, `docs/agents/domain-model.md`                                                                                                                                                                                                       | 4              |
| 15    | Store and draw vessel supports                         | `schemas/synnax/schematic.oracle`, `schemas/synnax/versions/schematic`, `pluto/src/schematic/node/vessels`, `pluto/src/schematic/keepout`                                                                                                                                                                                                       | 14             |
| 16    | Place tank nozzles anywhere on the wall                | `schemas/synnax/schematic.oracle`, `schemas/synnax/versions/schematic`, `pluto/src/schematic/node/vessels`, `pluto/src/schematic/edge`, `pluto/src/schematic/tee`                                                                                                                                                                               | 8, 14          |
| 17    | Add the sensor family                                  | `pluto/src/schematic/node`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                                                                 | 10             |
| 18    | Add the test stand family                              | `pluto/src/schematic/node`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                                                                 | 10             |
| 19    | Add the cryogenic family                               | `pluto/src/schematic/node`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                                                                 | 10             |
| 20    | Add the meter family                                   | `pluto/src/schematic/node/flowmeters`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                                                      | 10             |
| 21    | Add the heat exchanger family                          | `pluto/src/schematic/node/process`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                                                         | 14             |
| 22    | Add the control family                                 | `pluto/src/schematic/node`, `pluto/src/schematic/node/general`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                             | 10             |
| 23    | Add the power family                                   | `pluto/src/schematic/node`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                                                                 | 10             |
| 24    | Add the agitator family                                | `pluto/src/schematic/node/process`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                                                         | 16             |
| 25    | Add the ISO symbol set                                 | `pluto/src/schematic/node`, `core/pkg/service/schematic/symbol`, `console/src/feature/schematic`                                                                                                                                                                                                                                                | 10             |
| 26    | Add container walls and theme paint to group boxes     | `schemas/synnax/schematic.oracle`, `schemas/synnax/symbol.oracle`, `schemas/synnax/versions/schematic`, `schemas/synnax/versions/symbol`, `pluto/src/schematic/node/groupBox`, `pluto/src/schematic/node/common/custom`, `pluto/src/schematic/group`, `pluto/src/schematic/menu`, `core/pkg/service/schematic`, `console/src/feature/schematic` | -              |
| 27    | Draw wall crossings where lines cross a container      | `pluto/src/schematic/node/groupBox`, `pluto/src/schematic/edge/common/lines`                                                                                                                                                                                                                                                                    | 1, 26          |
| 28    | Ship the refrigerator, engine stand, and vehicle       | `console/src/feature/schematic`                                                                                                                                                                                                                                                                                                                 | 14, 18, 19, 27 |
| 29    | Restyle the value box and set name type by kind        | `pluto/src/vis/value`, `pluto/src/schematic/node/general/value`, `pluto/src/schematic/node/common/label`                                                                                                                                                                                                                                        | -              |
| 30    | Add setpoint and mode cells to readouts                | `schemas/synnax/schematic.oracle`, `schemas/synnax/versions/schematic`, `pluto/src/vis/value`, `pluto/src/schematic/node/general/readout`, `console/src/feature/schematic`                                                                                                                                                                      | 29             |
| 31    | Show a readout beside valves and pumps                 | `schemas/synnax/schematic.oracle`, `schemas/synnax/versions/schematic`, `pluto/src/schematic/node/symbol`, `console/src/feature/schematic`                                                                                                                                                                                                      | 11, 29         |
| 32    | Restyle problem indicators and the control square      | `pluto/src/schematic/node/common/indicator`, `pluto/src/schematic/node/common/control`, `pluto/src/telem/control`                                                                                                                                                                                                                               | 29             |
| 33    | Store line states, glow, and staleness                 | `schemas/synnax/schematic.oracle`, `schemas/synnax/versions/schematic`, `pluto/src/schematic/edge`, `core/pkg/service/schematic`, `core/pkg/service/enumeration`, `console/src/feature/schematic`                                                                                                                                               | 1              |
| 34    | Draw flow bands at the measured rate                   | `pluto/src/schematic/edge/common/lines`                                                                                                                                                                                                                                                                                                         | 33             |
| 35    | Add line glow and turn pump rotors                     | `pluto/src/schematic/edge/common/lines`, `pluto/src/schematic/node/pumps`, `core/pkg/service/schematic/symbol`                                                                                                                                                                                                                                  | 12, 34         |
| 36    | Add vacuum and power lines and every line mark         | `schemas/synnax/schematic.oracle`, `schemas/synnax/versions/schematic`, `pluto/src/schematic/edge`, `core/pkg/service/schematic`                                                                                                                                                                                                                | 34             |
| 37    | Add the lens picker and the fade                       | `schemas/x/color.oracle`, `pluto/src/vis`, `pluto/src/schematic`, `console/src/feature/schematic`                                                                                                                                                                                                                                               | 32, 34         |
| 38    | Show valve command against position                    | `pluto/src/schematic/node/symbol`, `schemas/synnax/symbol.oracle`, `schemas/synnax/versions/symbol`                                                                                                                                                                                                                                             | 11             |
| 39    | Add the limits chamber                                 | `pluto/src/vis/value`, `pluto/src/schematic/node/general/readout`, `schemas/synnax/schematic.oracle`, `schemas/synnax/versions/schematic`                                                                                                                                                                                                       | 29, 37         |
| 40    | Add the sparkline to readouts                          | `pluto/src/vis/value`, `pluto/src/schematic/node/general/readout`, `schemas/synnax/schematic.oracle`, `schemas/synnax/versions/schematic`                                                                                                                                                                                                       | 29             |
| 41    | Show send feedback on inputs                           | `pluto/src/schematic/node/general`                                                                                                                                                                                                                                                                                                              | -              |

## 8 Resolved decisions

1. **One connection look in three places**: `ends` on `symbol`, `tank`, and the
   schematic (locked 2026-12-12). Per-port looks cover a part flanged on one side and
   welded on the other, which is rare, at the cost of harder editing. No schematic
   default would avoid a new kind of setting on the schematic record, but parts added
   later would come in plain. The trade is real.
2. **One built-in name per valve body and actuator pair** (locked 2026-12-12). One name
   per body with an actuator field on each copy needs about 14 names, not 85, as draw.io
   does with `valveType` and `actuator`. It adds a stored field that only valves use,
   and it makes a built-in's states and commands depend on that field.
3. **Vessels stay `tank`** (locked 2026-12-12). Moving `tank` into `symbol` gives tanks
   standard states and "Change symbol", but nozzle positions would put per-copy geometry
   in `symbol` (RFC 0114 decision 9).
4. **Containers are `group_box` with a wall** (locked 2026-12-12). A separate
   `container` variant keeps group and container behavior apart, at the cost of a second
   way to hold parts. Without `theme { role }`, custom outlines keep fixed colors and
   fail one theme.
5. **Lines reuse `StateBinding`** (locked 2026-12-12). Two fixed fields, a rate channel
   and a contents channel, read more simply, but they copy an existing shape and need a
   new field for each kind with other states, starting with data links.
6. **Openings, mating rings, and crossings are computed**: A stored copy is a second
   copy of where a line is.
7. **Flanges are parts or ends, never inferred**: Whether a joint is flanged is a fact
   about the plant that only the customer knows.
8. **Symbols learn their lines from the diagram**: `Diagram` passes each handle's line
   to the nodes through the handle context, as it passes occupancy today, because `edge`
   already imports `node`. A node that reads `Edge.Lines.useLine` is shorter, but it
   makes the two modules depend on each other.
9. **Lines and vessels show the medium, with no glow** (locked 2026-12-17). A liquid
   tints a line at rest and a vessel's empty part at 10% of the wall color, a moving
   line at 40%, and a tank's level at 65%. The tint alone tells moving from still, so
   the `glow` field and its three modes were removed from schematic v14 before any
   release shipped them. A glow made a change easy to see, but it added a setting to
   every line and a second meaning for the same light tone.
10. **No state turns a picked color gray** (locked 2026-12-19). A shut valve, a stopped
    pump, a power device that is off, and a line with no flow keep the color their user
    picked. Filled and empty show the state. Lost data draws at rest, and a stale,
    unknown, or deleted badge shows it, at the middle of a line. Line gray replaced the
    user's color and gave gray two meanings, at rest and lost. A part that never takes
    the user's color, such as a lamp, may rest in gray. The ISO set follows the same
    rule (locked 2026-12-20): its gray fill while on came from drawings in plain ink,
    and it clashed once the outline took the user's color. A badge on each line of a
    lost channel adds marks to a busy schematic, and that trade is real.
11. **One channel drives a line's flow** (locked 2026-12-17). Its data type alone says
    whether it is a state or a rate, so the form asks for one channel and no kind. Two
    bindings, `active` and `rate`, let a state gate a measured rate on one line. They
    also made every line form ask two questions where most lines have one channel, and
    that trade is real: a person who wants both writes a calculated channel. A uint8
    rate reads as a state, so it needs a calculated channel of another type. Pumps keep
    `active` and `rate` (§4.3).
12. **A readout starts away from the actuator, and a person drags it** (locked
    2026-12-19). It turns with the symbol until a person drags it to another side, as a
    label. A box that moves by itself to the side with no line needs no drag, but it
    jumps when a person adds a line. A box at the bottom port of an angle, three way, or
    four way valve covers the start of the pipe there until a person moves it, and that
    trade is real. Every symbol that names its state can show a word (amended
    2026-12-20). A valve's state and a rate show by default. An on/off pump, a switch, a
    contact, a light, and a custom symbol hide it by default, because their motion or
    fill shows the state. A node stores only a choice that differs from the default, so
    the default changes in one place.
13. **Each node and line has one name** (locked 2026-12-17). The layers panel called a
    symbol by its label, a group by its own `name`, and a line by its two ends, so a
    part with a hidden or shared label had no name of its own. `name` now sits beside
    the config on every node and line, and the label draws it. `label.text` replaces the
    name on the canvas, and `label.hidden` hides the label. A separate name and label,
    with no link, would make a person type most names twice.
14. **One readout shows any channel** (locked 2026-12-20). A value, a text display, and
    a state indicator drew three boxes for one job, and a valve's readout drew a fourth
    way, so a person had to know the kind of a channel before they picked a symbol. One
    `readout` takes any channel and an optional enumeration, and a valve draws with the
    same part. The channel's type picks a number, text, or a name. Stored nodes of the
    three variants convert in the v13 to v14 step of the schematic table. A number that
    matches no entry now shows as the number with the unknown badge, where a state
    indicator showed "Unknown", and that trade is real.

## 9 Open questions

- **How a valve shows its command**: Open until stage 10 (2026-12-12). Phase 38 waits on
  it.
- **The readout limits override**: D4 locked that a readout shows its channel's limit
  records and that its own override wins, with today's `redline` (RFC 0069) becoming the
  override. `redline` holds colored threshold bands with no caution or alarm meaning, so
  the conversion needs real examples and the limit record design. Open until stage 10.
  Phase 39 waits on it.
- **The stored shape of the controller cells**: The setpoint and mode cells of §4.7 read
  their own channels. The recommended shape is two optional channel bindings on
  `readout`, with the mode cell naming its values through an enumeration. The shape is
  reviewed with stage 8, before phase 30 builds.
