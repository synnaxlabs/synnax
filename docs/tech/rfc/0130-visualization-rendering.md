# 130 Visualization rendering

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-07
- **Related**: [RFC 0013 - Pluto visualization](0013-pluto-visualization.md),
  [RFC 0068 - Line plot tiles](0068-line-plot-tiles.md),
  [RFC 0069 - Redline threshold bands](0069-redline-threshold-bands.md),
  [RFC 0117 - Line plot breaks](0117-line-plot-breaks.md)

Plan review: 2026-12-07, passed with 13 fixes in place (import direction, damage, frame
budget, line joins, GL counts, 3D phases moved out); no ruling needed.

## 0 Summary

Pluto draws every visualization of a window on one worker thread (Aether), into a stack
of three full-window canvases that share one WebGL2 context. This RFC keeps that base. A
worker can hold only 4 WebGL contexts, and the charting engines we studied share one
context the same way.

The problems sit above the base. Lines draw as 10 overlapping strips, which costs 2 to 8
times the GPU time they need. The render loop does not know where views are, what they
cost, or when it has nothing to do. Each view erases its own pixels. Nothing measures a
frame, so a regression shows to no one. Depth, GL textures, and picking do not exist,
and 3D needs all three.

The structure has the same problem. Nothing in the code says what a drawn thing is.
`draw2d` holds a full canvas wrapper, shapes, theme defaults, and layout widgets in one
package. A parent calls each child's `render` with props of the child's kind, and that
one `render` fetches, lays out, hit tests, draws, and sets state. Z-order comes from
closures that children push onto an array. This RFC sets six layers that import only
downward, cuts `draw2d` down to one class, `draw2d.Canvas`, and gives every drawn
element one contract: lay out, then draw. The draw step has no side effects; they move
after the frame.

The plan, in order: measure first, stop idle work, draw lines as screen-space quads,
give each Aether field one writer, send pointer input on one merged channel, split
`draw2d`, split layout from drawing, move erase into the loop as damage regions, and set
the contract for 3D. A 3D view draws into its own target in the shared context, through
three.js, with a floating origin. WebGL2 stays the only backend.

## 1 Motivation

### 1.0 Method

The audit read the render path on `main` at `0f343555f6c` and measured it in the dev
Console: Google Chrome 158 on an Apple M3 Max (ANGLE on Metal, DPR 2, a 1864 × 977 px
window), with 24 float32 channels written at 1 kHz and 2 px lines. A timing probe in the
loop, never committed, took the numbers. GPU times come from
`EXT_disjoint_timer_query_webgl2`. CPU times were read at a load of 10 to 12 on 16
cores. Windows, Linux, and weaker GPUs were not measured.

### 1.1 What holds up

- **One context and one canvas stack**: `Canvas.tsx:203-205` hands three canvases to the
  worker, and `context.ts:52-57` makes one WebGL2 context for all views. LightningChart
  draws all charts on one canvas by default and says a canvas per chart "adds
  significant overhead". SciChart and luma.gl share one context the same way.
- **Each series uploads once**: a series goes to a GL buffer once (`line.ts`), and
  min-max reduction keeps the vertex count near the pixel width, as uPlot does.
- **Idle views draw nothing**: with the writer stopped for 8 s, 480 frames held no
  request. A hidden mosaic tab draws nothing.
- **Messages batch**: each direction flushes once per microtask (`message.ts:154`), and
  an update carries only the keys that changed (SY-4935).

### 1.2 What it costs

| Case              | Draws per frame | Vertices per frame | GPU p50       | GPU p50, 1 instance |
| ----------------- | --------------- | ------------------ | ------------- | ------------------- |
| 1 line            | 11              | 20 k               | -             | -                   |
| 24 lines, 1 plot  | 163 to 262      | 0.52 to 0.64 M     | 5.6 to 5.8 ms | 0.90 ms             |
| 32 lines, 2 plots | 266             | 348 k              | 1.9 to 6.7 ms | 0.84 to 0.87 ms     |

With 2 plots, render took 5.0 to 7.9 ms of CPU per frame, 30 to 50% of a 16.7 ms frame.
Lines took about 45% of it. Layout, axis text, ticks, ranges, and rules took the rest.
One instance per line did not change the CPU time. A frame of 24 lines made about 109
buffer uploads.

### 1.3 Findings

1. **Wide lines draw as strips**: a line of width w draws `5 × ceil(w)` instanced
   `LINE_STRIP` copies, each offset in clip units (`line.ts:215`, `line.ts:804-808`). A
   2 px line is 10 strips. The table in §1.2 shows the cost.
2. **Any change redraws the whole plot**: one new sample redraws the axes, ticks, text,
   lines, rules, ranges, and breaks on all three canvases (`LinePlot.ts:276-286`,
   `LinePlot.ts:330-340`). Only a tool change (tooltip, measure) draws the top canvas
   alone.
3. **The live path rebuilds what it could keep**: each frame creates, fills, and deletes
   GL buffers for each line's reduced tail. The time tick cache misses on a live axis,
   because the domain moves every frame (`ticks.ts:112-116`). Each line reads its
   telemetry 5 times (`line.ts:455`, `line.ts:479-482`, `line.ts:640-641`). Each draw
   looks up attribute locations (`line.ts:242`, `line.ts:295`), and no line draw uses a
   vertex array object. The translation buffer cache is never freed (`line.ts:173`).
   These come from the code; none was timed alone.
4. **The loop is blind**: `requestAnimationFrame` fires every frame, idle or not
   (`loop.ts:198-200`). Priority only decides whether a request replaces another with
   the same key (`loop.ts:70-73`). It never orders work or bounds a frame. Each view
   erases its own region in a cleanup, with its own canvas list (`context.ts:511-521`),
   so errors repeat per view. The Table erases the GL canvas, which it never draws on
   (`Table.ts:43`, `Table.ts:76`). The Diagram fills its region black, then erases it
   (`Diagram.ts:91-100`). One schematic value change redraws every canvas value of the
   schematic (`Diagram.ts:85`).
5. **Two timers redraw for nothing**: the Diagram and the Table request a redraw every 1
   s (`Schematic.tsx:131`, `Diagram.ts:56`, `Table.ts:54`). Both came in `6ebffeecdb7`
   to show staleness. The staleness provider now reports each change, and `value`, the
   only canvas element that draws staleness, then requests its own redraw
   (`value.ts:89-90`).
6. **Nothing measures a frame**: the loop stores an instrumentation object and never
   uses it (`loop.ts:100`, `loop.ts:117`). No TypeScript bench executes in CI. The Pluto
   benches use a GL that records calls (`pluto/src/vis/render/testutil/gl.ts`), and the
   plot bench checks only that the draws are at least the line count. No code reads a
   GPU timer. The browser performance suite of SY-4538 was canceled before it merged. No
   number in §1.2 existed before this audit.
7. **Fields have two writers, and pointer moves are not merged**: the Aether contract
   gives each top-level field one writer (`aether.ts:494-497`). The rule breaks it: main
   and the worker both write `position` and `pixelPosition` (`Rule.tsx:89-91`,
   `Rule.tsx:104-107`, `rule/aether/aether.ts:69-85`), so a late push can move the rule
   back for a moment. This is inferred from the code and not reproduced. Each worker
   push of `position` during a drag is also one undo step (`Rule.tsx:76-79`). The axis
   `bounds` (`axis.ts:165-168`), the canvas `bootstrap` (`Canvas.tsx:189-206`), the chip
   `triggered` (`Chip.tsx:106-107`, `chip.ts:56-57`), the status aggregator `statuses`
   (`aggregator.ts:47-53`), and the Log `wheelPos` and selection (`Log.ts:450`,
   `Base.tsx:298`) have two writers too. The chip acts only on a rising edge
   (`chip.ts:47`), so when a click leaves its status alone, the next click does nothing
   (inferred). Main never reads the axis push, so it is dead code. Two guards defend
   against races that do not occur. `Frame.tsx` keeps `appliedRef` because worker pushes
   "can carry an older view" (`Frame.tsx:272-273`), but the worker writes only
   `loading`, `fetching`, and `breaks` (`LinePlot.ts:184`, `192`). `Measure.tsx` waits
   10 ms for the state to propagate (`Measure.tsx:63-64`), but the worker writes no
   Measure state, and main writes apply at once in the store (`store.ts:498-520`).
   Pointer moves go out one message per event, except through `Cursor.useDrag`, which
   merges them per frame because WebKit sends moves at input rate
   (`lyra/src/cursor/drag.ts:74-76`). Measure sends the raw event point
   (`Measure.tsx:70-71`), while the Frame and the range Provider subtract
   `Canvas.topLeft()` (`Frame.tsx:170`, `Provider.tsx:94`). They agree only because the
   Console canvas sits at the window's top left. `Canvas.topLeft()` finds the canvas
   with a global `document.querySelector` (`Canvas.tsx:243`).
8. **New kinds of views have no base**: the context has no depth buffer
   (`context.ts:56`). Pluto makes no GL textures and no framebuffers, except for the
   Linux bitmap handoff (`context.ts:353`). Nothing finds the mark under the pointer
   except per-view searches. A 3D view, a heatmap, or a dense scatter needs several of
   these.

### 1.4 Platform limits

- **4 WebGL contexts per worker**: WebKit and Chromium keep at most 4 active WebGL
  contexts per worker and drop the oldest at the fifth (WebKit
  `WebGLRenderingContextBase.cpp:200-201`, Chromium
  `webgraphicscontext3d_provider_impl.cc:124-128`). A context per view does not scale.
- **The Console must draw on a PC with no GPU**: virtual machines and some Remote
  Desktop hosts have none. WebGL2 still works there. With the GPU off, Edge 158, the
  engine of the Console's Windows web view, draws WebGL2 through WARP, the Windows
  software renderer (checked on Windows 11 with `--disable-gpu`). Playwright adds
  `--enable-unsafe-swiftshader`, which makes Chromium pick SwiftShader before WARP.
  Chrome does the same from version 141 (blink-dev thread "Intent to Remove: SwiftShader
  Fallback"). Chromium has no software fallback for WebGPU (Chrome 136 WebGPU release
  notes).
- **WebGPU is not on every host**: the Console supports macOS 12 and later
  (`tauri.conf.json:29`), but WKWebView turns WebGPU on by default only from macOS 26
  (`PlatformEnable.h:672`). WebKitGTK, which the Linux Console uses, does not build it
  (`WebKitFeatures.cmake:346`).
- **The launch flags decide the GPU and the timer**: Playwright's default headless shell
  draws WebGL2 on SwiftShader, with no `EXT_disjoint_timer_query_webgl2`. With
  `--use-angle=metal --enable-gpu` on macOS, or `--use-angle=d3d11 --enable-gpu` on
  Windows, Chromium draws on the real GPU and has the timer, on the page and in a worker
  (checked on the Apple M2 Max build bot, and on the Windows station's Intel UHD 770
  over SSH, in session 0). Headless WebKit has no timer. Counts can be checked on any
  host. GPU times need a host with a GPU.

### 1.5 Structure

The audit traced three views from state to pixels: the line plot, the schematic, and the
Log.

1. **`draw2d` is four layers in one package**: `canvas.ts` (1,012 lines) implements the
   whole `OffscreenCanvasRenderingContext2D`, 75 members, and the 22 files that draw
   call at most 41 of them (`canvas.ts:101`). It adds a scale transform done on the CPU,
   a style cache, atlas text, and scissors. `Draw2D` (`index.ts:137`) adds shapes, theme
   defaults and color lookup (`index.ts:230-237`), text, and widgets (`container`,
   `list`, `wrap`). Three of its methods have no caller (`index.ts:315`, `333`, `405`).
   The render context imports the package for the wrapper alone (`context.ts:29`).
2. **Three ways to draw 2D**: through `Draw2D`, through the raw wrapper
   (`value.ts:176`), or through the axis classes, which take the whole render context
   (`vis/axis/canvas.ts:73`).
3. **Each element builds its own `Draw2D`**: 10 call sites construct one per element or
   per draw (for example `axis.ts:153`, `tooltip.ts:150`, `scale.ts:302`,
   `scale.ts:317`), and 13 modules outside the render context read the theme.
4. **No contract for a drawn thing**: a parent calls each child's `render` with props of
   the child's kind. The Diagram's `Element` (`Diagram.ts:30`) and the Table's `Cell`
   (`Table.ts:31`) are two interfaces for one role. Three control components keep an
   empty `render` (`chip.ts:66`, `indicator.ts:59`, `legend.ts:71`). No element can give
   its box before it draws, and damage by element (§4.7) needs that box.
5. **One `render` does five jobs**: the range provider's `render` updates its query
   (`provider.ts:185`), lays out (`provider.ts:206`), hit tests (`provider.ts:241`),
   draws (`provider.ts:249-250`), and sets state (`provider.ts:277-281`). The axis
   (`axis.ts:195`), the value (`value.ts:147`), the tooltip (`tooltip.ts:303`), and the
   Log (`Log.ts:729`) also set state in the middle of a draw. The provider's helper
   `strip.ts` already splits layout, hit test, and drawing into pure functions. It is
   the best pattern in the code today.
6. **Z-order comes from closures**: the plot passes a `raised` array down the tree, and
   children push draws onto it to draw last (`LinePlot.ts:199`, `LinePlot.ts:209`,
   `YAxis.ts:68-92`, `provider.ts:254`). The order of the tree decides what is on top.
7. **Five ways to measure text**: `Draw2D.text` and `wrap`, the glyph atlas
   (`atlas.ts:186`), `text.dimensions` (`dimensions.ts:23`), a fixed 7 px character
   width in the tooltip (`tooltip.ts:37`), and the Log's own character width
   (`Log.ts:211`).
8. **Plot layout crosses threads twice**: the worker measures the axis size and sets it
   as state (`axis.ts:195`). Main adds it to a CSS grid with the label size it measures
   (`Axis.tsx:88-99`, `Axis.tsx:120-121`), and the worker reads the grid back to find
   the plot box (`LinePlot.ts:273`). The range strip height takes the same path
   (`range/Provider.tsx:82`). Thresholds of 2 px and 7 px hide the jitter
   (`axis.ts:49-55`). The x mapping with breaks is a class named `Layout`
   (`lineplot/aether/layout.ts:82`), though it lays nothing out.
9. **A worker module imports a main-thread library**: `diagram/aether/types.ts:12`
   imports `MarkerType` from `@xyflow/react` as a value (`types.ts:59-62`). Lowercase
   namespaces must stay free of React and the DOM (`pluto/AGENTS.md`).
10. **The Log is one 1,054-line class**: it stores, lays out, draws, scrolls, selects,
    and sets state (`Log.ts:729`).

## 2 Vocabulary

- **View**: one visualization that draws into a region of the window canvases, such as a
  line plot, the canvas values of a schematic, or a 3D scene.
- **Region**: the box of a view, in canvas pixels.
- **Element**: one drawn thing in a view, such as a line, a rule, an axis, a range
  strip, a tooltip, or a schematic value. The Diagram uses the word today
  (`Diagram.ts:30`).
- **Layout**: the step where an element computes what it will draw, as plain data with a
  box. Also the data it returns.
- **Draw**: the step where an element draws its layout.
- **Pass**: one step of a view's draw order, such as data, then annotations, then tools.
- **`draw2d.Canvas`**: the object an element draws through on one 2D canvas, as Skia's
  `SkCanvas` and Flutter's `Canvas` are.
- **Coordinates**: the object that maps a view's data to canvas pixels and back.
- **Damage**: the boxes of a canvas that the loop clears and redraws in a frame.
- **Request**: a view's ask to draw in the next frame (`render.Request`, `loop.ts`).
- **Render stats**: counts and times per frame and per request.
- **View target**: a GL framebuffer that one view draws into before the loop copies it
  to the window canvas.
- **Composite**: the copy of a view target's texture into the view's region.
- **Floating origin**: positions sent to the GPU as small offsets from an origin near
  the camera, which the CPU tracks in float64.

## 3 Principles

This RFC relies on all seven architecture principles: 1 (narrow, one-way boundaries), 2
(deep modules), 3 (composition), 4 (complexity away from callers), 5 (seams where both
sides are deepest), 6 (an interface needs more than one real implementation), and 7 (a
module with no good name is cut wrong).

1. **Measure before and after**: each phase reports render stats before and after, and a
   count that grows fails a spec.
2. **The worker owns what grows with data**: pixels that move with data or time, and
   work whose cost grows with sample count, update rate, or mark count, go on the
   worker. Main owns the DOM, editing, focus, text input, and accessibility (§4.10).
3. **One GL context per worker**: no view gets its own context. A view that needs depth,
   a cache, or a library that owns GL state gets a view target.
4. **The loop owns the frame**: the loop decides what to clear, in what order, and
   within what budget. Views draw; they do not erase.
5. **No frame without a change**: the loop sleeps when no request is pending.
6. **WebGL2 is the backend**: it is the one GPU API with a software fallback, so views
   draw on a PC with no GPU (§1.4). No second backend and no layer that hides the GL.
7. **Code lands with its first caller**: engine parts for a new kind of view land in the
   PR of the first view that uses them.
8. **Layers import downward**: each package sits on one layer of §4.1 and imports only
   the layers below it.
9. **The draw step has no side effects**: layout computes, the draw step only draws, and
   every side effect (state for main, a query, a frame request) happens after the frame.

## 4 Design

### 4.0 Patterns

| Pattern                                     | Verdict | Where                                   |
| ------------------------------------------- | ------- | --------------------------------------- |
| One canvas stack and context per window     | Conform | §1.1, §1.4                              |
| Three layers: lower2d, gl, upper2d          | Conform | Text above and below lines stays        |
| Immediate mode: a request redraws a view    | Extend  | Element damage §4.7, targets §4.12      |
| Each view erases in a cleanup               | Replace | §4.7                                    |
| `requestAnimationFrame` every frame         | Replace | §4.6                                    |
| Wide lines as instanced strips              | Replace | §4.8                                    |
| Programs cached per feature on the context  | Conform | New primitives follow `line.ts:311-331` |
| Worker and main split by thread             | Extend  | The rule in §4.10                       |
| An Aether leaf for each drawn thing         | Conform | §4.4                                    |
| Pure layout and draw functions (`strip.ts`) | Extend  | Every element, §4.4                     |
| `render` with props of each child's kind    | Replace | The element contract, §4.4              |
| `draw2d`: wrapper, shapes, theme, widgets   | Replace | One `draw2d.Canvas`, §4.2               |
| `raised` closures for z-order               | Replace | Passes, §4.5                            |
| State set during a draw                     | Replace | `afterDraw`, §4.4                       |
| Plot grid on main from worker sizes         | Replace | Frame layout on the worker, §4.5        |

### 4.1 Layers

Each package sits on one layer and imports only the layers below it (principle 8). The
table lists the layers from the top.

| Layer    | Packages                                                             | Owns                                                  |
| -------- | -------------------------------------------------------------------- | ----------------------------------------------------- |
| Views    | `lineplot`, `vis/diagram`, `table`, `log`                            | Region, coordinates, request, passes, pointer, output |
| Elements | the `aether` folder of each drawn thing                              | Layout, hit, draw, and the effects after the frame    |
| Parts    | `vis/axis`, `vis/grid`, `vis/scene`, plot coordinates, the list card | Shared work that draws only when an element calls it  |
| Render   | `vis/render`                                                         | Canvases, each `draw2d.Canvas`, GL programs, the loop |
| Draw 2D  | `vis/draw2d`                                                         | One 2D context: pixels, transform, styles, scissor    |
| Text     | `text`                                                               | Fonts, measure, wrap, truncate, the glyph atlas       |

The lower three layers hold mechanism and know no data and no colors. The render context
reads the theme only to clear the glyph atlas when the fonts change
(`context.ts:233-236`). The render context stays the surface: canvases, the GL context,
one `draw2d.Canvas` per 2D canvas, device pixel ratio, resize, loss and restore, and
view targets (§4.12). The loop owns the frame (§4.6). Scissor and erase leave the
context: scissor goes to `draw2d.Canvas`, and erase becomes damage. A worker module
imports no React and no DOM library, so the xyflow import in the Diagram's worker types
moves to its main-thread side.

A part that a view's elements share lives in its own module, which imports no element.
`lineplot/aether` imports its children today (`LinePlot.ts:26-28`, `XAxis.ts:22`), so a
part placed there gives a cycle as soon as a child imports it. This holds for the plot
coordinates (§4.3) and the list card (§4.2).

### 4.2 One class for 2D drawing

`draw2d` keeps one class, `draw2d.Canvas`, made from today's wrapper (`canvas.ts:101`).
It owns what every 2D draw needs: device pixels, the transform, the style cache,
scissors, and text through the atlas. It stops implementing
`OffscreenCanvasRenderingContext2D`, so it exposes only what drawing code calls (41 of
75 members at most), plus four shapes from `Draw2D`: `line`, `rule`, `circle`, and `box`
(today `container` and `border`). It takes no theme. The caller passes colors and fonts.

The transform becomes one value that an element sets, through the context's own
`setTransform`. Today `applyScale` returns a new wrapper that scales each point on the
CPU (`canvas.ts:215`), so text stays upright under a flipped scale. No caller flips: the
five callers pass the schematic viewport, one zoom for both axes and a pan
(`value.ts:176`, `stringValue.ts:104`, `gauge.ts:167`, `scale.ts:302`, `scale.ts:317`).
The atlas still picks its glyph scale from the zoom. Specs pin the pixels of a zoomed
value before and after the change.

The rest of `Draw2D` moves to its callers:

- **Text**: `text` measures, wraps, and truncates, with the atlas behind it. The
  tooltip's 7 px character width and the Log's own measure go.
- **Theme defaults**: an element reads its colors and fonts from the theme in its draw
  context (§4.4), not from defaults inside `draw2d.Canvas` (`index.ts:230-237`).
- **The list card**: `list` has two callers, the tooltip and the range strip, so it
  moves to its own module in `lineplot`, beside them (§4.1).
- **Dead methods**: `textContainer`, `spacedTextDrawF`, and `drawTextInCenter` go.

The render context builds each `draw2d.Canvas` once, as it builds the wrapper today
(`context.ts:176-186`), and resets it on 2D restore (`context.ts:311-326`). No element
constructs one. All elements on a canvas share it, so the view resets its transform and
clip after each element. The reset goes through `draw2d.Canvas`, which owns the style
cache, as its `restore` clears the cache today (`canvas.ts:681-693`). The name `Draw2D`
says nothing about what the class protects (principle 7), and after the split each part
has a name that does. The class keeps the name the code already gives the wrapper: its
file is `canvas.ts`, and its test double is `RecordingCanvas` (`Recorder.ts:72`). Skia
(`SkCanvas`), Flutter, and Android give this object the same name. This RFC says "draw",
not "paint", because `Paint` already names the stroke and fill of a custom symbol
(`custom/paint.ts`).

As built in phase 10 (2026-12-09, decided in the build, not by the author):
`draw2d.Canvas` also draws `text` through the atlas, so 17 call sites share one copy of
its alignment and fade, and `text` truncates once a caller needs it.

### 4.3 Coordinates

A view owns one coordinates object and passes it to its elements. It holds the region,
maps data to canvas pixels and back, and knows the breaks. Today the plot passes these
facts as separate props, and each element combines them itself (`measure.ts:137`).

- **The plot**: `lineplot.Coordinates` holds the x mapping with its breaks, each y
  scale, and the region. The x mapping is the class named `Layout` today
  (`lineplot/aether/layout.ts:82`), so it takes the name of what it is, and "layout"
  keeps one meaning. It moves to its own module, so the plot's elements import it with
  no cycle (§4.1). The line stays free of the plot: its y axis gives it a plain
  `scale.XY` and region, as today (`line.ts:144-151`).
- **The schematic**: the viewport, a zoom and a pan (`scale.XY` today).

Both stay concrete classes. A shared interface waits for a consumer that takes two
kinds, such as picking across a 3D view and a plot (principle 6). ECharts gives each
chart a `CoordinateSystem` (`dataToPoint`, `pointToData`, and `containPoint`,
`CoordinateSystem.ts:148`, `179`, `186`), and deck.gl a `Viewport` (`project`,
`unproject`, and `containsPixel`, `viewport.ts:371`, `390`, `496`).

### 4.4 Elements

An element stays an Aether leaf. Its state is the configuration main sends, and it
subscribes to its data in `afterUpdate`, as today. The frame changes: a view takes each
element through four steps, and each step has one job.

```
loop frame ──► view
                1. layout   element.layout(ctx) ──► plain data with a box
                2. hit      pointer ──► element.hit(layout), topmost pass first
                3. draw     for each pass in order: element.draw(layout, ctx)
                4. after    element.afterDraw(layout): state for main, queries,
                            the next frame request
```

```ts
interface Element<C extends LayoutContext, L extends { box: box.Box }> {
  readonly passes: readonly Pass[];
  layout(ctx: C): L;
  hit?(layout: L, point: xy.XY): Hit | null;
  draw(layout: L, ctx: DrawContext): void;
  afterDraw?(layout: L): void;
}
```

`render` defines the base `LayoutContext`, and each view extends it with its own
coordinates, so `render` imports no view (§4.1).

- **`layout`**: reads data on the worker, and computes positions, sizes, and text. Its
  context holds the region, the coordinates, the theme, the text service, the time, and
  the pointer, so a spec can fix each input. It sets no state. It starts no query, with
  one exception: a series source read with the view of the frame (the x bounds and the
  point count of a line) goes through the source's cache, and starts a fetch only when
  the source does not hold the data for that view.
- **`hit`**: returns what is under the point, such as a range bar. Only elements that
  react to the pointer have it.
- **`draw`**: draws the layout in the pass its context names, with the 2D canvases, the
  GL context, the theme, and the element's own hit. It reads nothing else.
- **`afterDraw`**: holds the side effects that `render` holds today: the axis size, the
  value width, the hovered bar, and the range query (`provider.ts:185`). Aether sends
  state once per microtask (`message.ts:154`), so state set after the frame reaches main
  in the same message as state set during it.
- **Errors**: the view catches each element's error on its own, so one failing element
  does not stop the rest. Today one throw stops every later child of the Diagram
  (`Diagram.ts:85`).
- **The box**: gives the loop damage by element (§4.7) and the view its hit order. It
  holds every pixel the element draws, overscan included: the value draws its background
  past `state.box` today, by its width and overscan (`value.ts:203-212`).
- **The layout data**: holds references and scalars, never a copy of sample data. A
  line's layout holds its reduced draw operations and its scales, not its series.

As built in phase 11 (PR #10695, 2026-12-09, decided in the build, not by the author): a
layout holds no box yet. The box comes with element damage in phase 15, its first user.
`Line.layout` reads the line's series sources with the view of the frame, so the reads
stay in the layout by the exception above. SY-7563 moves the line's state writes and the
zoom settle timer to `Line.afterDraw`.

As built in phase 15 (PR #10822, 2026-12-09, decided in the build, not by the author):
only a layout that a view draws by damage has a box, `render.BoxedLayout`. The Diagram
and the Table draw by damage, and the line plot keeps whole damage (§4.7), so its
elements carry no box that no code reads. A requestor takes `(reason, priority?)`, and
phase 14 (PR #10792) adds the priority (§4.6). `useRequestor(ctx, key)` binds the
element key when the requestor is made, and the view's handler, `render.Controller`,
takes `(reason, priority?, key?)`. A bound key cannot be passed wrong.

The Aether tree keeps its shape. An element keeps its schema, `afterUpdate`,
`afterDelete`, and registry entry, and main sends it the same state. A composite stays a
composite: the y axis keeps its lines and rules as children. Its `layout` adds what they
share, its y scale, to the context, lays out each child, and returns its own layout with
theirs. The view then draws every layout by pass. Today the composite calls each child's
`render` with props of that child's kind instead (`YAxis.ts:68-92`).

`strip.ts` is the precedent: its `layout`, `hitTest`, and draw functions are pure. Each
element keeps its pure functions in a file like it. A spec tests layout with plain
inputs and drawing with the recording canvas (`testutil/Recorder.ts`), with no Aether
tree and no GL. The Diagram's `Element` and the Table's `Cell` become this one contract,
`render.Element`, beside `render.Request`. A component that draws nothing does not
implement it (`chip.ts:66`, `indicator.ts:59`, `legend.ts:71`). An element draws only
when its view draws it. Four elements draw themselves when they find no view
(`value.ts:124-127`, `gauge.ts:162`, `scale.ts:198`, `stringValue.ts:91`). Every caller
of their hooks is a schematic symbol or a table cell, so phase 12 first checks whether
any mount, such as a symbol preview, reaches that path.

Prior art splits the frame the same way. deck.gl separates `updateState` from `draw` and
`getPickingInfo` (`layer.ts:821`, `layer.ts:883`, `layer.ts:891`). Perfetto hands each
track a render context with its size, time scale, and colors (`track.ts:104-139`).
tldraw keeps a shape's geometry, with bounds and hit tests, apart from its drawing
(`ShapeUtil.ts:228`, `ShapeUtil.ts:236`, `Geometry2d.ts:102`, `Geometry2d.ts:335`). The
contract keeps immediate mode: a frame lays out what it redraws, and the Aether tree
stays the only retained tree (§6).

### 4.5 Views

A view owns its region, its coordinates, its request to the loop, its draw order, its
pointer input, and its outputs to main. It takes its elements through §4.4 each frame.

**Draw order is a list of passes.** Each element names the passes it draws in, and the
view draws them in order. A request names its canvases, as today, and the view draws
only the passes on those canvases, so a tool frame still draws only `upper2d`
(`LinePlot.ts:331-341`). The plot's passes:

| Pass          | Canvas    | Elements                         |
| ------------- | --------- | -------------------------------- |
| Axes          | `lower2d` | Grid lines, ticks, tick labels   |
| Lines         | `gl`      | Lines                            |
| Raised lines  | `gl`      | Lines marked raised              |
| Annotations   | `upper2d` | Rules, range strips, axis breaks |
| Range tooltip | `upper2d` | The tooltip of the hovered range |
| Tools         | `upper2d` | Tooltip, measure                 |

The passes replace the `raised` closures. The tree no longer decides what is on top.
Inside one pass, elements draw in tree order, so the order stays the same from frame to
frame. uPlot draws in fixed phases the same way: clear, axes, series, then hooks.

As built in phase 11 (PR #10695, 2026-12-09, decided in the build, not by the author):
the plot draws nine passes, with annotations split into rules, range strips, and breaks,
and tools into the tooltip and the measure.

As built for issue #15417 (2027-01-01, decided in the build, not by the author): a
fourth canvas, `overlay2d`, is above the legend and the rule labels, which the page
draws. It holds the range tooltip, the list of the tooltip, and the labels of the
measure. The crosshair, the dots, and the lines of the measure stay on `upper2d`, under
the legend. A tool frame draws both canvases. §4.0 kept three layers, but no order of
three puts a tooltip over the legend and a rule under it.

As built in PR #11037 (2026-12-10, decided in the build): `hit` takes the pass it is
asked in, and the view asks each element once in each of its passes. The x axis hits its
break marks in the axes pass and the band of each closed break in the breaks pass, above
the range strips. A click on the x1 ticks opens or closes the break that the worker
found, and a click on the plot or a range strip only opens it. The measure has no hit,
by design: it takes only the clicks that no hit took, and places a point at the nearest
value. A hit on the measure would take a click on a band from the break, and a click on
a band opens the break in every plot mode (`docs/agents/ux/plots.md:41`).

**The pointer goes to the topmost hit.** The pointer channel of §4.11 reaches the view
once per frame. The view puts the point in each layout context, then asks `hit` from the
top pass down, and inside a pass in reverse tree order, so the element drawn on top asks
first. It gives the first hit to its element only. Today each tool gets the cursor as
its own state field from main (`Frame.tsx:170`, `Provider.tsx:94`), and two tools under
one point both react.

**Main keeps the outer frame, and the worker sizes the inside.** Main keeps the title,
the legend, and any DOM control in CSS, so each can wrap, animate, and size itself from
its content and its space. Main gives the worker the box that is left, as it gives the
canvas size today (`Frame.tsx:266-270`). Inside that box, the worker sizes the tick
areas, the axis label tracks, and the range strip, and computes the plot box, in one
layout step, as uPlot sizes its axes in one function (`uPlot.js:1024-1160`). The axis
label text is already worker state (`axis.ts:44`), so the worker measures it with the
same text code that main uses today (`Axis.tsx:115-131`). The worker sends the track
sizes to main, and main keeps its CSS grid with those tracks and a flexible plot track
(`Frame.tsx:537-562`). A tick label that grows moves the plot box in the same frame, and
the size thresholds go (`axis.ts:49-55`). The grid code (`vis/grid`) works on both
threads, so it moves with the work.

As built in phase 16 (PR #10804, 2026-12-09, decided in the build, not by the author):
the title stays a row of main's grid, and main sends the worker the frame box less the
title, so the DOM, the four `--pluto-line-plot-*` variables, and the drop highlights
stay as today. The worker lays out with the last tracks, and lays out once more when the
plot box moves, in place of uPlot's ordered steps. A frame where the strip and a y tick
width change at once can take one more frame. A track shrinks only past 7 px, so a small
label change does not move the plot box.

The DOM keeps CSS layout everywhere. A part in the outer frame sizes itself from its
content. A part in a track of the inner grid, such as an axis label, gets its place from
CSS, so it follows a resize at once, as today. Two things change. A track that changes
size moves its DOM part one message after the canvas, as the rule tag moves today
(`Rule.tsx:117`). And a DOM part in a track cannot size the track from its CSS content;
the worker measures it. Every track of today's grid is already a pixel size from code,
and the legend floats over the plot in its own box (`legend/Container.tsx:57`), so the
change gives up no layout that the frame uses.

**The Log splits the same way.** Its 1,054 lines become a line store, a layout of the
visible lines, a draw step, and input (scroll and selection), each in its own file, with
text from `text`. Phase 17 splits the Log as `main` has it, and leaves out Log features
that exist only in open PRs.

### 4.6 The frame

```
loop.set(request) ──► pending ──► one frame:
                                   1. order: high, then low by age
                                   2. for each request in order: clear its damage,
                                      then draw it and the views its damage meets
                                   3. stop taking low requests past the budget
                                   4. composite view targets
                                   5. flush and record stats
                                   6. sleep when nothing is pending
```

A request keeps its key, render, priority, and canvases, and adds its `region`. The loop
keeps the last region and render of each view, so it can clear a deleted view and redraw
a view that a neighbor's damage touched. High requests always draw. Low requests draw
until the frame's CPU time passes a budget, and the rest move to the next frame ahead of
new ones. The loop clears a request's damage only in the frame that draws it, so a
request that moves keeps its old pixels for one frame and never shows a blank region.
Today two plots take 5.0 to 7.9 ms, so a window with eight plots can pass a frame on an
M3 Max (inferred, not measured). The budget keeps pointer feedback at frame rate while
data views share the remaining time. When a frame ends with nothing pending, the loop
stops calling `requestAnimationFrame`, and the next `set` starts it. On the bitmap
handoff (Tauri on Linux), a canvas held back while a bitmap is in flight counts as
pending (`context.ts:387`), so it still posts. MapLibre (`map.ts:4725-4743`) and
Perfetto (`raf_scheduler.ts:66-75`) ask for a frame only when something changed, the
same way. luma.gl and deck.gl differ on purpose: they ask for a frame every frame and
skip the draw when nothing changed (`animation-loop.ts:379-385`, `deck.ts:734-740`), so
an idle page still wakes 60 times a second.

As built in phases 13 and 14 (PRs #10784 and #10792, 2026-12-09, decided in the build,
not by the author): a frame first picks its requests, then clears all of their damage,
then draws them. It takes every high request, every redraw a removal forces, and low
requests by age while the predicted start of the next one stays under the budget, at
least one. The prediction is each key's last measured render time, so a key whose cost
grows can pass the budget for one frame. A clock check during the draws would stop after
the clears and leave a blank region. Each request is timed on every frame. A "data"
reason is low; "layout" and "tool" are high. A requestor can ask for low priority with
any reason. The range strip's timer and its loads do, because no input made the change.
The budget is 0.75 of the display's frame interval: the shortest gap between the
`requestAnimationFrame` timestamps of two frames in a row, capped at 60 Hz, and 120 Hz
until the first gap. A gap counts only when the frame before it asked for the next one
and ended within the interval, so a CPU-bound or idle stretch cannot grow the budget. A
gap counts toward a rise only when the frame before it ended in the first half of the
gap, and once the loop has learned an interval, a gap longer than two 60 Hz frames never
counts. Each second, the loop learns the interval again from the gaps that counted, so
the budget rises when a window moves to a slower display. A shorter gap lowers the
interval at once. While the interval is longer than 120 Hz, one frame per second takes
the 120 Hz budget. Under load on a faster display, a full budget misses each refresh and
every gap reads as 60 Hz; the short frame ends in time, so the loop sees the real
interval within a second, as when a window moves to a faster display. At 60 Hz this
costs under 1% of the data draws. A fixed 8 ms left the worker idle for about 10 ms of
each 60 Hz frame: in WebKit, with eight live plots, the new budget raises each plot's
draws from 18 to 29 per second for 4.6 ms more time from event to draw (browser bench,
contend case, 2026-12-10).

### 4.7 Damage instead of erase

The loop clears, and views only draw. A request's damage defaults to its whole region,
plus the overscan the view declares today (`clearOverScan`). The loop clears it only on
the canvases the request names, so a view can no longer clear a canvas it does not draw
on, or forget to clear one it does.

A composite view can pass smaller damage: the layout boxes of the elements that changed
(§4.4). An element's damage holds its last drawn box and its new box, so a value that
shrinks or moves leaves no old pixels. The view keeps each element's last box, and a
deleted element damages its last box. The schematic and the Table pass the box of each
changed value, and redraw only the elements that meet the damage, under a scissor. A
line plot keeps whole-region damage, because a live plot moves every pixel each frame.
The loop reads a request's damage at frame time, through a function, so a change after
the request still counts. It clears and clips with one path of at most 5 boxes; more
boxes merge into their bounds. The per-view erase cleanups, the Diagram's black fill,
and the Table's GL erase go away (§4.14).

### 4.8 Lines

Each segment between two samples becomes one instance of a 4-corner quad, drawn as a
triangle strip. The vertex shader builds the quad in device pixels: it runs along the
segment and reaches past each sample by half the width, so the quads of neighbor
segments overlap at each join and turn. Each instance reads only its two samples: the x
and y buffers bind twice, the second time one sample later, so the series buffers stay
as they upload today. No instance reads a neighbor sample, so no read goes past the end
of a buffer, and no path needs the padded copy that deck.gl
(`path-layer-vertex.glsl.ts:143-162`) and regl-line2d make for their joins. The shader
takes the direction of a segment from the difference of its two samples, so a segment
between two equal samples has zero length and draws nothing.

The fragment shader writes one opaque color (`frag.glsl`), and the line program draws
with no blending (`GLProgram.bindState` in `line.ts`). A faded or translucent line draws
as its color over the background of the plot, as it does today. With no blending, the
GPU keeps its hidden-surface removal. The canvas multisamples, as it does today, so the
shader does no edge smoothing.

The width is `max((3w × dpr + 5) / 8, 1)` device pixels for a `strokeWidth` of `w`
(`lineWidth` in `line.ts`): three eighths of the stroke width plus five eighths of a
device pixel, and never less than one. Today the width is in clip units,
`1 / (5000 × aspect)` (`line.ts:804-808`), so it changes with the canvas height and
ignores the device pixel ratio. The new rule gives today's width on a canvas 900 px
tall, and keeps that width on every canvas size. The canvas covers the whole Console
window, so the window is 900 px tall too. The bridges between series and the segments of
each live tail (§4.9) draw as the same quads, from one buffer that the line fills each
frame (`bridgeVertices` in `draw.ts`, `GLProgram.bridges` in `line.ts`), so they keep
the line width. Each stretch of finite samples still draws as its own call (`finiteRuns`
in `draw.ts`, through `GLProgram.draw`), so no quad reaches across a non-finite sample,
a gap, or the end of an operation.

Each program gets one vertex array object. It holds the corner attribute and the enabled
instanced attributes, and each draw points x and y at its stretch, because the offset
changes per stretch and WebGL2 has no base instance. Fixed `layout(location = N)` in the
shaders replaces the attribute lookups. Vertex work falls from `5 × ceil(w)` copies of
each sample to one quad per segment. The 1-instance numbers in §1.2 (0.84 to 0.90 ms)
are the floor to expect; the measured result goes in the phase's PR. Lines keep their
opaque color, their edges, and joins that the overlap fills. Only the width changes, and
it no longer changes with the canvas. The dev Console shows the result in light and
dark, beside `main` at the same size, before the PR opens.

As built in phase 4 (PR #10585, 2026-12-09, decided in the build, not by the author): an
earlier draft of this section drew round capsules with an edge that smoothed over one
device pixel, through premultiplied alpha blending. The overlap of the capsules blended
each edge pixel twice at every sample. Every blended design measured slower than `main`,
because blending turns off the GPU's hidden-surface removal. The build draws the opaque
quads above, and its width rule matches `main` on a canvas 900 px tall. The citations of
the build in this section name symbols in the code as built through phase 17 (PR
#10939). The citations of today's code stay at the audit commit (§1.0).

### 4.9 The live path

- **A tail with no GL buffer**: a line draws one draw operation for each stretch where
  its x and y series overlap (`draw.ts:34-55`). Each operation reduces its complete
  groups into a series that grows, and rebuilds its last, partial group (the tail) as a
  new series with new GL buffers each frame (`reduce.ts:313-326`). A tail holds 3 points
  at most, so it stays on the CPU: its segments go into the line's per-frame segment
  buffer with the bridges, and a tail owns no GL buffer. A non-finite sample still
  splits an operation into stretches (`draw.ts:61-78`).
- **One telemetry read per line per frame**: the line reads its series once and passes
  them to each draw. Phase 11 does this, because the reads split between bounds (layout)
  and render (draw).
- **Ticks cached by step**: a time axis computes its tick step from span and size, and
  keeps it while both stay the same. Today the step can flip between two values as a
  live domain moves (`ticks.ts:137-141`). Ticks are multiples of the step inside the
  domain, in local time for steps of 1 h and longer, as d3 aligns them today. Each label
  is cached by its tick time, so a moving domain reuses all but the new ticks. As built
  in phase 6 (2026-12-08, decided in the build, not by the author): labels are not
  cached, because building a label costs less than a lookup.

### 4.10 Where work lives

| Work                                                   | Thread | Why                           |
| ------------------------------------------------------ | ------ | ----------------------------- |
| Lines, values, tooltips, heatmaps, 3D scenes           | Worker | They change with data or time |
| Reduction, tick and mark layout, hit tests on data     | Worker | The cost grows with data      |
| Text that labels data (ticks, values)                  | Worker | It moves with the data        |
| Schematic symbols, pipes, and handles                  | Main   | Editing, focus, CSS themes    |
| Menus, legends, forms, and other controls              | Main   | DOM, focus, accessibility     |
| Pointer, key, and focus events                         | Main   | They arrive there; forwarded  |
| Geometry main needs to place DOM (axis size, rule tag) | Worker | One writer per field          |
| Inside the plot frame: ticks, label slots, plot box    | Worker | Most of its inputs are there  |
| The outer frame: title, legend, DOM controls           | Main   | CSS sizes and animates them   |

The test for new work: when its cost grows with data size or update rate, it goes on the
worker. When it needs the DOM, focus, or text input, it goes on main. When it needs
both, the worker draws and main hosts the control.

### 4.11 Input and one writer per field

A field that only one thread writes cannot go back to an old value: `postMessage`
delivers in order, and each side merges only the fields that changed (`delta.ts`). So no
message gets a sequence number. The rule gets one writer for each of its fields. In
specs, the store flags a field that both threads write, through a constructor option
that is off in the product, so other cases show before they ship. `appliedRef` stays as
the newest view for code after an `await`, with a correct comment. A spec reproduces
what the 10 ms Measure wait guards before the wait goes. Phase 8 adds no message and no
work per message, and the rule fix removes the echo that main sends back for each worker
push of `position`.

Pointer input goes on one channel per canvas. The channel is an Aether leaf under the
canvas that only main writes, through `Aether.useLifecycle`, which sends state without a
React render (`main.tsx:126`). It adds no transport beside Aether. Down, up, wheel, and
leave go at once, as today. Moves merge to one per frame, as `Cursor.useDrag` does, and
the last move flushes before the up (`drag.ts:102-107`). Every point is in canvas
pixels. The channel reads the canvas box at most once per frame, not once per event
through a global query (`Canvas.tsx:243-244`).

As built in phase 17 (PR #10939, 2026-12-10, decided in the build, not by the author):
the Log sends press, drag, release, and wheel to the worker as Aether method calls, not
on this channel. The channel keeps one point per frame, so it would drop events, and
method calls keep their order with state updates.

As built in SY-7571 (PR #11056, 2026-12-12, decided in the build, not by the author): a
click on a line plot acts on the hit of its own press. On each press of the primary
pointer, the plot frame calls the Aether method `pick` with the press point, and the
worker hit-tests the entries of the frame it drew last at that point (`render.findHit`).
A press counter on this channel was the other option. It fails as the hover does: the
release and the leave overwrite the press before the worker draws.

Today each pan move runs a full state parse, a delta, a `postMessage`, and a React
render on main (`store.ts:498-520`), so the work grows with the input rate. Merged, it
grows with the frame rate, which helps most on a slow machine. The trade: a move can
wait up to one frame before it is sent. Phase 9 merges only after the bench of phase 7
shows that its event-to-draw time and main-thread time are no worse than `main`. If the
wait shows, the first move of each frame goes at once and only later moves merge.

### 4.12 View targets and 3D

A view that needs depth, a cached image, or a library that owns GL state asks the render
context for a view target: a framebuffer with a color texture and, when asked, a depth
buffer, sized to the region at device pixels. The context rebuilds it on resize and on
context restore (`onRestore`, `line.ts:324`), and deletes it with the view. The view
draws into its target only when its content changes. Each frame that damages the region,
the loop composites the texture with one quad. A 1000 × 600 px region at DPR 2 costs
about 19 MB of GPU memory with depth.

The 3D host attaches three.js to the shared context
(`new WebGLRenderer({ canvas, context })`). Before each three.js draw, the host calls
`resetState()`, so three.js reads the real GL state. After it, the host restores Pluto's
state, because the reset binds the default framebuffer and sets a full-canvas viewport
and scissor (`WebGLState.js`, `reset`). On the bitmap handoff (Tauri on Linux), Pluto
draws into a multisampled back buffer (`context.ts:356`, `context.ts:404`), so the
restore and the composite bind that buffer, not the default framebuffer. Pluto's line
draws keep their state in vertex array objects (§4.8), so state that three.js leaves
behind cannot reach them. The worker loads three.js (195 kB gzip) only when the first 3D
view mounts.

Positions use a floating origin. three.js builds each model-view matrix in float64 on
the CPU (`Matrix4.elements` is a JavaScript array) and sends float32 to the GPU, so the
large terms cancel before the cast. Vertex data stays float32 relative to each object's
origin. Float32 steps are 0.5 m at a low Earth orbit radius and 4 m at geostationary
radius: enough for a whole orbit, so a close view of a vehicle gives the vehicle its own
object origin. Times shift to the view's time origin before the cast, as
`Series.convert` does with `sampleOffset` (`series.ts:642-648`). Picking draws ids to a
small target on demand and reads the pixel back without a stall, through a pixel pack
buffer and a fence. Cesium, deck.gl, Rerun, and Lichtblick pick by color id.

### 4.13 Measurement

The loop records render stats for each frame (CPU time, requests drawn and moved) and
each request (CPU time, draws, vertices, buffer uploads and bytes, buffers created and
deleted, and 2D text calls), and each pass of a view (CPU time and 2D text calls), so
the cost of the axes shows apart from the lines. Draw counts increment in Pluto's own
draw helpers. Uploads happen in `x`, in `Series.updateGLBuffer` (`series.ts:992-1036`),
through the narrow `GLBufferController` that the render context passes today
(`gl.ts:13`, `line.ts:665-666`). The render context passes a controller that counts the
creates, uploads, bytes, and deletes instead. Nothing wraps the full GL context, and `x`
does not change. Where the timer extension exists, the loop samples GPU time on one
frame in 60 (`vis/render/gpu.ts`). Each frame record keeps its start time and the
request kinds it drew, so the bench can time an input event to the frame that drew it:
Event Timing cannot see a worker canvas. An Aether invoke returns the stats. The stats
replace the unused instrumentation field (`loop.ts:100`).

Specs pin the counts per frame, through the recording GL, for a live and a static plot
at 1, 10, and 50 lines, a schematic with 100 values where one changes, and a table.
Counts are exact, so the pins hold on any host, inside the unit spec job that exists.
Each spec draws a few frames of fixed data and asserts no time and no frame rate, so a
slow CI runner changes only how long the spec takes. Each phase updates the pins in its
own PR, so the diff shows its effect.

A browser bench drives the same cases on a real GPU and compares a branch with `main`.
It drives them again on a software renderer (SwiftShader on macOS, WARP on Windows, with
`--disable-gpu` and without Playwright's SwiftShader flag), because a PC with no GPU
draws every pixel on the CPU (§1.4). The bench is a Playwright driver in `pluto/bench`
that loads the two builds in two pages: one Vitest process cannot load two builds of
Pluto. It alternates the two arms on one host, as Tachometer does (`README.md:65`,
`90`), and records one median per measure per pass. A Mann-Whitney U test and a
bootstrap interval on the ratio of medians decide the result. It stores no baseline.

Two machines that exist time the bench on demand, with the GPU flags of §1.4: the macOS
build bot (Apple M2 Max) and the Windows hardware station (Intel UHD 770). No CI job
times it. On the build bot it waits for idle CI runners and drops a pass with load above
the core count. Windows reports no load average, so on the station it drops a pass when
CPU busy before or after is above a bar that the first check sets. On the station it
stays out of the nightly hardware CI window. Its first comparison is `main` against
itself: when that shows a false difference above 5%, the bench moves to a quiet host. As
built in phase 7 (2026-12-09, decided in the build, not by the author): the bar is 10%,
the bar for a change, because a smaller false difference changes no result.

### 4.14 Kill list

| Removed                                                        | Where                                                                           | Phase |
| -------------------------------------------------------------- | ------------------------------------------------------------------------------- | ----- |
| Unused loop instrumentation field                              | `loop.ts:100`, `loop.ts:117`                                                    | 1     |
| Diagram and Table 1 s repaint timers                           | `Schematic.tsx:131`, `Diagram.ts:56`, `Table.ts:54`                             | 3     |
| `requestAnimationFrame` while idle                             | `loop.ts:198-200`                                                               | 3     |
| The `range-annotation` type, created by nothing                | `lineplot/range/aether/annotation.ts`                                           | 3     |
| Two `HOVER_DISTANCE` constants with two meanings               | `line.ts:787`, `tooltip.ts:56`                                                  | 3     |
| The debug object built on each plot render                     | `LinePlot.ts:291`                                                               | 3     |
| Instanced width, `THICKNESS_DIVISOR`, translation buffer cache | `line.ts:173-181`, `line.ts:804-808`                                            | 4     |
| A GL buffer per live tail                                      | `reduce.ts:313-326`                                                             | 5     |
| Attribute lookups per draw                                     | `line.ts:242`, `line.ts:295`                                                    | 4     |
| Three `Draw2D` methods with no caller                          | `index.ts:315`, `index.ts:333`, `index.ts:405`                                  | 3     |
| The value import of `@xyflow/react` in a worker module         | `diagram/aether/types.ts:12`, `types.ts:59-62`                                  | 3     |
| The 10 ms Measure wait, once a spec shows what it guards       | `Measure.tsx:63-64`                                                             | 8     |
| The axis bounds push, its throttle, `autoBoundUpdateInterval`  | `axis.ts:42`, `axis.ts:165-168`, `axis.ts:237-243`                              | 8     |
| The chip's `triggered` toggle                                  | `Chip.tsx:106-107`, `chip.ts:47`                                                | 8     |
| Canvas wrapper members no drawing code calls (34 or more)      | `canvas.ts:101`                                                                 | 10    |
| The CPU transform and `applyScale`                             | `canvas.ts:215`                                                                 | 10    |
| A `Draw2D` built per element, theme defaults in `Draw2D`       | `axis.ts:153` and 9 more, `index.ts:230-237`                                    | 10    |
| The tooltip's fixed character width                            | `tooltip.ts:37`                                                                 | 10    |
| The measure tool's 8 px character widths and 150 px label      | `measure.ts:106-107`, `measure.ts:645`                                          | 10    |
| Raw `measureText` in the range strip tooltip                   | `strip.ts:515-517`                                                              | 10    |
| `raised` closures                                              | `LinePlot.ts:199`, `YAxis.ts:68-92`, `provider.ts:254`                          | 11    |
| State set and queries started inside a draw                    | `provider.ts:185`, `axis.ts:195`, `tooltip.ts:303`                              | 11    |
| Separate `Element` and `Cell` interfaces, empty `render` stubs | `Diagram.ts:30`, `Table.ts:31`, `chip.ts:66`, `indicator.ts:59`, `legend.ts:71` | 12    |
| Self-draw fallbacks and `render.useOptionalRequestor`          | `value.ts:124-127`, `controller.ts:27`                                          | 12    |
| Erase cleanups in each view                                    | `LinePlot.ts:285-286`, `Diagram.ts:82`, `Table.ts:76`                           | 13    |
| The Diagram's black fill and the Table's GL erase              | `Diagram.ts:91-100`, `Table.ts:76`                                              | 13    |
| Axis grow threshold; the 7 px shrink threshold stays           | `axis.ts:46`, `axis.ts:49-55`                                                   | 16    |

### 4.15 Existence ledger

- **Exists**: `render.Loop.set` and `render.Request` (`loop.ts:30-73`),
  `render.Context.erase` (`context.ts:511`), `render.Context.onRestore` (`line.ts:324`),
  `GLProgram` (`GLProgram.ts`), the recording GL (`testutil/gl.ts`), `Cursor.useDrag`
  (`lyra/src/cursor/drag.ts:57`), Aether invoke messages (`message.ts:38`),
  `Series.convert` (`series.ts:648`), three.js `WebGLRenderer` with `context` and
  `resetState`, `Draw2D` (`index.ts:137`), the canvas wrapper (`canvas.ts:101`) and
  `applyScale` (`canvas.ts:215`), `text.AtlasRegistry` (`atlas.ts:195`, built at
  `context.ts:118`), `text.dimensions` (`dimensions.ts:23`), `diagram.Element`
  (`Diagram.ts:30`), `table.Cell` (`Table.ts:31`), the strip functions `layout`,
  `hitTest`, `drawFills`, `drawBars`, and `drawTooltip` (`strip.ts`), the plot's x
  mapping `Layout` (`layout.ts:82`), `grid.visualizationBox` (`LinePlot.ts:273`),
  `render.useOptionalRequestor` (`controller.ts:27`), and the recording canvas
  (`testutil/Recorder.ts`).
- **New**: `Request.region` and its damage, the render stats, their counting
  `GLBufferController`, their GPU timer (`vis/render/gpu.ts`), and their invoke, the
  bench driver (`pluto/bench`) and its synthetic Core subpath
  (`@synnaxlabs/client/testutil/core`), view targets on `render.Context`, the two-writer
  flag on the Aether store, the pointer leaf, and `pluto/src/vis/scene` for the 3D host.
  Each new part follows the nearest pattern: stats and targets live in `render.Context`
  as the clear program does, and the 3D host caches its renderer on the context as
  `line.Context` caches programs.
- **New, from code that exists**: `draw2d.Canvas` (from the canvas wrapper),
  `render.Element` and `render.Pass` (from `diagram.Element`, `table.Cell`, and
  `strip.ts`), `lineplot.Coordinates` (from the x mapping `Layout`), and text measure,
  wrap, and truncate in `text` (from `text.dimensions` and `Draw2D.wrap`). Each one
  replaces its source. None runs beside it.

## 5 Implementation phases

Measurement lands first, so every later PR shows its effect. Phases 4 to 6 work on the
live line path. Phase 7 adds the browser bench, which pointer input needs. Phases 8 and
9 fix state ownership and input. Phases 10 to 12 set the structure: `draw2d.Canvas`,
then the element contract in the plot, then in the schematic and the Table. Phases 13 to
15 move erase and order into the loop on that structure. Phases 16 and 17 move the plot
frame layout and the Log onto it. The view targets and the three.js host of §4.12 are
not phases here: they land in the PR of the first 3D view (principle 7), and that view's
own RFC plans them, so no issue for them exists before their first caller.

| Phase | Scope                                                  | Touches                                                                                                                                                                                                                                                                                                      | Depends on  |
| ----- | ------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------- |
| 1     | Add render stats to the render loop                    | `pluto/src/vis/render`, `pluto/src/vis/line`, `pluto/src/vis/draw2d`, `pluto/src/vis/canvas`                                                                                                                                                                                                                 | -           |
| 2     | Pin render counts in plot, schematic, and table specs  | `pluto/src/lineplot`, `pluto/src/vis/diagram`, `pluto/src/table`, `pluto/src/vis/render`                                                                                                                                                                                                                     | 1           |
| 3     | Remove idle repaints and dead render code              | `pluto/src/vis/render`, `pluto/src/vis/line`, `pluto/src/vis/diagram`, `pluto/src/vis/draw2d`, `pluto/src/table`, `pluto/src/schematic`, `pluto/src/lineplot`, `console/src/feature/lineplot`                                                                                                                | 2           |
| 4     | Draw lines as screen-space quads                       | `pluto/src/vis/line`, `pluto/src/vis/render`, `pluto/src/lineplot`                                                                                                                                                                                                                                           | 3           |
| 5     | Draw the live tail from the per-frame bridges buffer   | `pluto/src/vis/line`, `pluto/src/lineplot`                                                                                                                                                                                                                                                                   | 4           |
| 6     | Cache live time axis ticks by step                     | `pluto/src/vis/axis`                                                                                                                                                                                                                                                                                         | -           |
| 7     | Add a browser render bench with A/B statistics         | `pluto/bench`, `pluto/src/pluto/aether`, `client/ts`, `pluto/tsconfig.json`, `knip.json`                                                                                                                                                                                                                     | 1           |
| 8     | Give each Aether state field one writer                | `pluto/src/aether`, `pluto/src/lineplot`, `pluto/src/vis/canvas`, `pluto/src/telem/control`, `pluto/src/status`                                                                                                                                                                                              | -           |
| 9     | Send pointer moves once per frame in canvas pixels     | `pluto/src/vis/canvas`, `pluto/src/lineplot`, `pluto/src/viewport`, `lyra/src/cursor`, `lyra/src/color`, `lyra/src/input`                                                                                                                                                                                    | 8           |
| 10    | Split draw2d into one narrow canvas, text, and widgets | `pluto/src/vis/draw2d`, `pluto/src/text`, `pluto/src/vis/render`, `pluto/src/vis/axis`, `pluto/src/vis/value`, `pluto/src/vis/stringValue`, `pluto/src/vis/gauge`, `pluto/src/vis/scale`, `pluto/src/lineplot`, `pluto/src/log`                                                                              | 3, 8        |
| 11    | Split layout from drawing in line plot elements        | `pluto/src/vis/render`, `pluto/src/lineplot`, `pluto/src/vis/line`, `pluto/src/vis/axis`                                                                                                                                                                                                                     | 4, 5, 9, 10 |
| 12    | Make schematic values and table cells one element type | `pluto/src/vis/render`, `pluto/src/vis/diagram`, `pluto/src/table`, `pluto/src/vis/value`, `pluto/src/vis/stringValue`, `pluto/src/vis/gauge`, `pluto/src/vis/scale`, `pluto/src/vis/input`, `pluto/src/vis/setpoint`, `pluto/src/vis/stateIndicator`, `pluto/src/vis/symbolNode`, `pluto/src/telem/control` | 11          |
| 13    | Move erase into the render loop as damage regions      | `pluto/src/vis/render`, `pluto/src/lineplot`, `pluto/src/vis/diagram`, `pluto/src/table`, `pluto/src/log`, `pluto/src/vis/eraser`                                                                                                                                                                            | 3, 12       |
| 14    | Order render requests by priority within a budget      | `pluto/src/vis/render`, `pluto/src/lineplot`, `pluto/src/vis/diagram`, `pluto/src/table`                                                                                                                                                                                                                     | 13          |
| 15    | Redraw schematic and table values by element           | `pluto/src/vis/render`, `pluto/src/vis/diagram`, `pluto/src/table`, `pluto/src/vis/value`, `pluto/src/vis/stringValue`, `pluto/src/vis/gauge`, `pluto/src/vis/scale`                                                                                                                                         | 13          |
| 16    | Size the inside of the plot frame on the worker        | `pluto/src/lineplot`, `pluto/src/vis/grid`                                                                                                                                                                                                                                                                   | 9, 11       |
| 17    | Split the Log into layout, drawing, and input          | `pluto/src/log`, `pluto/src/text`                                                                                                                                                                                                                                                                            | 10, 11, 13  |

## 6 Resolved decisions

1. **One context and one canvas stack per window**: a canvas per view would hit the
   4-context cap (§1.4), and LightningChart names the overhead of a canvas per chart.
   The trade is real: every view pays for a full-window drawing buffer that persists,
   and a view cannot move without a redraw.
2. **WebGL2 only**: the Console must draw on a PC with no GPU, and only WebGL2 falls
   back to a software renderer there (§1.4). WebGPU is also missing on macOS 12 to 15,
   which the Console supports. Every engine we studied (three.js, Babylon.js, luma.gl)
   keeps a WebGL2 path, and no cost that §1.2 measured comes from WebGL2 itself. The GL
   code is about 1,500 lines (`line.ts`, `context.ts`, `GLProgram.ts`, the clear
   program, and the shaders), so a later move stays small. The trade is real: no compute
   shaders, which would help GPU reduction and very large point sets.
3. **Screen-space quads over instanced strips**: measured in §1.2, and the shape that
   deck.gl, MapLibre, and Perfetto use. The trade: new shader code, and a line width
   that no longer follows the canvas height (§4.8).
4. **Damage in the loop over erase in each view**: fixing each erase alone leaves every
   view to know its canvases and overscan, and gives no element damage. The trade is
   real: the loop now holds each view's region and render, so a loop bug reaches every
   view.
5. **three.js for 3D over our own 3D**: our own 3D needs cameras, meshes, glTF, light,
   and picking from nothing. CesiumJS makes its own context and does not execute in a
   worker (`Context.js:417-431`). Babylon.js is 1.94 MB gzip, and deck.gl is 580 kB with
   a layer model that overlaps Pluto's. The trade is real: three.js owns GL state during
   its draw, so the host must reset and restore it, and each three.js upgrade needs a
   check.
6. **Floating origin over GPU relative-to-eye or emulated float64**: relative-to-eye
   (Cesium) adds 37.5% to vertex size, and emulated float64 costs about 10 times the
   vertex work, which deck.gl calls a niche need. Babylon.js, Lichtblick, and deck.gl
   use a floating origin. The trade: the CPU must rebase objects when the camera moves
   far.
7. **Count pins plus A/B timings, no stored timing baselines**: counts are exact, so
   specs pin them. Timings are noisy, so they compare two arms on one host, as
   Tachometer does. The trade: timings need a host with a GPU.
8. **Text stays on the 2D canvases**: the glyph atlas already draws axis text, and GL
   text needs a font pipeline. A 3D view draws its labels on `upper2d` at projected
   points.
9. **Schematic symbols stay in the DOM**: moving them to the worker loses editing,
   focus, accessibility, and CSS themes, and no measurement shows the DOM as the limit.
10. **One writer per field over sequence numbers on messages**: a sequence on each
    message lets one side drop an old push, but the rule's fields need both sides to
    agree on order, which a single sequence cannot give. One writer needs no new message
    data. The trade is real: the flag catches a second writer only in specs, so a field
    that no spec covers can still get one.
11. **Existing machines for timings over a cloud GPU or a Mac kept for benches**: the
    macOS build bot and the Windows hardware station have the GPU kinds users have
    (Apple, and Intel integrated) and cost nothing. A cloud GPU is quiet, but it bills
    by the hour and its server GPU is unlike users' GPUs. A Mac kept for benches covers
    only macOS. The trade is real: both machines carry other work, so the bench drops
    passes under load and checks `main` against itself first (§4.13).
12. **Layout then draw over a retained scene graph**: zrender and PixiJS keep a tree of
    display objects and take bounds, hits, and dirty boxes from it. Here the Aether tree
    already holds every element, so a scene graph would be a second tree to keep in
    step, with one object per bar, tick, and label. A live plot changes every pixel each
    frame, so the graph saves little there. Plain layouts give the same bounds and hits,
    and `strip.ts` shows the split works in this code. The trade is real: a frame lays
    out each element it redraws, and an element that wants to skip that must cache its
    own layout.
13. **One narrow canvas class over a full wrapper**: the wrapper implements 75 members
    to match the browser interface, and drawing code calls 41 or fewer. `draw2d.Canvas`
    is the one place that draws on a 2D canvas, so it is the one place for scale and
    text rules. The trade: code that needs a new canvas call adds it to `draw2d.Canvas`
    first.
14. **Concrete coordinates over a shared interface**: two kinds exist, and no consumer
    takes both (principle 6). The trade: the first view that needs both, likely 3D
    picking, extracts the interface.
15. **The worker sizes the inside of the plot frame over a grid on main**: most frame
    sizes come from the worker, and today each one goes to main and back before the plot
    box moves. A frame laid out entirely on the worker was also rejected: a title or a
    DOM control that wraps or animates would send its size back and forth. The trade is
    real: when an axis track changes size, its DOM label moves one message after the
    canvas, and a DOM part in a track cannot size the track from its CSS content.

## 7 Out of scope

- New kinds of views: a 3D trajectory, an orbit view with a globe, an attitude view, a
  heatmap, a spectrogram, a scatter, and a map. Each gets its own RFC on this engine,
  and the first 3D one carries the view targets and the three.js host (§4.12).
- The look and flow of plots and schematics, except the line width of §4.8.
- Earth imagery and map tiles: their sources and licenses go with the view that needs
  them.

## 8 Open questions

None. The walk-through resolved the bench host (decision 11).
