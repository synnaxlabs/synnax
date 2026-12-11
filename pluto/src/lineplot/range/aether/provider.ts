// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, ranger, type Synnax } from "@synnaxlabs/client";
import type { theme } from "@synnaxlabs/lyra/theme";
import { bounds, box, TimeRange, TimeStamp, type xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { color as aetherColor } from "@/color/aether";
import { flux } from "@/flux/aether";
import type { lineplot } from "@/lineplot/aether";
import {
  type Bar,
  drawBars,
  drawFills,
  drawTooltip,
  hitTest,
  layout,
  stripHeight,
} from "@/lineplot/range/aether/strip";
import { ranger as aetherRanger } from "@/ranger/aether";
import { status } from "@/status/aether";
import { synnax } from "@/synnax/aether";
import { theming } from "@/theming/aether";
import { render } from "@/vis/render";

export const selectedStateZ = ranger.payloadZ.extend({
  viewport: bounds.boundsZ(),
});

export type SelectedState = z.infer<typeof selectedStateZ>;

export const providerStateZ = z.object({
  visible: z.boolean().optional().default(true),
  /** The menu of the hovered range is open, so its tooltip hides. */
  menuOpen: z.boolean().default(false),
  hovered: selectedStateZ.or(z.null()),
  count: z.number(),
  /** The strip's height in pixels, or 0 when no range is in view. */
  height: z.number().default(0),
});
export type ProviderState = z.infer<typeof providerStateZ>;

interface InternalState {
  retrieve: flux.Retrieve<aetherRanger.ListQuery, ranger.Range[]>;
  colors: flux.Retrieve<aetherColor.ListQuery, color.Named[]>;
  named: Map<color.Key, color.Named>;
  // The fetch window of each segment of the x axis.
  windows: TimeRange[];
  client: Synnax | null;
  render: render.Context;
  requestRender: render.Requestor;
  theme: theme.Theme;
  runAsync: status.ErrorHandler;
  // Draws the strip again when it next changes on its own.
  timer?: ReturnType<typeof setTimeout>;
}

export interface ProviderProps {
  /** The coordinates of the x axis. */
  coordinates: lineplot.Coordinates;
  region: box.Box;
  timeRange: TimeRange;
  /** The newest sample, when the x axis ends at it. */
  newest?: TimeStamp;
  /** The current time. Defaults to the system clock. */
  now?: TimeStamp;
}

export interface LayoutContext extends render.LayoutContext, ProviderProps {}

/** The bars of the strip in a frame, and what the provider writes after the frame. */
export interface Layout {
  props: ProviderProps;
  now: TimeStamp;
  /** The bars that the strip draws, inside the region. */
  bars: Bar[];
  lanes: number;
  /** The height of the strip in pixels. */
  height: number;
  /** The number of ranges with a bar on the axis. */
  count: number;
  /** The fetch window of each segment of the axis. */
  windows: TimeRange[];
  /** Milliseconds until the strip changes on its own, or undefined. */
  delay: number | undefined;
  /** The bar of the range whose menu is open, when the menu holds it. */
  held: Bar | null;
}

/** The bar under the pointer, and where the pointer is. */
export interface Hit {
  bar: Bar;
  cursor: xy.XY;
}

/** The pass of the range strip and its fills. */
export const STRIPS: render.Pass = { key: "strips", canvas: "upper2d" };
/** The pass of the range tooltip, which draws over the bands of the breaks. */
export const TOOLTIP: render.Pass = { key: "rangeTooltip", canvas: "upper2d" };
const PASSES = [STRIPS, TOOLTIP];

/**
 * The most ranges the annotation strip draws for one viewport. A denser viewport draws
 * none: the strip cannot label them legibly, and the Core answers a limited query in
 * key order, so drawing a truncated answer would show an arbitrary subset that changes
 * as the viewport moves.
 */
const MAX_ANNOTATIONS = 100;

// The fetch window is the viewport padded by its span on each side, so a pan or a live
// plot's slide requeries at most once per viewport span.
const WINDOW_SPANS = 3n;

// One over the cap, so a saturated answer is distinguishable from a full one.
const FETCH_LIMIT = Number(WINDOW_SPANS) * MAX_ANNOTATIONS + 1;

const pad = (viewport: TimeRange): TimeRange =>
  new TimeRange(
    viewport.start.sub(viewport.span),
    viewport.end.add(viewport.span),
  ).boundBy(TimeRange.MAX);

// Zooming in 2x also requeries, so a saturated answer does not blank the strip at
// every deeper zoom.
const covers = (window: TimeRange, viewport: TimeRange): boolean =>
  window.contains(viewport) &&
  window.span.valueOf() <= 2n * WINDOW_SPANS * viewport.span.valueOf();

// Redraw delays in milliseconds: each second for T+, and 15 Hz while a head pulses. A
// faster pulse repaints the whole canvas more often for no visible gain.
const CLOCK_PERIOD = 1000;
const HEAD_PERIOD = 66;
// The longest delay setTimeout accepts. It fires a longer one at once.
const MAX_DELAY = 2 ** 31 - 1;

export class Provider
  extends aether.Leaf<typeof providerStateZ, InternalState>
  implements render.Element<LayoutContext, Layout, Hit>
{
  static readonly TYPE = "range-provider";
  static readonly stateZ = providerStateZ;
  override schema = providerStateZ;
  readonly passes = PASSES;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.windows ??= [];
    i.render = render.Context.use(ctx);
    i.theme = theming.use(ctx);
    i.requestRender = render.useRequestor(ctx);
    i.runAsync = status.useErrorHandler(ctx);
    i.retrieve ??= new flux.Retrieve({
      definition: aetherRanger.listDefinition,
      onChange: () => i.requestRender("tool", "low"),
      onError: (error) => i.runAsync(error, "Failed to retrieve ranges"),
    });
    i.named ??= new Map();
    i.colors ??= new flux.Retrieve({
      definition: aetherColor.listDefinition,
      onChange: () => {
        i.named = new Map((i.colors.value ?? []).map((c) => [c.key, c]));
        i.requestRender("tool", "low");
      },
      onError: (error) => i.runAsync(error, "Failed to retrieve colors"),
    });
    const client = synnax.use(ctx);
    if (client != null) i.client = client;
    i.requestRender("tool");
  }

  override afterDelete(): void {
    this.internal.retrieve.close();
    this.internal.colors.close();
    clearTimeout(this.internal.timer);
  }

  // Draws the strip again after delay milliseconds, or never when delay is undefined.
  // Each frame sets it again, so the timer stops when the plot stops drawing. Like the
  // loads above, the timer asks for low priority: no input made the change, so the
  // strip waits for the budget with the plot's data.
  private redrawIn(delay: number | undefined): void {
    const { internal: i } = this;
    clearTimeout(i.timer);
    i.timer =
      delay == null
        ? undefined
        : setTimeout(() => i.requestRender("tool", "low"), Math.min(delay, MAX_DELAY));
  }

  layout(props: LayoutContext): Layout {
    const { coordinates, region, timeRange, newest, now = TimeStamp.now() } = props;
    const { internal: i } = this;
    // Each segment fetches its own time, so the strip never asks for a collapsed gap.
    const pieces =
      coordinates.segments.length < 2
        ? [timeRange]
        : coordinates.segments.map(({ bounds: b }) =>
            new TimeRange(b.lower, b.upper).boundBy(timeRange),
          );
    const windows =
      i.windows.length !== pieces.length ||
      pieces.some((p, j) => !covers(i.windows[j], p))
        ? pieces.map(pad)
        : i.windows;
    const fetched = i.retrieve.value ?? [];
    const inView = fetched.filter((r) =>
      pieces.some(
        (p) =>
          r.timeRange.end.valueOf() >= p.start.valueOf() &&
          r.timeRange.start.valueOf() <= p.end.valueOf(),
      ),
    );
    const saturated = fetched.length >= FETCH_LIMIT || inView.length > MAX_ANNOTATIONS;
    // Lanes pack over the axis bounds, not the viewport, so a range keeps its lane
    // while the viewport moves.
    const { bars: packed, lanes } = layout(
      saturated ? [] : inView,
      region,
      (v) => box.left(region) + coordinates.pos(v) * box.width(region),
      i.theme,
      i.named,
      now,
      newest,
      coordinates.segments.map((s) => s.extent),
    );
    const bars = packed.filter(
      (b) => b.end >= box.left(region) && b.start <= box.right(region),
    );
    const { visible, menuOpen, hovered: shown } = this.state;
    // A bar changes when its range starts. A running bar enters a view ahead of now
    // when now reaches the start of the view.
    const changes = visible
      ? packed.map((b) => (b.running ? timeRange.start : b.range.timeRange.start))
      : [];
    const delays = changes
      .filter((t) => now.before(t))
      .map((t) => new TimeRange(now, t).span.milliseconds);
    const running = visible ? bars.filter((b) => b.running) : [];
    // A seam that cuts a running bar hides its head, so that piece does not pulse.
    if (running.some((b) => !b.endCut && b.end <= box.right(region)))
      delays.push(HEAD_PERIOD);
    else if (running.length > 0) delays.push(CLOCK_PERIOD);
    // The range of an open menu stays hovered while a live plot slides it away from the
    // cursor, so the menu keeps acting on the range the user clicked.
    const holds = visible && menuOpen && shown != null;
    return {
      props,
      now,
      bars,
      lanes,
      height: stripHeight(lanes),
      count: new Set(packed.map((b) => b.range.key)).size,
      windows,
      delay: delays.length === 0 ? undefined : Math.min(...delays),
      held: holds ? (bars.find((b) => b.range.key === shown.key) ?? null) : null,
    };
  }

  hit({ bars, lanes, props }: Layout, point: xy.XY): Hit | null {
    const { visible, menuOpen, hovered } = this.state;
    if (!visible || (menuOpen && hovered != null)) return null;
    const bar = hitTest(bars, props.region, lanes, point);
    return bar == null ? null : { bar, cursor: point };
  }

  draw(layout: Layout, { pass, hit }: render.DrawContext<Hit>): void {
    if (!this.state.visible) return;
    const { upper2d, text } = this.internal.render;
    const { theme } = this.internal;
    const { bars, lanes, height, now, props } = layout;
    const { region } = props;
    if (pass === TOOLTIP) {
      if (hit != null && !this.state.menuOpen)
        drawTooltip(upper2d, text, theme, hit.bar, hit.cursor, region, now);
      return;
    }
    const hovered = this.hovered(layout, hit);
    upper2d.scissor(
      box.construct(
        { x: box.left(region) - 2, y: box.top(region) - height },
        { x: box.right(region) + 2, y: box.bottom(region) },
      ),
    );
    drawFills(upper2d, theme, bars, region, hovered);
    drawBars(upper2d, theme, bars, region, lanes, hovered, now);
  }

  afterDraw(layout: Layout, hit: Hit | null): void {
    const { internal: i } = this;
    const { props, windows, count, height } = layout;
    const { coordinates, timeRange, newest } = props;
    i.windows = windows;
    const ranges = i.retrieve.value;
    const colors = i.colors.value;
    if (i.client != null) {
      i.retrieve.update(i.client, {
        where:
          windows.length === 1
            ? { overlaps: windows[0] }
            : { or: windows.map((overlaps) => ({ overlaps })) },
        limit: FETCH_LIMIT,
      });
      i.colors.update(i.client, {});
    }
    // The cache can answer an update before it returns. The render loop drops a frame
    // that a frame asks for, so the strip asks for the next one with its timer.
    const cached = i.retrieve.value !== ranges || i.colors.value !== colors;
    this.redrawIn(cached ? 0 : layout.delay);
    const hovered = this.hovered(layout, hit);
    const { menuOpen, hovered: shown } = this.state;
    let hoveredState: SelectedState | null = null;
    if (hovered != null) {
      const r = hovered.range;
      // A running range zooms to its newest sample, or to the axis end when not live.
      const end = hovered.running
        ? TimeStamp.min(r.timeRange.end, newest ?? timeRange.end)
        : r.timeRange.end;
      hoveredState = {
        key: r.key,
        parent: r.parent,
        name: r.name,
        color: r.color,
        labels: r.labels,
        timeRange: r.timeRange,
        hasChildren: r.hasChildren,
        viewport: {
          lower: coordinates.home(Number(r.timeRange.start.valueOf())),
          upper: coordinates.home(Number(end.valueOf())),
        },
      };
    }
    if (hoveredState != null) this.setState((s) => ({ ...s, hovered: hoveredState }));
    else if (shown != null && !menuOpen)
      this.setState((s) => ({ ...s, hovered: null }));
    if (this.state.count !== count || this.state.height !== height)
      this.setState((s) => ({ ...s, count, height }));
  }

  // hovered returns the bar that the strip draws as hovered: the held bar while the
  // menu holds it, else the bar under the pointer.
  private hovered({ held }: Layout, hit: Hit | null): Bar | null {
    const { visible, menuOpen, hovered } = this.state;
    if (!visible) return null;
    if (menuOpen && hovered != null) return held;
    return hit?.bar ?? null;
  }
}
