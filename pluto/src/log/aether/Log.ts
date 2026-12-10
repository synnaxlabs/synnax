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
import { array, box, color, type destructor, text, TimeStamp, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import {
  drawRows,
  drawDragTime,
  drawScrollbar,
  drawSelection,
  inkOffsetY,
  type Paint,
  paletteOf,
} from "@/log/aether/draw";
import {
  type Anchors,
  anchorsOf,
  copyLines,
  follow,
  locate,
  pastEdge,
  pressAt,
  reanchor,
  rebase,
  rowAt,
  type ScrollState,
  SELECT_ALL_END,
  selectedOf,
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
  type Scrollbar,
  topOf,
} from "@/log/aether/layout";
import { noopLogSourceSpec } from "@/log/aether/telem/noop";
import {
  type LogEntry,
  type LogSource,
  logSourceSpecZ,
} from "@/log/aether/telem/types";
import { status } from "@/status/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import { render } from "@/vis/render";

export type { Line, Selection } from "@/log/aether/input";

const thumbZ = z.object({ top: z.number(), height: z.number() });

/** The scrollbar thumb, in whole pixels below the top of the region. */
export interface Thumb extends z.infer<typeof thumbZ> {}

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
    // The count of lines that streamed in since the log paused.
    newLines: z.number().default(0),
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
    telem: logSourceSpecZ.default(noopLogSourceSpec),
    font: text.levelZ.default("p"),
    color: color.colorZ.optional(),
    overshoot: xy.xyZ.default({ x: 0, y: 0 }),
    // position is the time of the entry at the bottom of a paused view: a decimal count
    // of nanoseconds, since a number cannot hold it exactly. Empty while live. Main
    // sets it only when it creates the log.
    position: z.string().default(""),
    // The thumb that a paused view draws, if any.
    thumb: thumbZ.nullable().default(null),
    // Where a dragged thumb sits on its track, from 0 at the top to 1, or -1.
    dragProgress: z.number().default(-1),
    // The times of a range to shade, as decimal counts of nanoseconds.
    range: z.object({ start: z.string(), end: z.string() }).nullable().default(null),
    selectionStart: z.number().default(-1),
    selectionEnd: z.number().default(-1),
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
   * selection to its line.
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
  /** Moves the view to a time, a decimal count of nanoseconds, and pauses it. */
  seek: z.function({ input: z.tuple([z.string()]), output: VOID }),
  /**
   * Moves a paused view to where a thumb at progress down the scrollbar track puts it.
   * Progress 1 resumes live. A live view does not move.
   */
  seekProgress: z.function({ input: z.tuple([z.number()]), output: VOID }),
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
  // The font of the time beside a dragged thumb.
  dragTimeFont: string;
  telem: telem.MemoizedSource<LogEntry[], LogSource>;
  configs: Record<string, log.ChannelEntry>;
  // Display name per channel (alias if set, otherwise server name).
  displayNames: Record<string, string>;
  // Padding to align channel names to the same width in the log.
  namePadding: Record<string, string>;
  charWidth: number;
  lineHeight: number;
  stopListeningTelem?: destructor.Destructor;
  stopListeningRestore?: destructor.Destructor;
}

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
  // Maps progress down the drawn thumb's track to the bottom of the view it stands for.
  private track: Scrollbar["track"] | null = null;
  // The source and its streamed line count when the log paused. Null while live.
  private pausedAt: { source: LogSource; streamed: number } | null = null;
  private readonly wideRows: Lines["wideRows"] = new WeakMap();
  // Whether a press drags the end of the selection.
  private dragging = false;
  // The entry of each row the last draw showed. Entries that streamed in after the draw
  // are not on screen yet.
  private drawn: LogEntry[] = [];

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
      configs: i.configs,
      channelDataTypes: s.channelDataTypes,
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
    i.font = theme.fontString(i.theme, { level: s.font, variant: "code" });
    i.dragTimeFont = theme.fontString(i.theme, { level: "small", variant: "numeric" });
    let restored: string | null = null;
    if (this.renderKey === "") {
      this.renderKey = `${this.type}-${this.key}`;
      if (s.scrolling && s.position !== "") restored = s.position;
    }
    i.textColor = s.color ?? i.theme.colors.gray.l11;
    i.lineHeight = i.theme.typography[s.font].size * i.theme.sizes.base;
    i.charWidth = i.render.text.width("M", i.font);
    const metrics = i.render.text.metrics("0M[]g_", i.font);
    i.selectionOffsetY = inkOffsetY(metrics, i.lineHeight);
    const colorChanged =
      !color.equals(s.color, prev.color) || s.channelColors !== prev.channelColors;
    if (colorChanged || i.prefixColors == null)
      Object.assign(i, paletteOf(i.theme, i.textColor, s.channelColors));
    i.selectionColor = color.setOpacity(i.theme.colors.primary.z, 0.25);
    i.configs = {};
    for (const entry of s.channels) i.configs[entry.channel] = entry;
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
    if (restored != null) this.seek(restored);
    this.entries = i.telem.value().data;
    if (s.scrolling) this.scrollBy(0);
    this.setAnchors();
    this.syncStatus();
    i.stopListeningTelem?.();
    i.stopListeningTelem = i.telem.onChange(() => this.handleChange());
    this.syncNewLines();
    this.loadNearEdges();
    if (!this.state.visible) return i.render.loop.remove(this.renderKey);
    this.requestRender("layout");
  }

  private handleChange(): void {
    this.entries = this.internal.telem.value().data;
    this.reanchor();
    this.syncStatus();
    this.syncNewLines();
    this.loadNearEdges();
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
    this.scrollBy(deltaY);
    this.moved();
  }

  press({ y }: xy.XY, shift: boolean): void {
    const entry = this.entryAt(y);
    if (entry == null) return;
    this.dragging = true;
    this.select(pressAt(this.state, entry, shift));
  }

  // Past an edge, a drag scrolls a step toward the pointer and ends on the top or the
  // bottom row. Main repeats the drag each frame while the pointer stays there.
  drag({ y }: xy.XY): void {
    if (!this.dragging) return;
    const past = pastEdge(this.state.region, y);
    if (past < 0 && !this.state.scrolling) this.pause();
    const scrolls = past !== 0 && this.state.scrolling;
    if (scrolls) this.scrollBy(past * EDGE_SCROLL_RATE);
    const { selectionStart, selectionEnd } = this.state;
    // A click that cleared the selection drags nothing.
    const entry = selectionStart < 0 ? null : this.entryAt(y);
    if (entry != null && entry !== selectionEnd)
      this.select({ selectionStart, selectionEnd: entry });
    else if (scrolls) this.moved();
  }

  // Returns the entry under y, or null when there is none. Inside the region it is the
  // row the last draw showed. Past an edge it is the edge row of the view the next draw
  // shows, so a drag reaches the rows it scrolls in.
  private entryAt(y: number): number | null {
    const past = pastEdge(this.state.region, y);
    if (past !== 0) {
      const rows = this.viewRows();
      return (past < 0 ? rows.at(0) : rows.at(-1))?.entry ?? null;
    }
    const row = rowAt(this.lines, this.drawn.length, y);
    if (row == null) return null;
    const entry = locate(this.entries, this.drawn[row]);
    return entry < 0 ? null : entry;
  }

  release(): void {
    this.dragging = false;
  }

  selectAll(): void {
    this.select({ selectionStart: 0, selectionEnd: SELECT_ALL_END });
  }

  clearSelection(): void {
    this.select({ selectionStart: -1, selectionEnd: -1 });
  }

  private select(next: SelectionState): void {
    this.setState((p) => ({ ...p, ...next }));
    this.moved();
  }

  // Anchors the view and the selection, reads the pages near the view, and draws. The
  // status syncs after the reads start, and after a resume that cancels one.
  private moved(): void {
    this.setAnchors();
    this.syncNewLines();
    this.loadNearEdges();
    this.syncStatus();
    if (this.state.visible) this.requestRender("layout");
  }

  // Pauses the view at the newest entry.
  private pause(): void {
    this.seeking = null;
    this.scrollState = { ...ZERO_SCROLL_STATE, offset: this.entries.length };
    this.setState((s) => ({ ...s, scrolling: true }));
  }

  private resume(): void {
    this.setState((s) => ({ ...s, scrolling: false }));
    this.internal.telem.wrapped.resume?.();
  }

  // Moves a paused view by a wheel delta. A view back on the newest entry resumes live.
  // A pause taken at the bottom starts there, so it takes a return or a downward
  // scroll. A drag that reaches the bottom counts as a pause taken there.
  private scrollBy(deltaY: number): void {
    const view = this.scrollState;
    const prev = view.wheelPos;
    view.wheelPos -= deltaY;
    const { dist, changed } = follow(this.lines, view, prev);
    if (changed) this.seeking = null;
    if (view.offset < this.entries.length || view.tail > 0) view.awayFromEnd = true;
    else if (this.dragging) rebase(view);
    else if (
      this.internal.telem.wrapped.live !== false &&
      (view.awayFromEnd || dist < 0)
    )
      this.resume();
  }

  private loadNearEdges(): void {
    if (!this.state.scrolling) return;
    const { wrapped } = this.internal.telem;
    const { offset } = this.scrollState;
    if (offset - this.visibleLineCount <= LOAD_MARGIN) wrapped.loadOlder?.();
    if (this.entries.length - offset <= LOAD_MARGIN) wrapped.loadNewer?.();
  }

  private syncNewLines(): void {
    const source = this.internal.telem.wrapped;
    const streamed = source.streamedLines ?? 0;
    if (!this.state.scrolling) this.pausedAt = null;
    // A new source counts from zero, so the count restarts from it.
    else if (this.pausedAt?.source !== source) this.pausedAt = { source, streamed };
    const newLines = this.pausedAt == null ? 0 : streamed - this.pausedAt.streamed;
    if (newLines !== this.state.newLines) this.setState((s) => ({ ...s, newLines }));
  }

  // A loading log is not empty, since its stored entries have not arrived yet.
  private syncStatus(): void {
    const loading = this.internal.telem.value().status.variant === "loading";
    const empty = this.entries.length === 0 && !loading;
    const blank = this.entries.length === 0 && loading;
    const s = this.state;
    if (empty === s.empty && loading === s.loading && blank === s.blank) return;
    this.setState((p) => ({ ...p, empty, loading, blank }));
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
      scrollbar: scrolling
        ? layoutScrollbar(lines, view, rows, stored, this.state)
        : null,
      position: scrolling ? shown.toString() : "",
    };
  }

  draw({ lines, rows, scrollbar }: Layout): void {
    const { internal: paint } = this;
    const canvas = paint.render[CANVAS];
    const selected = selectedOf(this.state);
    if (selected != null) drawSelection(canvas, lines, paint, rows, selected);
    drawRows(canvas, lines, paint, rows);
    if (scrollbar == null) return;
    drawScrollbar(canvas, lines, paint, scrollbar);
    const { dragProgress, timeZone } = this.state;
    if (dragProgress < 0) return;
    const text = scrollbar.track(dragProgress).time.toPreciseString(timeZone);
    const font = paint.dragTimeFont;
    const width = paint.render.text.width(text, font);
    drawDragTime(canvas, lines, paint, scrollbar, { text, font, width });
  }

  afterDraw({ lines, rows, scrollbar, position }: Layout): void {
    this.drawn = rows.map((row) => this.entries[row.entry]);
    this.track = scrollbar?.track ?? null;
    const thumb =
      scrollbar == null
        ? null
        : {
            top: Math.round(scrollbar.y - box.top(lines.region)),
            height: Math.round(scrollbar.height),
          };
    const { thumb: prev } = this.state;
    const thumbChanged = prev?.top !== thumb?.top || prev?.height !== thumb?.height;
    if (this.state.position === position && !thumbChanged) return;
    this.setState((p) => ({ ...p, position, thumb }));
  }

  // Anchors the selection and the bottom of a paused view to their entries.
  private setAnchors(): void {
    const { entries, state } = this;
    const scroll = state.scrolling ? entries[this.scrollState.offset - 1] : undefined;
    this.anchors = { ...anchorsOf(entries, state), scroll };
  }

  // Moves the paused view and the selection back onto their anchored entries. An
  // evicted anchor maps to the oldest entry.
  private reanchor(): void {
    const { scrolling } = this.state;
    const { scroll } = this.anchors;
    const view = this.scrollState;
    if (this.seeking != null && scrolling) this.reach(this.seeking);
    else if (scroll != null && scrolling)
      view.offset = Math.max(
        topOf(this.lines).offset,
        locate(this.entries, scroll) + 1,
      );
    else if (scrolling) moveView(this.lines, view, 0);
    const next = reanchor(this.entries, this.anchors, this.state);
    if (next != null) this.setState((p) => ({ ...p, ...next }));
    this.setAnchors();
  }

  // Waits at the oldest entry while older pages can still reach the time. When no
  // stored sample does, the view stays there. Entries that share the time all show.
  private reach(time: bigint): void {
    const { lines, entries, scrollState: view } = this;
    moveView(lines, view, 0);
    if (entries.length === 0) return;
    const reached = time >= entries[0].timestamp.valueOf();
    const { wrapped } = this.internal.telem;
    if (!reached && wrapped.exhausted === false) {
      if (wrapped.live !== false) wrapped.seek?.(new TimeStamp(time));
      return;
    }
    if (reached) {
      const lo = array.partitionPoint(
        entries.length,
        (i) => entries[i].timestamp.valueOf() > time,
      );
      view.offset = Math.max(topOf(lines).offset, lo);
      view.tail = 0;
    }
    this.seeking = null;
  }

  seekProgress(progress: number): void {
    if (!this.state.scrolling || this.track == null) return;
    if (progress >= 1) {
      this.resume();
      return this.moved();
    }
    const { time, entry } = this.track(progress);
    const offset = entry == null ? 0 : locate(this.entries, entry) + 1;
    // The time finds an entry evicted since the render again.
    if (offset === 0) return this.seek(time.valueOf().toString());
    this.seeking = null;
    this.scrollState = {
      ...ZERO_SCROLL_STATE,
      offset: Math.max(topOf(this.lines).offset, offset),
    };
    this.moved();
  }

  seek(time: string): void {
    if (!this.state.scrolling) this.pause();
    const t = BigInt(time);
    const { telem } = this.internal;
    this.seeking = t;
    this.scrollState = { ...ZERO_SCROLL_STATE };
    telem.wrapped.seek?.(new TimeStamp(t));
    this.entries = telem.value().data;
    this.reanchor();
    this.moved();
  }

  selection(): Selection {
    const selected = selectedOf(this.state);
    if (selected == null) return { lines: [], partial: false };
    const { valueColors, telem } = this.internal;
    const { exhausted, live } = telem.wrapped;
    const partial =
      selected[0] === 0 &&
      selected[1] === SELECT_ALL_END &&
      (exhausted === false || live === false);
    return { lines: copyLines(this.lines, selected, valueColors), partial };
  }
}

export const REGISTRY: aether.ComponentRegistry = { [Log.TYPE]: Log };
