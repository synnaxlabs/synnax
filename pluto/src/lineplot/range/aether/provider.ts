// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ranger, type Synnax } from "@synnaxlabs/client";
import type { theme } from "@synnaxlabs/lyra/theme";
import { bounds, box, TimeRange, TimeSpan, TimeStamp, type xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import type { lineplot } from "@/lineplot/aether";
import { strip } from "@/ranger/aether/strip";
import { status } from "@/status/aether";
import { synnax } from "@/synnax/aether";
import { theming } from "@/theming/aether";
import { render } from "@/vis/render";

export interface SelectedState extends ranger.Payload {
  /** The decimal span of the x axis that a zoom to the range shows. */
  viewport: bounds.Bounds;
}

const selectedStateZ: z.ZodType<SelectedState> = ranger.payloadZ.extend({
  viewport: bounds.boundsZ(),
});

/** The range under a press. */
export const pickedZ = z.object({ variant: z.literal("range"), range: selectedStateZ });
export type Picked = z.infer<typeof pickedZ>;

export const providerStateZ = z.object({
  visible: z.boolean().optional().default(true),
  /** The menu of the hovered range is open, so its tooltip hides. */
  menuOpen: z.boolean().default(false),
  hovered: selectedStateZ.or(z.null()),
  count: z.number(),
});
export type ProviderState = z.infer<typeof providerStateZ>;

interface InternalState {
  annotations: strip.Annotations;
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
  bars: strip.Bar[];
  lanes: number;
  /** The height of the strip in pixels. */
  height: number;
  /** The number of ranges with a bar on the axis. */
  count: number;
  /** The time of each segment of the axis. */
  pieces: TimeRange[];
  /** Milliseconds until the strip changes on its own, or undefined. */
  delay: number | undefined;
  /** The bar of the range whose menu is open, when the menu holds it. */
  held: strip.Bar | null;
}

/** The bar under the pointer, and where the pointer is. */
export interface Hit {
  bar: strip.Bar;
  cursor: xy.XY;
}

// selected returns the range of bar, with the decimal span of the x axis that a zoom
// to it shows.
const selected = (
  { props }: Layout,
  { range: r, running }: strip.Bar,
): SelectedState => {
  const { coordinates, timeRange, newest } = props;
  // A running range zooms to its newest sample, or to the axis end when not live.
  const end = running
    ? TimeStamp.min(r.timeRange.end, newest ?? timeRange.end)
    : r.timeRange.end;
  return {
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
};

/** The pass of the range strip and its fills. */
export const STRIPS: render.Pass = { key: "strips", canvas: "upper2d" };
/** The pass of the range tooltip, which draws over the legend. */
export const TOOLTIP: render.Pass = { key: "rangeTooltip", canvas: "overlay2d" };
const PASSES = [STRIPS, TOOLTIP];

// A timer does not count the time that the computer sleeps, so a long wait draws again,
// and reads the clock again, at this interval.
const MAX_DELAY = TimeSpan.MINUTE.milliseconds;

export class Provider
  extends aether.Leaf<typeof providerStateZ, InternalState>
  implements render.Element<LayoutContext, Layout, Hit, Picked>
{
  static readonly TYPE = "range-provider";
  static readonly stateZ = providerStateZ;
  override schema = providerStateZ;
  readonly passes = PASSES;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.render = render.Context.use(ctx);
    i.theme = theming.use(ctx);
    i.requestRender = render.useRequestor(ctx);
    i.runAsync = status.useErrorHandler(ctx);
    i.annotations ??= new strip.Annotations({
      onChange: () => i.requestRender("tool", "low"),
      handleError: (...args) => i.runAsync(...args),
    });
    const client = synnax.use(ctx);
    if (client != null) i.client = client;
    i.requestRender("tool");
  }

  override afterDelete(): void {
    this.internal.annotations.close();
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
    // Lanes pack over the axis bounds, not the viewport, so a range keeps its lane
    // while the viewport moves.
    const { bars: packed, lanes } = strip.layout(
      i.annotations.within(pieces),
      region,
      (v) => box.left(region) + coordinates.pos(v) * box.width(region),
      i.theme,
      i.annotations.named,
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
    const running = visible ? strip.runningDelay(bars, region) : undefined;
    if (running != null) delays.push(running);
    // The range of an open menu stays hovered while a live plot slides it away from the
    // cursor, so the menu keeps acting on the range the user clicked.
    const holds = visible && menuOpen && shown != null;
    return {
      props,
      now,
      bars,
      lanes,
      height: strip.height(lanes),
      count: new Set(packed.map((b) => b.range.key)).size,
      pieces,
      delay: delays.length === 0 ? undefined : Math.min(...delays),
      held: holds ? (bars.find((b) => b.range.key === shown.key) ?? null) : null,
    };
  }

  hit({ bars, lanes, props }: Layout, point: xy.XY, pass: render.Pass): Hit | null {
    // The tooltip shows beside the pointer, so only the bars take a hit. A bar takes
    // it while the menu holds another, so the press that closes the menu picks its bar.
    if (pass !== STRIPS || !this.state.visible) return null;
    const bar = strip.hitTest(bars, props.region, lanes, point);
    return bar == null ? null : { bar, cursor: point };
  }

  draw(layout: Layout, { pass, hit }: render.DrawContext<Hit>): void {
    if (!this.state.visible) return;
    const { upper2d, overlay2d, text } = this.internal.render;
    const { theme } = this.internal;
    const { bars, lanes, height, now, props } = layout;
    const { region } = props;
    if (pass === TOOLTIP) {
      if (hit != null && !this.state.menuOpen)
        strip.drawTooltip(overlay2d, text, theme, hit.bar, hit.cursor, region, now);
      return;
    }
    const hovered = this.hovered(layout, hit);
    upper2d.scissor(
      box.construct(
        { x: box.left(region) - 2, y: box.top(region) - height },
        { x: box.right(region) + 2, y: box.bottom(region) },
      ),
    );
    strip.drawFills(upper2d, theme, bars, region, hovered);
    strip.drawBars(upper2d, theme, bars, region, lanes, hovered, now);
  }

  afterDraw(layout: Layout, hit: Hit | null): void {
    const { internal: i } = this;
    const { pieces, count } = layout;
    if (i.client != null) i.annotations.update(i.client, pieces);
    this.redrawIn(layout.delay);
    const hovered = this.hovered(layout, hit);
    const { menuOpen, hovered: shown } = this.state;
    if (hovered != null)
      this.setState((s) => ({ ...s, hovered: selected(layout, hovered) }));
    else if (shown != null && !menuOpen)
      this.setState((s) => ({ ...s, hovered: null }));
    if (this.state.count !== count) this.setState((s) => ({ ...s, count }));
  }

  pick(layout: Layout, { bar }: Hit): Picked {
    return { variant: "range", range: selected(layout, bar) };
  }

  // hovered returns the bar that the strip draws as hovered: the held bar while the
  // menu holds it, else the bar under the pointer.
  private hovered({ held }: Layout, hit: Hit | null): strip.Bar | null {
    const { visible, menuOpen, hovered } = this.state;
    if (!visible) return null;
    if (menuOpen && hovered != null) return held;
    return hit?.bar ?? null;
  }
}
