// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { SyntheticCore } from "@synnaxlabs/client/testutil";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { Rate, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { Canvas } from "@/vis/canvas";
import { canvas } from "@/vis/canvas/aether";
import { latestSample } from "@/vis/latestSample/aether";
import { Readout } from "@/vis/readout";
import { readout } from "@/vis/readout/aether";

const SIZE = { width: 400, height: 200 };
// The lines draw under the number.
const NUMBER_HEIGHT = 48;
// The top mark of the lines, at the right, reaches above them.
const NUMBER_WIDTH = 100;

interface SetupParams {
  /** The span of samples written before now. */
  written: TimeSpan;
  /** How long ago the writer stopped. Defaults to never. */
  stopped?: TimeSpan;
  /** Turns every sample into NaN. */
  nan?: boolean;
  /** The unit of the samples. Defaults to none. */
  unit?: string;
}

// Renders the preview of a channel on a canvas with no WebGL.
const setup = async ({ written, stopped, nan = false, unit }: SetupParams) => {
  const now = TimeStamp.now();
  const start = now.sub(written);
  const end = stopped == null ? undefined : now.sub(stopped);
  const core = new SyntheticCore({ rate: Rate.hz(10), start, now, end });
  const { key } = core.data[0];
  if (nan) core.rewrite(key, TimeRange.MAX, NaN);
  if (unit != null) core.setUnit(key, unit);
  const Wrapper = createSynnaxWrapper({
    client: null,
    additionalRegistry: {
      ...canvas.REGISTRY,
      ...latestSample.REGISTRY,
      ...readout.REGISTRY,
    },
    telemFactories: [telemTest.createRemoteFactory(core)],
  });
  const screen = await renderThemed(
    <Wrapper>
      <div data-testid="parent" style={SIZE}>
        <Canvas.Canvas webgl={false} style={{ width: "100%", height: "100%" }}>
          <Readout.Preview channel={key} />
        </Canvas.Canvas>
      </div>
    </Wrapper>,
  );
  // The feed closes when the test finishes. Hooks run last to first, so the preview is
  // gone by then and opens no subscription on a closed feed.
  onTestFinished(async () => await screen.unmount());
  const parent = screen.getByTestId("parent").element();
  return { core, screen, key, parent };
};

type Screen = Awaited<ReturnType<typeof setup>>["screen"];

const rectOf = (screen: Screen, text: string): DOMRect =>
  screen.getByText(text, { exact: true }).element().getBoundingClientRect();

// The colors of the opaque pixels that the preview drew between two heights, left of
// right.
const drawnBetween = (top: number, bottom: number, right: number): number[][] => {
  const source = document.querySelector<HTMLCanvasElement>(".pluto-canvas--upper2d");
  if (source == null) throw new Error("the preview has no canvas");
  const { width, height } = SIZE;
  const ctx = new OffscreenCanvas(width, height).getContext("2d");
  if (ctx == null) throw new Error("no 2D context");
  ctx.drawImage(source, 0, 0, width, height);
  const { data } = ctx.getImageData(0, top, right, bottom - top);
  const colors: number[][] = [];
  for (let i = 0; i < data.length; i += 4)
    if (data[i + 3] > 200) colors.push([...data.slice(i, i + 3)]);
  return colors;
};

const isGray = (rgb: number[]): boolean => Math.max(...rgb) - Math.min(...rgb) < 40;

describe("Readout.Preview", () => {
  it("should draw the number over a line that starts at its left edge", async () => {
    const { screen } = await setup({ written: TimeSpan.minutes(5) });
    await vi.waitFor(() => {
      const number = drawnBetween(0, NUMBER_HEIGHT, NUMBER_WIDTH);
      expect(number.length).toBeGreaterThan(0);
      expect(number.every(isGray)).toBe(true);
      const line = drawnBetween(NUMBER_HEIGHT, SIZE.height, 4);
      expect(line.some((c) => !isGray(c))).toBe(true);
    });
    expect(screen.getByText("No data yet").query()).toBeNull();
  });

  it("should show the unit right after the number, level with it", async () => {
    const { screen, parent } = await setup({
      written: TimeSpan.minutes(5),
      unit: "psi",
    });
    await expect.element(screen.getByText("psi", { exact: true })).toBeInTheDocument();
    const { left: start, top } = parent.getBoundingClientRect();
    await vi.waitFor(() => {
      const unit = rectOf(screen, "psi");
      const left = Math.floor(unit.left - start);
      const number = drawnBetween(0, NUMBER_HEIGHT, left);
      expect(number.length).toBeGreaterThan(0);
      // The number ends where its unit starts.
      expect(drawnBetween(0, NUMBER_HEIGHT, NUMBER_WIDTH)).toHaveLength(number.length);
      expect(drawnBetween(0, NUMBER_HEIGHT, left - 12).length).toBeLessThan(
        number.length,
      );
      const middle = (unit.top + unit.bottom) / 2 - top;
      const above = drawnBetween(0, Math.round(middle), left).length;
      expect(above / number.length).toBeGreaterThan(0.35);
      expect(above / number.length).toBeLessThan(0.65);
    });
  });

  it("should keep the unit beside the number when the channel stopped", async () => {
    const { screen } = await setup({
      written: TimeSpan.minutes(5),
      stopped: TimeSpan.minutes(1),
      unit: "psi",
    });
    await expect.element(screen.getByText(/Last sample/)).toBeInTheDocument();
    await expect.element(screen.getByText("psi", { exact: true })).toBeInTheDocument();
  });

  it("should show no unit while the newest sample is NaN", async () => {
    const { core, screen, key } = await setup({
      written: TimeSpan.minutes(5),
      unit: "psi",
    });
    const unit = screen.getByText("psi", { exact: true });
    await expect.element(unit).toBeInTheDocument();
    await vi.waitFor(() => expect(core.streams(key)).toBe(true));
    core.rewrite(key, core.now().spanRange(TimeSpan.minutes(1)), NaN);
    core.advance(TimeSpan.seconds(1));
    await vi.waitFor(() =>
      expect(drawnBetween(0, NUMBER_HEIGHT, NUMBER_WIDTH)).toHaveLength(0),
    );
    await expect.element(unit).not.toBeInTheDocument();
    await expect.element(screen.getByText("Live")).toBeInTheDocument();
  });

  it("should show only the number of a channel with no unit", async () => {
    const { screen, parent } = await setup({ written: TimeSpan.minutes(5) });
    await expect.element(screen.getByText("Live")).toBeInTheDocument();
    expect(parent.querySelector(".pluto-readout-preview__units")).toBeNull();
  });

  it("should call a channel that still writes live, and name the ends of the line", async () => {
    const { screen, parent } = await setup({ written: TimeSpan.minutes(5) });
    const shown = new Set<string>();
    const observer = new MutationObserver(() => shown.add(parent.textContent));
    observer.observe(parent, { childList: true, characterData: true, subtree: true });
    await expect.element(screen.getByText("Live")).toBeInTheDocument();
    await expect.element(screen.getByText("2 min ago")).toBeInTheDocument();
    await expect.element(screen.getByText("Now", { exact: true })).toBeInTheDocument();
    observer.disconnect();
    expect([...shown].some((text) => text.includes("Last sample"))).toBe(false);
  });

  it("should say when a stopped channel wrote its last sample", async () => {
    const { core, screen } = await setup({
      written: TimeSpan.minutes(30),
      stopped: TimeSpan.minutes(10),
    });
    await expect
      .element(screen.getByText(/Last sample\s*10min\s*ago/))
      .toBeInTheDocument();
    const last = core.now().sub(TimeSpan.minutes(10));
    const clock = /^\d{2}:\d{2}:\d{2}$/;
    const times = document.querySelector(".pluto-readout-preview__times");
    const [start, end] = Array.from(times?.children ?? []).map((c) => c.textContent);
    expect(start).toMatch(clock);
    expect(end).toMatch(clock);
    const within = [0, 1].map((s) =>
      last.sub(TimeSpan.seconds(s)).toString("time", "local"),
    );
    expect(within).toContain(end);
    expect(screen.getByText("Live").query()).toBeNull();
  });

  it("should draw the number in the warning color when the channel stopped", async () => {
    await setup({ written: TimeSpan.minutes(5), stopped: TimeSpan.minutes(1) });
    await vi.waitFor(() => {
      const number = drawnBetween(0, NUMBER_HEIGHT, NUMBER_WIDTH);
      expect(number.length).toBeGreaterThan(0);
      expect(number.some(isGray)).toBe(false);
    });
  });

  it("should say so when the channel has no samples, until one arrives", async () => {
    const { core, screen, key, parent } = await setup({ written: TimeSpan.ZERO });
    await expect.element(screen.getByText("No data yet")).toBeInTheDocument();
    expect(parent.textContent).toBe("No data yet");
    await vi.waitFor(() => expect(core.streams(key)).toBe(true));
    core.advance(TimeSpan.seconds(1));
    await expect.element(screen.getByText("Live")).toBeInTheDocument();
    expect(screen.getByText("No data yet").query()).toBeNull();
  });

  it("should not call a channel that writes only NaN empty", async () => {
    const { screen, parent } = await setup({
      written: TimeSpan.minutes(5),
      nan: true,
    });
    const label = "Only NaN in the last 2 min of data";
    await expect.element(screen.getByText(label)).toBeInTheDocument();
    expect(parent.textContent).toBe(label);
  });

  it("should end the times of the line where the line does", async () => {
    const { screen, parent } = await setup({ written: TimeSpan.minutes(5) });
    await expect.element(screen.getByText("Live")).toBeInTheDocument();
    const outer = parent.getBoundingClientRect();
    const live = document
      .querySelector(".pluto-readout-preview__freshness")!
      .getBoundingClientRect();
    // The marks of the line keep the last time off the side of the text.
    await vi.waitFor(() =>
      expect(rectOf(screen, "Now").right).toBeLessThan(live.right - 10),
    );
    expect(rectOf(screen, "2 min ago").left - outer.left).toBeCloseTo(
      outer.right - live.right,
    );
    expect(live.top).toBeGreaterThan(outer.top);
    expect(rectOf(screen, "Now").bottom).toBeLessThan(outer.bottom);
  });
});
