// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log } from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import { array, box, color, deep, type destructor, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import {
  baselineY,
  drawMatches,
  drawRows,
  drawScrollbar,
  drawSelection,
  type Matches,
  type Paint,
  paletteOf,
} from "@/log/aether/draw";
import { type Columns, formatsOf, searchedText } from "@/log/aether/format";
import {
  type Anchors,
  anchorsOf,
  charAt,
  copyLines,
  dragTo,
  follow,
  holdsNothing,
  LINE_END,
  locate,
  pastEdge,
  type Point,
  pointsOf,
  pressAt,
  reanchor,
  rebase,
  rowAt,
  type ScrollState,
  SELECT_ALL_END,
  type Selection,
  type SelectionState,
  selectionZ,
  ZERO_SCROLL_STATE,
} from "@/log/aether/input";
import {
  layoutRows,
  layoutScrollbar,
  type Lines,
  moveView,
  namesOf,
  type Row,
  rowCapacity,
  rowsOf,
  type Scrollbar,
  topOf,
  unfilled,
} from "@/log/aether/layout";
import { compile, find, searchZ } from "@/log/aether/search";
import { noopLogSourceSpec } from "@/log/aether/telem/noop";
import {
  type Filter,
  type LogEntry,
  type LogSource,
  logSourceSpecZ,
  ZERO_FILTER,
} from "@/log/aether/telem/types";
import { status } from "@/status/aether";
import { telem } from "@/telem/aether";
import { text } from "@/text/aether";
import { theming } from "@/theming/aether";
import { render } from "@/vis/render";

export type { Line, Point, Selection } from "@/log/aether/input";

// The state that sets the text of a line, so a change of it moves the characters of a
// selection.
const LINE_TEXT_KEYS = [
  "channels",
  "timestampPrecision",
  "channelNamesHidden",
  "timestampsHidden",
  "timeZone",
  "channelNames",
  "channelDataTypes",
] as const;

const directionZ = z.enum(["next", "previous"]);

/** Where a jump moves through the matches of a search. */
export type Direction = z.infer<typeof directionZ>;

const jumpStatusZ = z.enum(["", "reading", "none"]);

/** How a jump between matches stands. */
export type JumpStatus = z.infer<typeof jumpStatusZ>;

export const logStateZ = log.logZ
  .pick({
    channels: true,
    timestampPrecision: true,
    channelNamesHidden: true,
    timestampsHidden: true,
    timeZone: true,
  })
  .extend({
    region: box.box,
    // Whether the view is paused. Main sets it only when it creates the log.
    scrolling: z.boolean(),
    // Whether lines streamed in that the paused view has not shown.
    unseen: z.boolean().default(false),
    empty: z.boolean(),
    loading: z.boolean().default(false),
    blank: z.boolean().default(false),
    visible: z.boolean(),
    // channelNames: server-side display names (fetched fresh, never persisted)
    // channelDataTypes: server-side data types (fetched fresh, never persisted)
    channelNames: z.record(z.string(), z.string()).default({}),
    channelDataTypes: z.record(z.string(), z.string()).default({}),
    // channelColors: each channel's color reference resolved for the theme (never
    // persisted)
    channelColors: z.record(z.string(), color.colorZ).default({}),
    // filtered keeps only the lines that match the search.
    search: searchZ.extend({ filtered: z.boolean().default(false) }).prefault({}),
    // The oldest time a filtered log has read back to, as position holds a time. Empty
    // when no filter runs or the reads hold every stored sample.
    searchedTo: z.string().default(""),
    // reading while a jump reads stored samples, none when no match is left.
    jumpStatus: jumpStatusZ.default(""),
    telem: logSourceSpecZ.default(noopLogSourceSpec),
    /** How each line draws. A line is as high as its font. */
    look: text.lookZ.default(text.UNLOADED),
    overshoot: xy.xyZ.default({ x: 0, y: 0 }),
    // position is the time of the entry at the bottom of a paused view: a decimal count
    // of nanoseconds, since a number cannot hold it exactly. Empty while live. Main
    // sets it only when it creates the log.
    position: z.string().default(""),
    selectionStart: z.number().default(-1),
    selectionEnd: z.number().default(-1),
    // The characters of the start and end lines where a selection starts and ends. A
    // negative character selects the whole lines.
    selectionStartChar: z.number().default(-1),
    selectionEndChar: z.number().default(-1),
    // Whether the ends of a selection hold no character between them.
    selectionEmpty: z.boolean().default(false),
  });

const VOID = z.void();

export const methodsZ = {
  /** Returns the selection at the time of the call. */
  selection: z.function({ input: z.tuple([]), output: selectionZ }),
  /**
   * Pauses the view, or resumes live. Returns whether the view is paused. The reply
   * comes after every push the worker sent before it applied the hold.
   */
  hold: z.function({ input: z.tuple([z.boolean()]), output: z.boolean() }),
  /** Scrolls by a wheel delta in pixels, down when positive. A scroll up pauses. */
  wheel: z.function({ input: z.tuple([z.number()]), output: VOID }),
  /**
   * Presses at a position in the region and starts a drag. A click selects its line,
   * or clears it when it alone is selected. A shift-click moves the end of the
   * selection to its line. A drag from a click selects characters, and a drag from a
   * shift-click selects whole lines.
   */
  press: z.function({ input: z.tuple([xy.xyZ, z.boolean()]), output: VOID }),
  /** Moves the end of the selection to the line at a position. Past an edge, it
   * scrolls. */
  drag: z.function({ input: z.tuple([xy.xyZ]), output: VOID }),
  /** Ends the drag of the last press. */
  release: z.function({ input: z.tuple([]), output: VOID }),
  /** Selects every line, the lines that arrive later included. */
  selectAll: z.function({ input: z.tuple([]), output: VOID }),
  clearSelection: z.function({ input: z.tuple([]), output: VOID }),
  /** Pauses the view and moves it to the next match of the search in a direction. */
  jump: z.function({ input: z.tuple([directionZ]), output: VOID }),
};

const CANVAS: render.Canvas2DVariant = "lower2d";
const CANVASES: render.CanvasVariant[] = [CANVAS];
const PASSES = [render.LOWER_2D];
// A paused view this many lines or fewer from either end of the entries reads more.
const LOAD_MARGIN = 200;
// Pixels the view scrolls for each pixel that a selection drag is past its edge.
const EDGE_SCROLL_RATE = 0.2;

interface InternalState extends Paint {
  render: render.Context;
  handleError: status.ErrorHandler;
  telem: telem.MemoizedSource<LogEntry[], LogSource>;
  formats: Lines["formats"];
  // The name column each channel draws, which a search matches with the value.
  names: Columns["names"];
  // Matches the search everywhere in a value, or null when there is no valid search.
  pattern: RegExp | null;
  // Display name per channel (alias if set, otherwise server name).
  displayNames: Record<string, string>;
  // Padding to align channel names to the same width in the log.
  namePadding: Record<string, string>;
  charWidth: number;
  lineHeight: number;
  stopListeningTelem?: destructor.Destructor;
  stopListeningRestore?: destructor.Destructor;
}

// Returns the name column each channel draws, or none when the log hides the names.
const nameColumnsOf = ({
  channels,
  channelNames,
  channelNamesHidden,
}: z.infer<typeof logStateZ>): Columns["names"] => {
  const names: Columns["names"] = {};
  if (channelNamesHidden) return names;
  const { displayNames, namePadding } = namesOf(channels, channelNames);
  for (const [key, name] of Object.entries(displayNames))
    names[key] = name + namePadding[key];
  return names;
};

// Returns the filter of the source. An invalid regex filters nothing. A search matches
// the name and value the log draws, so it holds the columns of each channel.
const filterOf = (s: z.infer<typeof logStateZ>): Filter => {
  const { text, mode, filtered } = s.search;
  const search = { text, mode };
  if (!filtered || compile(search) == null) return ZERO_FILTER;
  const formats = formatsOf(s.channels, s.channelDataTypes);
  return { search, formats, names: nameColumnsOf(s) };
};

const WHOLE = { selectionStartChar: -1, selectionEndChar: -1 };

// What one frame draws.
interface Layout {
  lines: Lines;
  rows: Row[];
  scrollbar: Scrollbar | null;
  position: string;
}

export class Log
  extends aether.Leaf<typeof logStateZ, InternalState, typeof methodsZ>
  implements
    aether.HandlersFromSchema<typeof methodsZ>,
    render.Element<render.LayoutContext, Layout>
{
  static readonly TYPE = "log";
  static readonly z = logStateZ;
  override schema = Log.z;
  override methods = methodsZ;
  readonly passes = PASSES;
  entries: LogEntry[] = [];
  // Copied, not shared: the wheel moves it in place.
  scrollState: ScrollState = { ...ZERO_SCROLL_STATE };
  // Render key for requestRender — allocated once, not per call.
  private renderKey: string = "";
  // A source change can insert or evict entries before the anchors, so their positions
  // are found again by identity.
  private anchors: Anchors = {};
  // The position to return to, until the entries reach it.
  private seeking: bigint | null = null;
  private readonly wideRows: Lines["wideRows"] = new WeakMap();
  private readonly matches = new WeakMap<LogEntry, Matches & { pattern: RegExp }>();
  // Whether a press drags the end of the selection.
  private dragging = false;
  // The character a click pressed, while its drag selects characters.
  private down: Point | null = null;
  // Whether the press cleared the line it hit.
  private cleared = false;
  // The entry of each row the last draw showed, and the row. Entries that streamed in
  // after the draw are not on screen yet.
  private drawn: LogEntry[] = [];
  private drawnRows: Row[] = [];
  // The match of the last jump.
  private cursor: LogEntry | null = null;
  // The direction of a jump that waits for reads.
  private jumping: Direction | null = null;
  // The line a pending jump scans from, and whether the scan has passed it. Null scans
  // from the edge of the entries behind the jump: reads that evict the line evict every
  // line behind it too.
  private origin: { entry: LogEntry; passed: boolean } | null = null;
  // The lines a jump that waits for reads found no match in. Reads can insert lines
  // anywhere, so each change walks every line but matches only the new ones.
  private unmatched = new WeakSet<LogEntry>();

  get lineHeight(): number {
    return this.internal.lineHeight;
  }

  get totalHeight(): number {
    return Math.ceil(this.entries.length * this.internal.lineHeight);
  }

  get visibleLineCount(): number {
    return Math.min(rowCapacity(this.lines), this.entries.length);
  }

  private get lines(): Lines {
    const { state: s, internal: i } = this;
    return {
      entries: this.entries,
      region: s.region,
      charWidth: i.charWidth,
      lineHeight: i.lineHeight,
      timestampPrecision: s.timestampPrecision,
      channelNamesHidden: s.channelNamesHidden,
      timestampsHidden: s.timestampsHidden,
      timeZone: s.timeZone,
      formats: i.formats,
      displayNames: i.displayNames,
      namePadding: i.namePadding,
      wideRows: this.wideRows,
    };
  }

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i, state: s, prevState: prev } = this;
    i.render = render.Context.use(ctx);
    i.handleError = status.useErrorHandler(ctx);
    i.stopListeningRestore?.();
    i.stopListeningRestore = i.render.on2DRestore(() => {
      if (this.state.visible) this.requestRender("layout");
    });
    i.theme = theming.use(ctx);
    const { size, weight, color: textColor } = s.look;
    i.font = theme.fontString(i.theme, { size, weight, variant: "code" });
    if (this.renderKey === "") {
      this.renderKey = `${this.type}-${this.key}`;
      if (s.scrolling && s.position !== "") this.seeking = BigInt(s.position);
    }
    i.textColor = textColor ?? i.theme.colors.gray.l11;
    i.lineHeight = size;
    i.charWidth = i.render.text.width("M", i.font);
    const metrics = i.render.text.metrics("0M[]g_", i.font);
    i.baselineY = baselineY(metrics, i.lineHeight);
    const colorChanged =
      !color.equals(textColor, prev.look.color) ||
      s.channelColors !== prev.channelColors;
    if (colorChanged || i.prefixColors == null)
      Object.assign(i, paletteOf(i.theme, i.textColor, s.channelColors));
    i.selectionColor = color.setOpacity(i.theme.colors.primary.z, 0.25);
    i.matchColor = color.setOpacity(i.theme.colors.warning.z, 0.4);
    const pattern = compile(s.search, "g");
    // Keeps the pattern while the search holds, so its cached matches stay valid.
    if (String(pattern) !== String(i.pattern)) i.pattern = pattern;
    const formats = formatsOf(s.channels, s.channelDataTypes);
    const names = nameColumnsOf(s);
    // A new format or name column changes the text a jump matches, so its verdicts go
    // stale.
    if (!deep.equal(formats, i.formats) || !deep.equal(names, i.names))
      this.unmatched = new WeakSet();
    i.formats = formats;
    i.names = names;
    if (!deep.equal(s.search, prev.search)) {
      this.cursor = null;
      this.endJump("");
    }
    // A selection of characters keeps its whole lines when their text changes.
    if (
      s.selectionStartChar >= 0 &&
      LINE_TEXT_KEYS.some((key) => !deep.equal(s[key], prev[key]))
    )
      this.setState((p) => ({ ...p, selectionStartChar: -1, selectionEndChar: -1 }));
    if (
      s.channels !== prev.channels ||
      s.channelNames !== prev.channelNames ||
      i.displayNames == null
    )
      Object.assign(i, namesOf(s.channels, s.channelNames));
    i.telem = telem.useSource(ctx, s.telem, i.telem);
    // The source skips an unchanged set, so each update calls setChannels, the first
    // included.
    i.telem.wrapped.setChannels?.(s.channels.map((e) => e.channel));
    const filter = filterOf(s);
    const refiltered = !deep.equal(filter, filterOf(prev));
    // A new filter reloads the entries, so a paused view returns to its time.
    if (s.scrolling && this.seeking == null && refiltered)
      this.seeking =
        this.entries[this.scrollState.offset - 1]?.timestamp.valueOf() ?? null;
    i.telem.wrapped.setFilter?.(filter);
    this.entries = i.telem.value().data;
    if (s.scrolling) this.scrollBy(0);
    this.setAnchors();
    i.stopListeningTelem?.();
    i.stopListeningTelem = i.telem.onChange(() => this.handleChange());
    this.syncUnseen();
    this.loadNearEdges();
    this.syncStatus();
    if (!this.state.visible) return i.render.loop.remove(this.renderKey);
    this.requestRender("layout");
  }

  private handleChange(): void {
    this.entries = this.internal.telem.value().data;
    this.reanchor();
    this.findMatch();
    // A page that kept no lines under the filter waits for a scroll to read on, unless
    // the view still seeks its time or its matches do not fill it.
    this.loadNearEdges(
      this.seeking == null && this.internal.telem.wrapped.stalled === true,
    );
    // After the reads start, so a log between two pages does not show as empty.
    this.syncStatus();
    this.syncUnseen();
    if (this.state.visible) this.requestRender("data");
  }

  hold(paused: boolean): boolean {
    if (paused === this.state.scrolling) return paused;
    if (paused) this.pause();
    else this.resume();
    this.moved();
    return this.state.scrolling;
  }

  wheel(deltaY: number): void {
    if (deltaY < 0 && !this.state.scrolling) this.pause();
    if (!this.state.scrolling) return;
    this.stopJump();
    this.scrollBy(deltaY);
    this.moved();
  }

  press(position: xy.XY, shift: boolean): void {
    const point = this.pointAt(position);
    if (point == null) return;
    this.stopJump();
    this.dragging = true;
    this.down = shift ? null : point;
    const next = pressAt(this.state, point.entry, shift);
    this.cleared = next.selectionStart < 0;
    this.select(next);
  }

  // Past an edge, a drag scrolls a step toward the pointer and ends on the top or the
  // bottom row. Main repeats the drag each frame while the pointer stays there.
  drag(position: xy.XY): void {
    if (!this.dragging) return;
    const past = pastEdge(this.state.region, position.y);
    if (past < 0 && !this.state.scrolling) this.pause();
    const scrolls = past !== 0 && this.state.scrolling;
    if (scrolls) this.scrollBy(past * EDGE_SCROLL_RATE);
    const { down } = this;
    const point = this.pointAt(position);
    // A click that cleared its line starts a drag once the pointer leaves the character
    // it pressed. A selection the worker cleared drags nothing.
    const cleared = this.state.selectionStart < 0;
    if (cleared && !this.cleared) return;
    const s: SelectionState =
      cleared && down != null
        ? { ...WHOLE, selectionStart: down.entry, selectionEnd: down.entry }
        : this.state;
    const stays =
      cleared &&
      (down == null || (point?.entry === down.entry && point.char === down.char));
    const next =
      point == null || stays
        ? null
        : down == null
          ? { ...WHOLE, selectionStart: s.selectionStart, selectionEnd: point.entry }
          : dragTo(s, down, point);
    const changed =
      next != null &&
      (next.selectionStart !== this.state.selectionStart ||
        next.selectionEnd !== this.state.selectionEnd ||
        next.selectionStartChar !== this.state.selectionStartChar ||
        next.selectionEndChar !== this.state.selectionEndChar);
    if (changed) this.select(next);
    else if (scrolls) this.moved();
  }

  // Returns the character under a position, or null when there is none. Inside the
  // region it is on the row the last draw showed. Past an edge it is the start of the
  // top row or the end of the bottom row of the view the next draw shows, so a drag
  // reaches the rows it scrolls in.
  private pointAt({ x, y }: xy.XY): Point | null {
    const past = pastEdge(this.state.region, y);
    if (past !== 0) {
      const rows = this.viewRows();
      const row = past < 0 ? rows.at(0) : rows.at(-1);
      if (row == null) return null;
      return { entry: row.entry, char: past < 0 ? 0 : LINE_END };
    }
    const index = rowAt(this.lines, this.drawn.length, y);
    if (index == null) return null;
    const drawn = this.drawn[index];
    const entry = locate(this.entries, drawn);
    if (entry < 0) return null;
    return { entry, char: charAt(this.lines, this.drawnRows[index], drawn, x) };
  }

  release(): void {
    this.dragging = false;
    this.down = null;
    this.cleared = false;
  }

  selectAll(): void {
    this.select({ ...WHOLE, selectionStart: 0, selectionEnd: SELECT_ALL_END });
  }

  clearSelection(): void {
    this.select({ ...WHOLE, selectionStart: -1, selectionEnd: -1 });
  }

  // A live log has no line below the view, so either jump starts at its newest match.
  jump(direction: Direction): void {
    // A search with no pattern has no match, so the log stays as it is.
    if (this.internal.pattern == null) return;
    if (!this.state.scrolling) {
      this.pause();
      direction = "previous";
    }
    this.jumping = direction;
    this.origin = this.originOf(direction);
    this.unmatched = new WeakSet();
    this.findMatch();
    this.moved();
  }

  // Moves the view to the next match of a pending jump. With no match in the entries,
  // it reads more in the jump's direction until the stored samples run out.
  private findMatch(): void {
    const direction = this.jumping;
    if (direction == null) return;
    const { pattern, telem } = this.internal;
    if (pattern == null) return this.endJump("");
    const { entries, origin, unmatched } = this;
    const step = direction === "next" ? 1 : -1;
    const located = origin == null ? -1 : locate(entries, origin.entry);
    const edge = direction === "next" ? -1 : entries.length;
    const from = located < 0 ? edge : located - (origin?.passed === true ? 0 : step);
    const matches = (entry: LogEntry): boolean => {
      if (unmatched.has(entry)) return false;
      if (find(pattern, searchedText(entry, this.internal)).length > 0) return true;
      unmatched.add(entry);
      return false;
    };
    let i = from + step;
    while (i >= 0 && i < entries.length && !matches(entries[i])) i += step;
    if (i < 0 || i >= entries.length) {
      const { wrapped } = telem;
      const ended =
        direction === "next" ? wrapped.live !== false : wrapped.exhausted !== false;
      if (ended) {
        // Reads that evicted the line the jump left from return the view to its time.
        if (origin != null && locate(entries, origin.entry) < 0) {
          this.seeking = origin.entry.timestamp.valueOf();
          this.seek(this.seeking);
          this.setAnchors();
        }
        return this.endJump("none");
      }
      if (direction === "next") wrapped.loadNewer?.();
      else wrapped.loadOlder?.();
      if (this.state.jumpStatus !== "reading")
        this.setState((s) => ({ ...s, jumpStatus: "reading" }));
      return;
    }
    this.cursor = entries[i];
    this.seeking = null;
    const { lines, scrollState: view } = this;
    view.offset = i + 1;
    view.tail = 0;
    // Up to half a screen of rows below the match, as lines below it can wrap, while
    // the first row of the match stays on screen. A match on the first screen shows
    // from the top.
    const capacity = rowCapacity(lines);
    const onFirstScreen = i + 1 < topOf(lines).offset;
    const spare = Math.max(capacity - 1, 1) - rowsOf(lines, i);
    const down = spare >= 0 ? Math.min(Math.floor(capacity / 2), spare) : spare;
    moveView(lines, view, onFirstScreen ? 0 : -down);
    // Only a scroll after the jump counts toward resuming.
    rebase(view);
    view.awayFromEnd = view.offset < entries.length;
    this.setAnchors();
    this.endJump("");
    if (this.state.visible) this.requestRender("layout");
  }

  // Returns where a new jump scans from: past its last match, or else from the first
  // line in its direction from the view.
  private originOf(direction: Direction): { entry: LogEntry; passed: boolean } | null {
    const { entries, cursor } = this;
    const located = cursor == null ? -1 : locate(entries, cursor);
    if (located >= 0) return { entry: entries[located], passed: true };
    const { offset } = this.scrollState;
    const first = direction === "next" ? offset : offset - 1;
    if (entries[first] != null) return { entry: entries[first], passed: false };
    const behind = entries[direction === "next" ? first - 1 : first + 1];
    return behind == null ? null : { entry: behind, passed: true };
  }

  // A scroll or a press takes the view from a jump, so its status goes stale.
  private stopJump(): void {
    this.endJump("");
  }

  private endJump(status: JumpStatus): void {
    this.jumping = null;
    if (this.state.jumpStatus !== status)
      this.setState((s) => ({ ...s, jumpStatus: status }));
  }

  private select(next: SelectionState): void {
    this.setState((p) => ({ ...p, ...next }));
    this.moved();
  }

  // Anchors the view and the selection, reads the pages near the view, and draws. The
  // status syncs after the reads start, and after a resume that cancels one.
  private moved(): void {
    this.setAnchors();
    this.loadNearEdges();
    this.syncStatus();
    if (this.state.visible) this.requestRender("layout");
  }

  // Pauses the view at the newest entry. Its jumps start from the view, past the
  // matches that arrived live.
  private pause(): void {
    this.seeking = null;
    this.cursor = null;
    this.scrollState = { ...ZERO_SCROLL_STATE, offset: this.entries.length };
    this.setState((s) => ({ ...s, scrolling: true }));
  }

  private resume(): void {
    this.endJump("");
    this.setState((s) => ({ ...s, scrolling: false, unseen: false }));
    this.internal.telem.wrapped.resume?.();
  }

  // Moves a paused view by a wheel delta. A view back on the newest entry resumes live.
  // A pause taken at the bottom starts there, so it takes a return or a downward
  // scroll. A drag that reaches the bottom counts as a pause taken there. A view that
  // waits for its time stays paused.
  private scrollBy(deltaY: number): void {
    this.placeEmptyView();
    const view = this.scrollState;
    const prev = view.wheelPos;
    view.wheelPos -= deltaY;
    const { dist, changed } = follow(this.lines, view, prev);
    if (changed) this.seeking = null;
    if (view.offset < this.entries.length || view.tail > 0) view.awayFromEnd = true;
    else if (this.dragging) rebase(view);
    else if (
      this.seeking == null &&
      this.internal.telem.wrapped.live !== false &&
      (view.awayFromEnd || dist < 0)
    )
      this.resume();
  }

  // A log out of view reads no pages. A filtered view its lines do not fill reads older
  // pages until they fill it or reach the first stored sample, even when stalled.
  private loadNearEdges(stalled = false): void {
    if (!this.state.visible) return;
    const { wrapped } = this.internal.telem;
    const { offset } = this.scrollState;
    const near = this.state.scrolling && !stalled;
    if (
      (this.filtered && unfilled(this.lines)) ||
      (near && offset - this.visibleLineCount <= LOAD_MARGIN)
    )
      wrapped.loadOlder?.();
    if (near && this.entries.length - offset <= LOAD_MARGIN) wrapped.loadNewer?.();
  }

  private get filtered(): boolean {
    return this.state.search.filtered && this.internal.pattern != null;
  }

  private syncUnseen(): void {
    const arrived = this.internal.telem.wrapped.arrived?.() ?? false;
    const unseen = this.state.scrolling && (this.state.unseen || arrived);
    if (unseen !== this.state.unseen) this.setState((s) => ({ ...s, unseen }));
  }

  // A loading log is not empty, since its stored entries have not arrived yet. Nor is a
  // filtered log with older samples left to search.
  private syncStatus(): void {
    const loading = this.internal.telem.value().status.variant === "loading";
    const searching = this.filtered && this.internal.telem.wrapped.exhausted === false;
    const empty = this.entries.length === 0 && !loading && !searching;
    const blank = this.entries.length === 0 && loading;
    const searchedTo = this.searchedTo();
    const points = pointsOf(this.state);
    const selectionEmpty = points != null && holdsNothing(this.lines, points);
    const s = this.state;
    if (
      empty === s.empty &&
      loading === s.loading &&
      blank === s.blank &&
      searchedTo === s.searchedTo &&
      selectionEmpty === s.selectionEmpty
    )
      return;
    this.setState((p) => ({
      ...p,
      empty,
      loading,
      blank,
      searchedTo,
      selectionEmpty,
    }));
  }

  private searchedTo(): string {
    const { reached, exhausted } = this.internal.telem.wrapped;
    if (!this.filtered || exhausted !== false) return "";
    // A new filter reads from the newest samples again. The last time stays until that
    // read reaches one, so the notice does not flash.
    return reached?.valueOf().toString() ?? this.state.searchedTo;
  }

  override afterDelete(): void {
    const { telem, stopListeningRestore } = this.internal;
    stopListeningRestore?.();
    telem.cleanup?.();
    this.internal.render.loop.remove(this.renderKey);
  }

  private requestRender(reason: render.RenderReason): void {
    this.internal.render.loop.set({
      key: this.renderKey,
      render: () => this.render(),
      priority: render.priorityOf(reason),
      canvases: CANVASES,
      region: this.state.region,
      overscan: this.state.overshoot,
      reason,
    });
  }

  // Returns the rows of the view over the current entries.
  private viewRows(lines: Lines = this.lines): Row[] {
    const { scrolling } = this.state;
    const end = scrolling ? this.scrollState.offset : this.entries.length;
    return layoutRows(lines, end, scrolling ? this.scrollState.tail : 0);
  }

  render(): void {
    const { region, visible } = this.state;
    if (this.deleted || !visible || box.areaIsZero(region)) return;
    const { render: renderCtx, handleError } = this.internal;
    const clearScissor = renderCtx.scissor(region, xy.ZERO, CANVASES);
    let errors: unknown[];
    try {
      const entry = render.entry(this, this.layout());
      errors = render.drawPasses(PASSES, [entry], CANVASES, renderCtx);
      entry.afterDraw();
    } catch (e) {
      errors = [e];
    } finally {
      clearScissor();
    }
    if (errors.length > 0) handleError(errors[0], "Failed to render log");
  }

  layout(): Layout {
    const { lines } = this;
    const rows = this.viewRows(lines);
    const { scrolling } = this.state;
    const view = this.scrollState;
    const end = scrolling ? view.offset : this.entries.length;
    const shown = this.seeking ?? this.entries[end - 1]?.timestamp.valueOf() ?? "";
    const stored = this.internal.telem.wrapped.timeRange;
    return {
      lines,
      rows,
      scrollbar: scrolling ? layoutScrollbar(lines, view, rows, stored) : null,
      position: scrolling ? shown.toString() : "",
    };
  }

  draw({ lines, rows, scrollbar }: Layout): void {
    const { internal: paint } = this;
    const canvas = paint.render[CANVAS];
    const points = pointsOf(this.state);
    if (points != null) drawSelection(canvas, lines, paint, rows, points);
    const { pattern } = paint;
    if (pattern != null)
      drawMatches(canvas, lines, paint, rows, (row) => this.matchesOf(row, pattern));
    drawRows(canvas, lines, paint, rows);
    if (scrollbar != null) drawScrollbar(canvas, lines, paint, scrollbar);
  }

  // Returns the matches of the pattern in the name and value of a row's entry.
  private matchesOf({ entry }: Row, pattern: RegExp): Matches {
    const key = this.entries[entry];
    const text = searchedText(key, this.internal);
    const held = this.matches.get(key);
    if (held?.pattern === pattern && held.text === text) return held;
    const matches = { pattern, text, spans: find(pattern, text) };
    this.matches.set(key, matches);
    return matches;
  }

  afterDraw({ rows, position }: Layout): void {
    this.drawn = rows.map((row) => this.entries[row.entry]);
    this.drawnRows = rows;
    if (this.state.position === position) return;
    this.setState((p) => ({ ...p, position }));
  }

  // Anchors the selection and the bottom of a paused view to their entries.
  private setAnchors(): void {
    const { entries, state } = this;
    const scroll = state.scrolling ? entries[this.scrollState.offset - 1] : undefined;
    this.anchors = { ...anchorsOf(entries, state), scroll };
  }

  // Moves the paused view and the selection back onto their anchored entries.
  private reanchor(): void {
    const { scrolling } = this.state;
    const { scroll } = this.anchors;
    const view = this.scrollState;
    if (this.seeking != null && scrolling) this.seek(this.seeking);
    else if (scroll != null && scrolling)
      view.offset = Math.max(
        topOf(this.lines).offset,
        locate(this.entries, scroll) + 1,
      );
    else if (scrolling) {
      this.placeEmptyView();
      moveView(this.lines, view, 0);
    }
    const next = reanchor(this.entries, this.anchors, this.state);
    if (next != null) this.setState((p) => ({ ...p, ...next }));
    this.setAnchors();
  }

  // A view that paused with no entries paused at the newest, so it moves to the newest
  // entries once they arrive. A view that seeks a time waits at the oldest instead.
  private placeEmptyView(): void {
    const view = this.scrollState;
    if (this.seeking != null || view.offset !== 0) return;
    [view.offset, view.tail] = [this.entries.length, 0];
  }

  // Waits at the oldest entry while older pages can still reach the time. When no
  // stored sample does, the view stays there. Entries that share the time all show.
  private seek(time: bigint): void {
    const { lines, entries, scrollState: view } = this;
    const { wrapped } = this.internal.telem;
    moveView(lines, view, 0);
    // Reads that reached the time hold every line after it, so the oldest line the
    // filter kept is the place to stop.
    const readTo = wrapped.reached?.valueOf();
    const readPast = readTo != null && readTo <= time;
    const waiting = !readPast && wrapped.exhausted === false;
    if (entries.length === 0) {
      if (waiting) return;
      this.seeking = null;
      // With no lines to scroll, the view is at its end but did not return to it.
      rebase(view);
      return;
    }
    const reached = time >= entries[0].timestamp.valueOf();
    const lo = reached
      ? array.partitionPoint(
          entries.length,
          (i) => entries[i].timestamp.valueOf() > time,
        )
      : 0;
    view.offset = Math.max(topOf(lines).offset, lo);
    view.tail = 0;
    if (!reached && waiting) return;
    // Newer pages can still reach a time past the newest entry.
    const newest = entries[entries.length - 1].timestamp.valueOf();
    if (time > newest && wrapped.live === false) return;
    this.seeking = null;
    // A view that lands on the newest entry starts there, as a pause does.
    rebase(view);
  }

  selection(): Selection {
    const points = pointsOf(this.state);
    if (points == null) return { lines: [], partial: false };
    const { valueColors, telem } = this.internal;
    const { exhausted, live } = telem.wrapped;
    const partial =
      points.start.entry === 0 &&
      points.end.entry === SELECT_ALL_END &&
      (exhausted === false || live === false);
    return { lines: copyLines(this.lines, points, valueColors), partial };
  }
}

export const REGISTRY: aether.ComponentRegistry = { [Log.TYPE]: Log };
