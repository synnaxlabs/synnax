// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log, type status } from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import {
  array,
  bounds,
  box,
  color,
  deep,
  type destructor,
  text,
  TimeSpan,
  TimeStamp,
  type TimeZone,
  xy,
} from "@synnaxlabs/x";
import { z } from "zod";

import { aether } from "@/aether/aether";
import { type Format, formatsOf, textOf } from "@/log/aether/format";
import { compile, find, searchZ } from "@/log/aether/search";
import { noopLogSourceSpec } from "@/log/aether/telem/noop";
import {
  type Filter,
  type LogEntry,
  type LogSource,
  logSourceSpecZ,
} from "@/log/aether/telem/types";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import { Draw2D, type SugaredOffscreenCanvasRenderingContext2D } from "@/vis/draw2d";
import { render } from "@/vis/render";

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
    wheelPos: z.number(),
    scrolling: z.boolean(),
    resumedAt: z.number().default(0),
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
    // filtered keeps only the lines that match the search.
    search: searchZ.extend({ filtered: z.boolean().default(false) }).prefault({}),
    // The oldest time a filtered log has read back to, as position holds a time. Empty
    // when no filter runs or the reads hold every stored sample.
    searchedTo: z.string().default(""),
    // A change of request jumps to the next match in direction.
    jump: z
      .object({ direction: directionZ, request: z.number() })
      .default({ direction: "next", request: 0 }),
    // reading while a jump reads stored samples, none when no match is left.
    jumpStatus: jumpStatusZ.default(""),
    telem: logSourceSpecZ.default(noopLogSourceSpec),
    font: text.levelZ.default("p"),
    color: color.colorZ.optional(),
    overshoot: xy.xyZ.default({ x: 0, y: 0 }),
    // position is the time of the entry at the bottom of a paused view: a decimal count
    // of nanoseconds, since a number cannot hold it exactly. Empty while live.
    position: z.string().default(""),
    selectionStart: z.number().default(-1),
    selectionEnd: z.number().default(-1),
    // While a drag selects, a selection end at a row of the view keeps following the
    // view. It turns into an entry once the drag ends.
    selecting: z.boolean().default(false),
    computedLineHeight: z.number().default(0),
    // The characters of the start and end lines where a selection starts and ends. A
    // negative character selects the whole lines.
    selectionStartChar: z.number().default(-1),
    selectionEndChar: z.number().default(-1),
    // The entry index of each row on screen, top to bottom.
    rowEntries: z.array(z.number()).default([]),
  });

const lineZ = z.object({ text: z.string(), color: z.string() });

/** A selected line as a copy writes it. An empty color follows the theme. */
export interface Line extends z.infer<typeof lineZ> {}

const selectionZ = z.object({ lines: z.array(lineZ), partial: z.boolean() });

/**
 * The selected lines as a copy writes them. partial is true when the selection is a
 * select-all and the channels store values the log does not hold.
 */
export interface Selection extends z.infer<typeof selectionZ> {}

const pointZ = z.object({ entry: z.number(), char: z.number() });

/** A character of the line of an entry, as prefix and value show it. */
export interface Point extends z.infer<typeof pointZ> {}

export const methodsZ = {
  /** Returns the selection at the time of the call. */
  selection: z.function({ input: z.tuple([]), output: selectionZ }),
  /** Returns the character nearest a position in the log's region. */
  hit: z.function({ input: z.tuple([xy.xyZ]), output: pointZ }),
};

/**
 * A selection end that follows the newest entry, so select-all needs no entry count
 * from the worker.
 */
export const SELECT_ALL_END = Number.MAX_SAFE_INTEGER;

const MAX_ROWS = 1_000_000;
const SELECT_ROW = SELECT_ALL_END - MAX_ROWS;

/**
 * Returns a selection end at a row of the view, counted from the top. While the state
 * is selecting, the end follows the view. The first render after that turns it into
 * the entry the row shows. A row past the last row is the last row.
 */
export const selectRow = (row: number): number =>
  SELECT_ROW + Math.min(Math.max(0, row), MAX_ROWS - 1);

const SCROLLBAR_RENDER_THRESHOLD = 0.98;
const SCROLLBAR_WIDTH = 6;
// Floor on the thumb so it stays visible at the entry cap, where the proportional
// height falls below a pixel.
const SCROLLBAR_MIN_HEIGHT = 32;
const CANVAS: render.Canvas2DVariant = "lower2d";
// A paused view this many lines or fewer from either end of the entries reads more.
const LOAD_MARGIN = 200;
const CONTENT_PADDING = 6;
// The fewest characters of a value beside its prefix. With less room, the value starts
// on the row below its prefix and uses the full width.
const MIN_VALUE_COLUMNS = 16;

// Per-theme prefix color muting — multiplied with the base color's HSLA.
const DARK_PREFIX = { hue: 1, saturation: 0.8, lightness: 0.85, alpha: 0.95 };
const LIGHT_PREFIX = { hue: 1, saturation: 0.8, lightness: 0.8, alpha: 0.8 };

interface InternalState {
  theme: theme.Theme;
  render: render.Context;
  draw2d: Draw2D;
  telem: telem.MemoizedSource<LogEntry[], LogSource>;
  formats: Record<string, Format>;
  textColor: color.Color;
  prefixColors: Record<string, color.Color>;
  defaultPrefixColor: color.Color;
  // Cached per-channel value colors to avoid repeated lookups in render loop.
  valueColors: Record<string, color.Color>;
  // Display name per channel (alias if set, otherwise server name).
  displayNames: Record<string, string>;
  // Padding to align channel names to the same width in the log.
  namePadding: Record<string, string>;
  charWidth: number;
  lineHeight: number;
  // Downward nudge aligning the selection band with glyph ink (see measureInkOffsetY).
  selectionOffsetY: number;
  selectionColor: color.Color;
  // Matches the search everywhere in a value, or null when there is no valid search.
  pattern: RegExp | null;
  matchColor: color.Color;
  stopListeningTelem?: destructor.Destructor;
  stopListeningRestore?: destructor.Destructor;
}

// One line of pixels on screen. A wrapped entry has one row per piece of its value,
// which starts at start in the entry's value. A day row shows its text in prefix, above
// entry.
interface Row {
  entry: number;
  prefix: string;
  value: string;
  start: number;
  channelKey: string;
  first: boolean;
  day?: boolean;
}

// How an entry splits into rows. The first lead rows hold no value.
interface EntryLayout {
  entry: number;
  prefix: string;
  value: string;
  channelKey: string;
  indent: string;
  columns: number;
  lead: number;
  rows: number;
  // starts holds where each row of a value with wide characters starts.
  starts?: number[];
}

interface ScrollbackState {
  offset: number;
  // tail is the rows of the entry at offset that sit below the view.
  tail: number;
  scrollRef: number;
  // moved is the rows the wheel has already moved the view.
  moved: number;
  // Whether the viewport has moved off the newest entry since the pause began.
  awayFromEnd: boolean;
}

// The entries at the selection ends and at the bottom of the paused view.
interface Anchors {
  start?: LogEntry;
  end?: LogEntry;
  scroll?: LogEntry;
}

const ZERO_SCROLLBACK: ScrollbackState = {
  offset: 0,
  tail: 0,
  scrollRef: 0,
  moved: 0,
  awayFromEnd: false,
};

const measureCharWidth = (
  canvas: SugaredOffscreenCanvasRenderingContext2D,
  t: theme.Theme,
  level: text.Level,
): number => {
  canvas.font = theme.fontString(t, { level, variant: "code" });
  return canvas.measureText("M").width;
};

// Returns the offset that centers code-font ink in a row drawn from its top. Canvas
// positions the em box, not the ink, which sits a few pixels lower.
const measureInkOffsetY = (
  canvas: SugaredOffscreenCanvasRenderingContext2D,
  t: theme.Theme,
  level: text.Level,
  rowHeight: number,
): number => {
  canvas.font = theme.fontString(t, { level, variant: "code" });
  const m = canvas.measureText("0M[]g_");
  const inkTop = m.fontBoundingBoxAscent - m.actualBoundingBoxAscent;
  const inkHeight = m.actualBoundingBoxAscent + m.actualBoundingBoxDescent;
  return inkTop - (rowHeight - inkHeight) / 2;
};

const muteColor = (c: color.Crude, theme: theme.Theme): color.Color => {
  const p = theme.dark ? DARK_PREFIX : LIGHT_PREFIX;
  const [h, s, l, a] = color.hsla(c);
  return color.fromHSLA([
    Math.min(360, Math.round(h * p.hue)),
    Math.min(100, Math.round(s * p.saturation)),
    Math.min(100, Math.round(l * p.lightness)),
    Math.min(1, a * p.alpha),
  ]);
};

const SECOND_NANOS = TimeSpan.SECOND.valueOf();

const lineTime = (stamp: TimeStamp, precision: number, timeZone: TimeZone): string => {
  const nanos = ((stamp.valueOf() % SECOND_NANOS) + SECOND_NANOS) % SECOND_NANOS;
  const time = new TimeStamp(stamp.valueOf() - nanos).toString("time", timeZone);
  if (precision === 0) return time;
  return `${time}.${String(nanos).padStart(9, "0").slice(0, precision)}`;
};

const dayText = ({ timestamp }: LogEntry, timeZone: TimeZone): string =>
  new Date(new TimeStamp(timestamp).milliseconds).toLocaleDateString("en-US", {
    weekday: "short",
    month: "short",
    day: "numeric",
    year: "numeric",
    timeZone: timeZone === "UTC" ? "UTC" : undefined,
  });

const sameDay = (a: LogEntry, b: LogEntry, timeZone: TimeZone): boolean =>
  new TimeStamp(a.timestamp).isSameDay(new TimeStamp(b.timestamp), timeZone);

// East Asian characters take two columns of a monospace font. An emoji takes two
// already, as a surrogate pair.
const WIDE =
  /[\u1100-\u115f\u2e80-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe30-\ufe6f\uff00-\uff60\uffe0-\uffe6]/;

// Returns the columns that the characters of value from start to end take.
const columnsOf = (value: string, start: number, end: number): number => {
  let columns = 0;
  for (let i = start; i < end; i++) columns += WIDE.test(value[i]) ? 2 : 1;
  return columns;
};

// Returns where each row of a value with wide characters starts.
const wrapStarts = (value: string, columns: number): number[] => {
  const starts = [0];
  let used = 0;
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    const width = WIDE.test(value[i]) ? 2 : 1;
    if (used > 0 && used + width > columns && (code < 0xdc00 || code > 0xdfff)) {
      starts.push(i);
      used = 0;
    }
    used += width;
  }
  return starts;
};

// Returns the filter of the source. An invalid regex filters nothing. A search matches
// the text the log draws, so it holds the format of each channel.
const filterOf = ({
  channels,
  channelDataTypes,
  search: { text, mode, filtered },
}: z.infer<typeof logStateZ>): Filter => {
  const search = { text, mode };
  if (!filtered || compile(search) == null) return { search: null, formats: {} };
  return { search, formats: formatsOf(channels, channelDataTypes) };
};

// Moves a wrap point off the second half of a surrogate pair, so a row never splits an
// emoji.
const wrapPoint = (value: string, at: number): number => {
  const code = value.charCodeAt(at);
  return code >= 0xdc00 && code <= 0xdfff ? at + 1 : at;
};

export class Log
  extends aether.Leaf<typeof logStateZ, InternalState, typeof methodsZ>
  implements aether.HandlersFromSchema<typeof methodsZ>
{
  static readonly TYPE = "log";
  static readonly z = logStateZ;
  override schema = Log.z;
  override methods = methodsZ;
  entries: LogEntry[] = [];
  // Copied, not shared: the scrollback branch mutates this in place.
  scrollState: ScrollbackState = { ...ZERO_SCROLLBACK };
  // Render key for requestRender — allocated once, not per call.
  private renderKey: string = "";
  // A source change can insert or evict entries before the anchors, so their positions
  // are found again by identity.
  private anchors: Anchors = {};
  // The position to return to, until the entries reach it.
  private seeking: bigint | null = null;
  // The source and its streamed line count when the log paused. Null while live.
  private pause: { source: LogSource; streamed: number } | null = null;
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
  private readonly wideRows = new WeakMap<
    LogEntry,
    { columns: number; starts: number[] }
  >();

  get lineHeight(): number {
    return this.internal.lineHeight;
  }

  get totalHeight(): number {
    return Math.ceil(this.entries.length * this.internal.lineHeight);
  }

  get visibleLineCount(): number {
    return this.calcVisibleLineCount(this.internal.lineHeight);
  }

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    // Read before any setState below, which overwrites prevState.
    const wasVisible = this.prevState.visible;
    const lineTextChanged = LINE_TEXT_KEYS.some(
      (key) => !deep.equal(this.state[key], this.prevState[key]),
    );
    const jumped = this.state.jump.request !== this.prevState.jump.request;
    const searchChanged = !deep.equal(this.state.search, this.prevState.search);
    if (searchChanged) this.cursor = null;
    // A new pause starts its jumps from the view, past the matches that arrived live.
    if (!this.prevState.scrolling) this.cursor = null;
    i.render = render.Context.use(ctx);
    i.stopListeningRestore?.();
    i.stopListeningRestore = i.render.on2DRestore(() => {
      if (this.state.visible) this.requestRender();
    });
    i.theme = theming.use(ctx);
    i.draw2d = new Draw2D(i.render[CANVAS], i.theme);
    if (this.renderKey === "") {
      this.renderKey = `${this.type}-${this.key}`;
      if (this.state.scrolling && this.state.position !== "")
        this.seeking = BigInt(this.state.position);
    }

    i.textColor = this.state.color ?? i.theme.colors.gray.l11;

    i.lineHeight = i.theme.typography[this.state.font].size * i.theme.sizes.base;
    const canvas = i.render[CANVAS];
    i.charWidth = measureCharWidth(canvas, i.theme, this.state.font);
    i.selectionOffsetY = measureInkOffsetY(
      canvas,
      i.theme,
      this.state.font,
      i.lineHeight,
    );

    const channelEntries = this.state.channels;
    const prevEntries = this.prevState.channels;
    const channelsChanged = channelEntries !== prevEntries;
    const channelKeys = channelEntries.map((e) => e.channel);
    const configs: Record<string, log.ChannelEntry> = {};
    for (const entry of channelEntries) configs[entry.channel] = entry;

    // Rebuild color caches only when the channel colors or base color changed.
    const colorChanged =
      !color.equals(this.state.color, this.prevState.color) ||
      this.state.channelColors !== this.prevState.channelColors;
    if (colorChanged || i.prefixColors == null) {
      i.defaultPrefixColor = muteColor(i.textColor, i.theme);
      i.prefixColors = {};
      i.valueColors = {};
      for (const [key, c] of Object.entries(this.state.channelColors)) {
        i.prefixColors[key] = muteColor(c, i.theme);
        i.valueColors[key] = c;
      }
    }
    const formats = formatsOf(channelEntries, this.state.channelDataTypes);
    // A new format changes the text a jump matches, so its verdicts go stale.
    if (!deep.equal(formats, i.formats)) this.unmatched = new WeakSet();
    i.formats = formats;

    i.selectionColor = color.setOpacity(i.theme.colors.primary.z, 0.25);
    i.matchColor = color.setOpacity(i.theme.colors.warning.z, 0.4);

    i.telem = telem.useSource(ctx, this.state.telem, i.telem);

    // Always call setChannels — the source short-circuits if unchanged. This handles
    // both initial setup (where prevState === state) and subsequent changes.
    i.telem.wrapped.setChannels?.(channelKeys);
    const { text, mode } = this.state.search;
    i.pattern = compile({ text, mode }, "g");
    const filter = filterOf(this.state);
    // A new filter reloads the entries, so a paused view returns to its time.
    if (
      this.state.scrolling &&
      this.seeking == null &&
      !deep.equal(filter, filterOf(this.prevState))
    )
      this.seeking =
        this.entries[this.scrollState.offset - 1]?.timestamp.valueOf() ?? null;
    i.telem.wrapped.setFilter?.(filter);
    const { data } = i.telem.value();
    this.entries = data;

    // Compute display names (alias takes priority over server name) and padding.
    const namesChanged =
      channelsChanged ||
      this.state.channelNames !== this.prevState.channelNames ||
      i.displayNames == null;
    if (namesChanged) {
      i.displayNames = {};
      for (const [key, cfg] of Object.entries(configs))
        i.displayNames[key] = cfg.alias || this.state.channelNames[key] || String(key);
      const maxLen = Math.max(0, ...Object.values(i.displayNames).map((n) => n.length));
      i.namePadding = {};
      for (const [key, name] of Object.entries(i.displayNames))
        i.namePadding[key] = " ".repeat(maxLen - name.length);
    }

    const { scrolling, wheelPos } = this.state;
    const lh = i.lineHeight;

    // Scrollback: snapshot the current position when the user first pauses scrolling.
    const justEnteredScrollback = this.state.scrolling && !this.prevState.scrolling;
    if (justEnteredScrollback) {
      this.seeking = null;
      const off = this.entries.length;
      this.scrollState = {
        offset: off,
        tail: 0,
        scrollRef: this.state.wheelPos,
        moved: 0,
        awayFromEnd: false,
      };
    } else if (scrolling) {
      // Adjust viewport offset based on wheel delta from the snapshot reference.
      const { scrollState } = this;
      const dist = Math.ceil((wheelPos - scrollState.scrollRef) / lh);
      if (dist !== scrollState.moved) this.seeking = null;
      this.moveView(dist - scrollState.moved, lh);
      scrollState.moved = dist;
      // Clamp: if scrolled to top, lock wheel position to prevent over-scroll.
      if (this.atTop(this.calcTop(lh))) {
        const { wheelPos: locked } = this.prevState;
        scrollState.moved = Math.ceil((locked - scrollState.scrollRef) / lh);
        this.setState((s) => ({ ...s, wheelPos: locked }));
      }
      // Auto-resume live mode when the viewport is back on the newest entry. A pause
      // taken at the bottom starts there, so it takes a return or a downward scroll. A
      // drag selection that reaches the bottom counts as a pause taken there. A view
      // that waits for its time stays paused.
      if (scrollState.offset < this.entries.length || scrollState.tail > 0)
        scrollState.awayFromEnd = true;
      else if (this.state.selecting)
        Object.assign(scrollState, {
          scrollRef: wheelPos,
          moved: 0,
          awayFromEnd: false,
        });
      else if (
        this.seeking == null &&
        i.telem.wrapped.live !== false &&
        (scrollState.awayFromEnd || dist < 0)
      ) {
        this.setState((s) => ({
          ...s,
          scrolling: false,
          resumedAt: performance.now(),
        }));
        i.telem.wrapped.resume?.();
      }
    }

    // A selection of characters keeps its whole lines when their text changes.
    if (lineTextChanged && this.state.selectionStartChar >= 0)
      this.setState((s) => ({ ...s, selectionStartChar: -1, selectionEndChar: -1 }));
    this.setAnchors(this.state.selectionStart, this.state.selectionEnd);
    i.stopListeningTelem?.();
    i.stopListeningTelem = i.telem.onChange(() => {
      this.entries = this.internal.telem.value().data;
      this.reanchor();
      this.jump();
      // A page that kept no lines under the filter waits for a scroll to read on,
      // unless the view still seeks its time.
      this.loadNearEdges(
        this.seeking == null && this.internal.telem.wrapped.stalled === true,
      );
      // After the reads start, so a log between two pages does not show as empty.
      this.syncStatus(this.internal.telem.value().status);
      this.syncNewLines();
      if (this.state.visible) this.requestRender();
    });
    if (!scrolling && this.prevState.scrolling) i.telem.wrapped.resume?.();
    this.syncNewLines();
    // A jump sets state, which overwrites prevState, so it runs after the last read of
    // prevState. A live log has no jump to run or report.
    if (!this.state.scrolling || searchChanged) this.endJump("");
    if (this.state.scrolling && jumped && this.state.jump.request > 0) {
      const { direction } = this.state.jump;
      this.jumping = direction;
      this.origin = this.originOf(direction);
      this.unmatched = new WeakSet();
      this.jump();
    }
    this.loadNearEdges();
    this.syncStatus(i.telem.value().status);
    if (!this.state.visible && !wasVisible) return;
    this.requestRender();
  }

  // Moves the view to the next match of a pending jump. With no match in the entries,
  // it reads more in the jump's direction until the stored samples run out.
  private jump(): void {
    const direction = this.jumping;
    const { pattern, telem, lineHeight } = this.internal;
    if (direction == null) return;
    if (!this.state.scrolling) return this.endJump("");
    if (pattern == null) return this.endJump("");
    const { entries } = this;
    const { formats } = this.internal;
    const { unmatched } = this;
    const step = direction === "next" ? 1 : -1;
    const { origin } = this;
    const located = origin == null ? -1 : this.locate(origin.entry);
    const from =
      located < 0
        ? direction === "next"
          ? -1
          : entries.length
        : located - (origin?.passed === true ? 0 : step);
    const matches = (entry: LogEntry): boolean => {
      if (unmatched.has(entry)) return false;
      if (find(pattern, textOf(entry.value, formats[entry.channelKey])).length > 0)
        return true;
      unmatched.add(entry);
      return false;
    };
    let i = from + step;
    while (i >= 0 && i < entries.length && !matches(entries[i])) i += step;
    if (i < 0 || i >= entries.length) {
      const { wrapped } = telem;
      const ended =
        direction === "next" ? wrapped.live !== false : wrapped.exhausted !== false;
      if (ended) return this.endJump("none");
      if (direction === "next") wrapped.loadNewer?.();
      else wrapped.loadOlder?.();
      if (this.state.jumpStatus !== "reading")
        this.setState((s) => ({ ...s, jumpStatus: "reading" }));
      return;
    }
    this.cursor = entries[i];
    this.seeking = null;
    this.scrollState.offset = i + 1;
    this.scrollState.tail = 0;
    // Up to half a screen of rows below the match, as lines below it can wrap, while
    // the first row of the match stays on screen. A match on the first screen shows
    // from the top.
    const capacity = this.calcRowCapacity(lineHeight);
    const { rows } = this.layoutEntry(i);
    const onFirstScreen = i + 1 < this.calcTop(lineHeight).offset;
    const spare = Math.max(capacity - 1, 1) - rows;
    const down = spare >= 0 ? Math.min(Math.floor(capacity / 2), spare) : spare;
    this.moveView(onFirstScreen ? 0 : -down, lineHeight);
    // Only a scroll after the jump counts toward resuming.
    this.scrollState.scrollRef = this.state.wheelPos;
    this.scrollState.moved = 0;
    this.scrollState.awayFromEnd = this.scrollState.offset < entries.length;
    this.anchors.scroll = entries[this.scrollState.offset - 1];
    this.endJump("");
    this.requestRender();
  }

  // Returns where a new jump scans from: past its last match, or else from the first
  // line in its direction from the view.
  private originOf(direction: Direction): { entry: LogEntry; passed: boolean } | null {
    const located = this.cursor == null ? -1 : this.locate(this.cursor);
    if (located >= 0) return { entry: this.entries[located], passed: true };
    const { offset } = this.scrollState;
    const first = direction === "next" ? offset : offset - 1;
    if (this.entries[first] != null)
      return { entry: this.entries[first], passed: false };
    const behind = this.entries[direction === "next" ? first - 1 : first + 1];
    return behind == null ? null : { entry: behind, passed: true };
  }

  private endJump(status: JumpStatus): void {
    this.jumping = null;
    if (this.state.jumpStatus !== status)
      this.setState((s) => ({ ...s, jumpStatus: status }));
  }

  // A log out of view reads no pages. A filtered view its lines do not fill reads older
  // pages until they fill it or reach the first stored sample, even when stalled.
  private loadNearEdges(stalled = false): void {
    if (!this.state.visible) return;
    const { wrapped } = this.internal.telem;
    const { offset } = this.scrollState;
    const near = this.state.scrolling && !stalled;
    if (
      (this.filtered && this.unfilled()) ||
      (near && offset - this.visibleLineCount <= LOAD_MARGIN)
    )
      wrapped.loadOlder?.();
    if (near && this.entries.length - offset <= LOAD_MARGIN) wrapped.loadNewer?.();
  }

  private get filtered(): boolean {
    return this.state.search.filtered && this.internal.pattern != null;
  }

  // Returns whether the rows of every entry fit in the view with rows to spare.
  private unfilled(): boolean {
    const capacity = this.calcRowCapacity(this.internal.lineHeight);
    let rows = 0;
    for (let i = 0; i < this.entries.length && rows < capacity; i++)
      rows += this.layoutEntry(i).rows + (this.startsDay(i) ? 1 : 0);
    return rows < capacity;
  }

  private syncNewLines(): void {
    const source = this.internal.telem.wrapped;
    const streamed = source.streamedLines ?? 0;
    if (!this.state.scrolling) this.pause = null;
    // A new source counts from zero, so the count restarts from it.
    else if (this.pause?.source !== source) this.pause = { source, streamed };
    const newLines = this.pause == null ? 0 : streamed - this.pause.streamed;
    if (newLines !== this.state.newLines) this.setState((s) => ({ ...s, newLines }));
  }

  // A loading log is not empty, since its stored entries have not arrived yet. Nor is a
  // filtered log with older samples left to search.
  private syncStatus(s: status.Status): void {
    const loading = s.variant === "loading";
    const searching = this.filtered && this.internal.telem.wrapped.exhausted === false;
    const empty = this.entries.length === 0 && !loading && !searching;
    const blank = this.entries.length === 0 && loading;
    const searchedTo = this.searchedTo();
    if (
      empty === this.state.empty &&
      loading === this.state.loading &&
      blank === this.state.blank &&
      searchedTo === this.state.searchedTo
    )
      return;
    this.setState((p) => ({ ...p, empty, loading, blank, searchedTo }));
  }

  private searchedTo(): string {
    const { reached, exhausted } = this.internal.telem.wrapped;
    if (!this.filtered || exhausted !== false) return "";
    return reached?.valueOf().toString() ?? "";
  }

  override afterDelete(): void {
    const { telem, stopListeningRestore } = this.internal;
    stopListeningRestore?.();
    telem.cleanup?.();
    this.requestRender();
  }

  private requestRender(): void {
    this.internal.render.loop.set({
      key: this.renderKey,
      render: () => this.render(),
      priority: "high",
      canvases: [CANVAS],
    });
  }

  private calcRowCapacity(lh: number): number {
    return Math.floor((box.height(this.state.region) - CONTENT_PADDING * 2) / lh);
  }

  private calcVisibleLineCount(lh: number): number {
    return Math.min(this.calcRowCapacity(lh), this.entries.length);
  }

  // Returns the view that starts at the first row of the oldest entry.
  private calcTop(lh: number): { offset: number; tail: number } {
    const capacity = this.calcRowCapacity(lh);
    let rows = 0;
    for (let end = 1; end <= this.entries.length; end++) {
      const { rows: entryRows } = this.layoutEntry(end - 1);
      const total = rows + entryRows + (this.startsDay(end - 1) ? 1 : 0);
      if (total > capacity) {
        if (total - capacity >= entryRows)
          return { offset: Math.max(1, end - 1), tail: 0 };
        return { offset: end, tail: total - capacity };
      }
      rows = total;
    }
    return { offset: this.entries.length, tail: 0 };
  }

  private position(offset: number, tail: number): number {
    if (tail === 0) return offset;
    return offset - tail / this.layoutEntry(offset - 1).rows;
  }

  private calcMinOffset(lh: number): number {
    return this.calcTop(lh).offset;
  }

  private atTop(top: { offset: number; tail: number }): boolean {
    const { offset, tail } = this.scrollState;
    return offset < top.offset || (offset === top.offset && tail >= top.tail);
  }

  // Moves the paused view by rows, up when rows is positive, and stops at either end.
  private moveView(rows: number, lh: number): void {
    const view = this.scrollState;
    if (view.offset > this.entries.length)
      [view.offset, view.tail] = [this.entries.length, 0];
    if (view.offset > 0)
      view.tail = Math.min(view.tail, this.layoutEntry(view.offset - 1).rows - 1);
    const top = this.calcTop(lh);
    if (view.offset < top.offset) [view.offset, view.tail] = [top.offset, top.tail];
    for (; rows > 0 && !this.atTop(top); rows--)
      if (view.tail < this.layoutEntry(view.offset - 1).rows - 1) view.tail++;
      else [view.offset, view.tail] = [view.offset - 1, 0];
    for (; rows < 0 && (view.offset < this.entries.length || view.tail > 0); rows++)
      if (view.tail > 0) view.tail--;
      else {
        view.offset++;
        view.tail = this.layoutEntry(view.offset - 1).rows - 1;
      }
  }

  private layoutEntry(entry: number): EntryLayout {
    const { prefix, value, channelKey } = this.formatEntry(this.entries[entry]);
    const width = box.width(this.state.region) - CONTENT_PADDING * 2 - SCROLLBAR_WIDTH;
    const fullColumns = Math.floor(width / this.internal.charWidth);
    const columns = fullColumns - prefix.length;
    const base = { entry, prefix, value, channelKey };
    const wide = WIDE.test(value);
    const startsOf = (cols: number): number[] => this.wrapStarts(entry, value, cols);
    const rowsOf = (cols: number): { rows: number; starts?: number[] } => {
      if (value.length === 0) return { rows: 1 };
      if (!wide) return { rows: Math.ceil(value.length / cols) };
      const starts = startsOf(cols);
      return { rows: starts.length, starts };
    };
    const fits =
      value.length === 0 ||
      (wide ? startsOf(columns).length === 1 : value.length <= columns);
    if (fits || columns >= MIN_VALUE_COLUMNS)
      return {
        ...base,
        indent: " ".repeat(prefix.length),
        columns,
        lead: 0,
        ...rowsOf(columns),
      };
    const ownColumns = Math.max(1, fullColumns);
    const own = rowsOf(ownColumns);
    return {
      ...base,
      indent: "",
      columns: ownColumns,
      lead: 1,
      ...own,
      rows: 1 + own.rows,
    };
  }

  // Returns the row starts of a wide value, which only change with the width.
  private wrapStarts(entry: number, value: string, columns: number): number[] {
    const key = this.entries[entry];
    const held = this.wideRows.get(key);
    if (held?.columns === columns) return held.starts;
    const starts = wrapStarts(value, columns);
    this.wideRows.set(key, { columns, starts });
    return starts;
  }

  private rowOf(layout: EntryLayout, row: number): Row {
    const { entry, prefix, value, channelKey, indent, columns, lead, starts } = layout;
    const at = (row - lead) * columns;
    const start = starts != null ? starts[row - lead] : wrapPoint(value, at);
    const end =
      starts != null ? starts[row - lead + 1] : wrapPoint(value, at + columns);
    return {
      entry,
      prefix: row === 0 ? prefix : indent,
      value: row < lead ? "" : value.slice(start, end),
      start: row < lead ? 0 : start,
      channelKey,
      first: row === 0,
    };
  }

  // Returns whether a day row sits above the entry. Times with no date need no day.
  private startsDay(entry: number): boolean {
    if (this.state.timestampsHidden) return false;
    return (
      entry === 0 ||
      !sameDay(this.entries[entry], this.entries[entry - 1], this.state.timeZone)
    );
  }

  private dayRow(entry: number): Row {
    const prefix = dayText(this.entries[entry], this.state.timeZone);
    return {
      entry,
      prefix,
      value: "",
      start: 0,
      channelKey: "",
      first: false,
      day: true,
    };
  }

  // Lays out the rows that fit above the entry at end, less its bottom tail rows, and
  // cuts the top entry to fit.
  private fitRows(end: number, tail: number, capacity: number): Row[] {
    const rows: Row[] = [];
    let last = tail;
    for (let i = end - 1; i >= 0 && rows.length < capacity; i--) {
      const layout = this.layoutEntry(i);
      const bottom = layout.rows - 1 - Math.min(last, layout.rows - 1);
      const top = Math.max(0, bottom + 1 - (capacity - rows.length));
      for (let row = bottom; row >= top; row--) rows.push(this.rowOf(layout, row));
      if (rows.length < capacity && this.startsDay(i)) rows.push(this.dayRow(i));
      last = 0;
    }
    return rows.reverse();
  }

  // Returns the rows of the view over the current entries.
  private viewRows(): Row[] {
    const { scrolling } = this.state;
    const end = scrolling ? this.scrollState.offset : this.entries.length;
    const tail = scrolling ? this.scrollState.tail : 0;
    return this.layoutRows(end, tail, this.internal.lineHeight);
  }

  // The top row always names the day of the rows below it.
  private layoutRows(end: number, tail: number, lh: number): Row[] {
    const capacity = this.calcRowCapacity(lh);
    const rows = this.fitRows(end, tail, capacity);
    if (this.state.timestampsHidden || capacity < 2 || rows.length === 0) return rows;
    if (rows[0].day) return rows;
    const pinned = this.fitRows(end, tail, capacity - 1);
    if (pinned[0].day) return pinned;
    return [this.dayRow(pinned[0].entry), ...pinned];
  }

  render(): render.Cleanup | undefined {
    const { render: renderCtx, lineHeight: lh, draw2d } = this.internal;
    const region = this.state.region;
    if (this.deleted || box.areaIsZero(region)) return undefined;
    if (!this.state.visible) return () => renderCtx.erase(region, xy.ZERO, CANVAS);

    const end = this.state.scrolling ? this.scrollState.offset : this.entries.length;
    const rows = this.viewRows();
    const rowEntries = rows.map((row) => row.entry);
    const selectionEnd = this.resolveRow(rowEntries);
    const resolved = !this.state.selecting && selectionEnd !== this.state.selectionEnd;
    const shown = this.seeking ?? this.entries[end - 1]?.timestamp.valueOf() ?? "";
    const position = this.state.scrolling ? shown.toString() : "";

    if (
      this.state.position !== position ||
      this.state.computedLineHeight !== lh ||
      resolved ||
      !array.equal(this.state.rowEntries, rowEntries)
    )
      this.setState((s) => ({
        ...s,
        position,
        computedLineHeight: lh,
        rowEntries,
        selectionEnd: resolved ? selectionEnd : s.selectionEnd,
      }));
    if (resolved) this.setAnchors(this.state.selectionStart, selectionEnd);

    const reg = this.state.region;
    const clearScissor = renderCtx.scissor(reg, xy.ZERO, [CANVAS]);
    this.renderSelection(draw2d, rows, lh);
    this.renderMatches(draw2d, rows);
    this.renderElements(draw2d, rows, lh);
    this.renderScrollbar(draw2d, rows);
    clearScissor();
    const eraseRegion = box.copy(this.state.region);
    return ({ canvases }) =>
      renderCtx.erase(eraseRegion, this.state.overshoot, ...canvases);
  }

  // Returns the selection end, with a row of the view turned into its entry.
  private resolveRow(rowEntries: number[] = this.state.rowEntries): number {
    const { selectionEnd } = this.state;
    if (selectionEnd < SELECT_ROW || selectionEnd === SELECT_ALL_END)
      return selectionEnd;
    const row = Math.min(selectionEnd - SELECT_ROW, rowEntries.length - 1);
    return rowEntries.at(row) ?? -1;
  }

  // Returns where the rows sit in the times the source stores, from 0 to 1, or null
  // when the source does not know its oldest time.
  private timeShare(rows: Row[]): { top: number; bottom: number } | null {
    const range = this.internal.telem.wrapped.timeRange;
    if (range == null || rows.length === 0) return null;
    const start = range.start.valueOf();
    const total = Number(range.end.valueOf() - start);
    if (total <= 0) return null;
    const share = (row: Row): number =>
      Number(this.entries[row.entry].timestamp.valueOf() - start) / total;
    const clamp = (value: number): number =>
      bounds.clamp({ lower: 0, upper: 1 }, value);
    return { top: clamp(share(rows[0])), bottom: clamp(share(rows[rows.length - 1])) };
  }

  private renderScrollbar(draw2d: Draw2D, rows: Row[]): void {
    if (!this.state.scrolling) return;
    const reg = this.state.region;
    const regHeight = box.height(reg);
    const shown = this.timeShare(rows);
    // A view that spans the stored times can still hide lines, which only line counts
    // can place.
    if (shown != null && shown.bottom - shown.top < SCROLLBAR_RENDER_THRESHOLD) {
      const proportional = (shown.bottom - shown.top) * regHeight;
      const height = Math.min(Math.max(proportional, SCROLLBAR_MIN_HEIGHT), regHeight);
      const outside = shown.top + 1 - shown.bottom;
      const progress = outside <= 0 ? 0 : shown.top / outside;
      this.drawThumb(draw2d, box.top(reg) + progress * (regHeight - height), height);
      return;
    }
    const { totalHeight } = this;
    if (totalHeight <= 0) return;
    const top = this.calcTop(this.internal.lineHeight);
    // Wrapped rows fit fewer entries on screen, so they shrink the thumb.
    const proportionalHeight =
      (regHeight / totalHeight) * regHeight * (top.offset / this.visibleLineCount);
    const upper = regHeight * SCROLLBAR_RENDER_THRESHOLD;
    if (proportionalHeight >= upper && top.tail === 0) return;
    const height = bounds.clamp(
      { lower: Math.min(SCROLLBAR_MIN_HEIGHT, upper), upper },
      proportionalHeight,
    );
    // The thumb travels the track less its own height, over the entries that sit
    // outside the viewport. Rows below the view count as a part of their entry.
    const { offset, tail } = this.scrollState;
    const scrollRange = this.entries.length - this.position(top.offset, top.tail);
    const distFromEnd = this.entries.length - this.position(offset, tail);
    const progress =
      scrollRange <= 0
        ? 0
        : bounds.clamp({ lower: 0, upper: 1 }, distFromEnd / scrollRange);
    this.drawThumb(
      draw2d,
      box.bottom(reg) - height - progress * (regHeight - height),
      height,
    );
  }

  private drawThumb(draw2d: Draw2D, y: number, height: number): void {
    const reg = this.state.region;
    draw2d.container({
      region: box.construct(
        { x: box.right(reg) - SCROLLBAR_WIDTH, y },
        { width: SCROLLBAR_WIDTH, height },
      ),
      bordered: false,
      backgroundColor: (t: theme.Theme) => t.colors.gray.l6,
    });
  }

  // A selection endpoint past the last entry anchors to the last entry, unless it is
  // SELECT_ALL_END or a row of the view, which stay open. A select-all leaves its
  // start open too, so it covers the entries that older pages add.
  private setAnchors(selectionStart: number, selectionEnd: number): void {
    const last = this.entries.length - 1;
    const anchor = (i: number): LogEntry | undefined =>
      i >= SELECT_ROW ? undefined : this.entries[Math.min(i, last)];
    const all = selectionStart === 0 && selectionEnd === SELECT_ALL_END;
    this.anchors = {
      start: all ? undefined : anchor(selectionStart),
      end: anchor(selectionEnd),
      scroll: this.state.scrolling
        ? this.entries[this.scrollState.offset - 1]
        : undefined,
    };
  }

  // Returns the position of the entry, or -1 when it was evicted.
  private locate(entry: LogEntry): number {
    const time = entry.timestamp.valueOf();
    const lo = array.partitionPoint(
      this.entries.length,
      (i) => this.entries[i].timestamp.valueOf() >= time,
    );
    for (let i = lo; i < this.entries.length; i++) {
      if (this.entries[i] === entry) return i;
      if (this.entries[i].timestamp.valueOf() !== time) break;
    }
    return -1;
  }

  // Moves the paused view and the selection back onto their anchored entries. An
  // evicted anchor maps to the oldest entry.
  private reanchor(): void {
    const { start, end, scroll } = this.anchors;
    if (this.seeking != null && this.state.scrolling) this.seek(this.seeking);
    else if (scroll != null && this.state.scrolling) {
      const offset = Math.max(
        this.calcMinOffset(this.internal.lineHeight),
        this.locate(scroll) + 1,
      );
      this.scrollState.offset = offset;
      this.anchors.scroll = this.entries[offset - 1];
    } else if (this.state.scrolling) {
      this.moveView(0, this.internal.lineHeight);
      this.anchors.scroll = this.entries[this.scrollState.offset - 1];
    }
    const { selectionStart, selectionEnd, selectionStartChar, selectionEndChar } =
      this.state;
    if (selectionStart < 0 || selectionEnd < 0 || (start == null && end == null))
      return;
    const newStart = start == null ? selectionStart : this.locate(start);
    const newEnd = end == null ? selectionEnd : this.locate(end);
    if (newStart < 0 && newEnd < 0) {
      this.anchors = { scroll: this.anchors.scroll };
      this.setState((s) => ({ ...s, selectionStart: -1, selectionEnd: -1 }));
      return;
    }
    const [nextStart, nextEnd] = [Math.max(0, newStart), Math.max(0, newEnd)];
    this.setAnchors(nextStart, nextEnd);
    // An evicted point moves to the start of the oldest line.
    const charOf = (located: number, char: number): number =>
      located < 0 && char > 0 ? 0 : char;
    const [startChar, endChar] = [
      charOf(newStart, selectionStartChar),
      charOf(newEnd, selectionEndChar),
    ];
    if (
      nextStart === selectionStart &&
      nextEnd === selectionEnd &&
      startChar === selectionStartChar &&
      endChar === selectionEndChar
    )
      return;
    this.setState((s) => ({
      ...s,
      selectionStart: nextStart,
      selectionEnd: nextEnd,
      selectionStartChar: startChar,
      selectionEndChar: endChar,
    }));
  }

  // Waits at the oldest entry while older pages can still reach the time. When no
  // stored sample does, the view stays there. Entries that share the time all show.
  private seek(time: bigint): void {
    const { lineHeight, telem } = this.internal;
    this.moveView(0, lineHeight);
    if (this.entries.length === 0) return;
    const reached = time >= this.entries[0].timestamp.valueOf();
    const lo = reached
      ? array.partitionPoint(
          this.entries.length,
          (i) => this.entries[i].timestamp.valueOf() > time,
        )
      : 0;
    this.scrollState.offset = Math.max(this.calcMinOffset(lineHeight), lo);
    this.scrollState.tail = 0;
    // Reads that reached the time hold every line after it, so the oldest line the
    // filter kept is the place to stop.
    const readTo = telem.wrapped.reached?.valueOf();
    const readPast = readTo != null && readTo <= time;
    if (!reached && !readPast && telem.wrapped.exhausted === false) return;
    this.seeking = null;
    // A view that lands on the newest entry starts there, as a pause does.
    Object.assign(this.scrollState, {
      scrollRef: this.state.wheelPos,
      moved: 0,
      awayFromEnd: false,
    });
    this.anchors.scroll = this.entries[this.scrollState.offset - 1];
  }

  // Returns the selection as ordered points. A selection of whole lines runs from the
  // first character of its first line to past the last character of its last line.
  private selectionPoints(
    rowEntries: number[] = this.state.rowEntries,
  ): { start: Point; end: Point } | null {
    const { selectionStart, selectionStartChar, selectionEndChar } = this.state;
    const selectionEnd = this.resolveRow(rowEntries);
    if (selectionStart < 0 || selectionEnd < 0) return null;
    if (selectionStartChar < 0 || selectionEndChar < 0)
      return {
        start: { entry: Math.min(selectionStart, selectionEnd), char: 0 },
        end: { entry: Math.max(selectionStart, selectionEnd), char: Infinity },
      };
    const start = { entry: selectionStart, char: selectionStartChar };
    const end = { entry: selectionEnd, char: selectionEndChar };
    const reversed =
      end.entry < start.entry || (end.entry === start.entry && end.char < start.char);
    return reversed ? { start: end, end: start } : { start, end };
  }

  private renderSelection(draw2d: Draw2D, rows: Row[], lh: number): void {
    const points = this.selectionPoints(rows.map((row) => row.entry));
    if (points == null) return;
    const { start, end } = points;
    const { selectionColor, selectionOffsetY } = this.internal;
    const reg = this.state.region;
    rows.forEach((row, index) => {
      if (row.entry < start.entry || row.entry > end.entry) return;
      const from = row.entry === start.entry ? start.char : 0;
      const to = row.entry === end.entry ? end.char : Infinity;
      if (from === 0 && to === Infinity) {
        draw2d.container({
          region: box.construct(
            xy.translate(box.topLeft(reg), {
              x: 0,
              y: index * lh + CONTENT_PADDING + selectionOffsetY,
            }),
            { width: box.width(reg), height: lh },
          ),
          bordered: false,
          rounded: false,
          backgroundColor: selectionColor,
        });
        return;
      }
      if (row.day === true) return;
      const { prefix } = this.formatEntry(this.entries[row.entry]);
      const valueStart = prefix.length + row.start;
      const a = Math.max(from, row.first ? 0 : valueStart);
      const b = Math.min(to, valueStart + row.value.length);
      if (a >= b) return;
      const column = (char: number): number =>
        char < valueStart ? char : this.column(row, char - valueStart);
      this.drawSpan(draw2d, index, column(a), column(b), selectionColor);
    });
  }

  // Returns the column of the character at index in the row's value. A negative number
  // draws its sign one column left of the value.
  private column(row: Row, index: number): number {
    const sign = row.first && row.value[0] === "-" ? -1 : 0;
    return row.prefix.length + sign + columnsOf(row.value, 0, index);
  }

  // Draws a box behind the characters of a row from column start to end.
  private drawSpan(
    draw2d: Draw2D,
    index: number,
    start: number,
    end: number,
    fill: color.Color,
  ): void {
    const { charWidth, lineHeight, selectionOffsetY } = this.internal;
    const reg = this.state.region;
    draw2d.container({
      region: box.construct(
        {
          x: box.left(reg) + CONTENT_PADDING + start * charWidth,
          y: box.top(reg) + index * lineHeight + CONTENT_PADDING + selectionOffsetY,
        },
        { width: (end - start) * charWidth, height: lineHeight },
      ),
      bordered: false,
      rounded: false,
      backgroundColor: fill,
    });
  }

  private renderMatches(draw2d: Draw2D, rows: Row[]): void {
    const { pattern, matchColor } = this.internal;
    if (pattern == null) return;
    const matches = new Map<number, Array<[number, number]>>();
    rows.forEach((row, index) => {
      if (row.day === true || row.value.length === 0) return;
      let held = matches.get(row.entry);
      if (held == null) {
        const { value } = this.formatEntry(this.entries[row.entry]);
        held = find(pattern, value);
        matches.set(row.entry, held);
      }
      const end = row.start + row.value.length;
      for (const [from, to] of held) {
        // An empty match has nothing to draw.
        if (from === to || to <= row.start || from >= end) continue;
        const [a, b] = [Math.max(from, row.start), Math.min(to, end)];
        this.drawSpan(
          draw2d,
          index,
          this.column(row, a - row.start),
          this.column(row, b - row.start),
          matchColor,
        );
      }
    });
  }

  // channelNamesHidden is read from state (O(1)) rather than derived by scanning all
  // entries (O(n)). The render loop below is already O(n) over visible entries — adding
  // a second O(n) scan here just to answer a yes/no question would double the per-frame
  // work at up to 60fps.
  private formatEntry(
    entry: LogEntry,
    dated = false,
  ): {
    prefix: string;
    value: string;
    line: string;
    channelKey: string;
  } {
    const { channelNamesHidden, timestampsHidden, timeZone } = this.state;
    const { formats } = this.internal;
    const chKeyStr = String(entry.channelKey);
    const ts = !timestampsHidden
      ? lineTime(
          new TimeStamp(entry.timestamp),
          this.state.timestampPrecision,
          timeZone,
        )
      : "";
    const value = textOf(entry.value, formats[chKeyStr]);
    const { displayNames, namePadding } = this.internal;
    const name = displayNames[chKeyStr] ?? chKeyStr;
    const pad = namePadding[chKeyStr] ?? "";
    let prefix: string;
    if (!timestampsHidden && !channelNamesHidden) prefix = `${ts}  ${name}${pad}   `;
    else if (!timestampsHidden) prefix = `${ts}   `;
    else if (!channelNamesHidden) prefix = `${name}${pad}   `;
    else prefix = "";
    if (dated && ts !== "") {
      const date = new TimeStamp(entry.timestamp).toString("ISODate", timeZone);
      prefix = `${date} ${prefix}`;
    }
    // Continuation lines (\n) keep the prefix's alignment width as whitespace.
    if (entry.continuation) prefix = " ".repeat(prefix.length);
    return { prefix, value, line: prefix + value, channelKey: chKeyStr };
  }

  // A line cut at its start leaves out the date that a copy adds. A line the selection
  // holds no character of is left out.
  selection(): Selection {
    const points = this.selectionPoints();
    if (points == null) return { lines: [], partial: false };
    const { start, end } = points;
    const { valueColors, telem } = this.internal;
    const lines = this.entries.slice(start.entry, end.entry + 1).flatMap((entry, i) => {
      const from = i === 0 ? start.char : 0;
      const to = start.entry + i === end.entry ? end.char : Infinity;
      const dated = this.formatEntry(entry, true);
      // A cut that starts at or past the end of its line holds no character.
      if (to <= from || (from > 0 && from >= this.formatEntry(entry).line.length))
        return [];
      let text = dated.line;
      if (from > 0) text = this.formatEntry(entry).line.slice(from, to);
      else if (to !== Infinity)
        text = text.slice(
          0,
          to + dated.prefix.length - this.formatEntry(entry).prefix.length,
        );
      const lineColor = valueColors[dated.channelKey];
      return [{ text, color: lineColor == null ? "" : color.hex(lineColor) }];
    });
    const { exhausted, live } = telem.wrapped;
    const partial =
      start.entry === 0 &&
      end.entry === SELECT_ALL_END &&
      (exhausted === false || live === false);
    return { lines, partial };
  }

  // Lays the rows out again, since the entries can change between renders.
  hit({ x, y }: xy.XY): Point {
    const rows = this.viewRows();
    const { lineHeight, charWidth } = this.internal;
    const reg = this.state.region;
    if (rows.length === 0) return { entry: 0, char: 0 };
    const index = Math.floor((y - box.top(reg) - CONTENT_PADDING) / lineHeight);
    const row = rows[bounds.clamp({ lower: 0, upper: rows.length - 1 }, index)];
    if (row.day === true) return { entry: row.entry, char: 0 };
    const column = (x - box.left(reg) - CONTENT_PADDING) / charWidth;
    const { prefix } = this.formatEntry(this.entries[row.entry]);
    let at = this.column(row, 0);
    if (row.first && column < at)
      return { entry: row.entry, char: Math.max(0, Math.round(column)) };
    let i = 0;
    for (; i < row.value.length; i++) {
      const width = WIDE.test(row.value[i]) ? 2 : 1;
      if (column < at + width / 2) break;
      at += width;
    }
    return {
      entry: row.entry,
      char: prefix.length + row.start + wrapPoint(row.value, i),
    };
  }

  private renderElements(draw2D: Draw2D, rows: Row[], lh: number): void {
    const reg = this.state.region;
    const font = this.state.font;
    const { prefixColors, defaultPrefixColor, textColor, valueColors, charWidth } =
      this.internal;
    const regTopX = box.left(reg);
    const regTopY = box.top(reg);
    for (let i = 0; i < rows.length; i++) {
      const { prefix, value, channelKey, first } = rows[i];
      const entryColor = valueColors[channelKey] ?? textColor;
      const prefixColor = prefixColors[channelKey] ?? defaultPrefixColor;
      const posX = regTopX + CONTENT_PADDING;
      const posY = regTopY + i * lh + CONTENT_PADDING;
      draw2D.text({
        text: prefix,
        level: font,
        color: prefixColor,
        position: { x: posX, y: posY },
        variant: "code",
      });
      const valueX = posX + prefix.length * charWidth;
      const isNegative = first && value[0] === "-";
      const displayValue = isNegative ? value.slice(1) : value;
      if (isNegative)
        draw2D.text({
          text: "-",
          level: font,
          color: entryColor,
          position: { x: valueX - charWidth, y: posY },
          variant: "code",
        });
      draw2D.text({
        text: displayValue,
        level: font,
        color: entryColor,
        position: { x: valueX, y: posY },
        variant: "code",
      });
    }
  }
}

export const REGISTRY: aether.ComponentRegistry = { [Log.TYPE]: Log };
