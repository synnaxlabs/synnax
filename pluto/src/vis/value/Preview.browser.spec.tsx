// Copyright 2026 Synnax Labs, Inc.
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
import { describe, expect, it, vi } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { Canvas } from "@/vis/canvas";
import { canvas } from "@/vis/canvas/aether";
import { Value } from "@/vis/value";
import { value } from "@/vis/value/aether";

const SIZE = { width: 400, height: 144 };
// The lines draw under the number.
const NUMBER_HEIGHT = 40;

interface SetupParams {
  /** The span of samples written before now. */
  written: TimeSpan;
  /** How long ago the writer stopped. Defaults to never. */
  stopped?: TimeSpan;
  /** Turns every sample into NaN. */
  nan?: boolean;
  /** The height of the parent. */
  height?: number;
}

// Renders the preview of a channel on a canvas with no WebGL.
const setup = async ({
  written,
  stopped,
  nan = false,
  height = SIZE.height,
}: SetupParams) => {
  const now = TimeStamp.now();
  const start = now.sub(written);
  const end = stopped == null ? undefined : now.sub(stopped);
  const core = new SyntheticCore({ rate: Rate.hz(10), start, now, end });
  const { key } = core.data[0];
  if (nan) core.rewrite(key, TimeRange.MAX, NaN);
  const Wrapper = createSynnaxWrapper({
    client: null,
    additionalRegistry: { ...canvas.REGISTRY, ...value.REGISTRY },
    telemFactories: [telemTest.createRemoteFactory(core)],
  });
  const screen = await renderThemed(
    <Wrapper>
      <div data-testid="parent" style={{ ...SIZE, height }}>
        <Canvas.Canvas webgl={false} style={{ width: "100%", height: "100%" }}>
          <Value.Preview channel={key} />
        </Canvas.Canvas>
      </div>
    </Wrapper>,
  );
  return { core, screen, key };
};

// The colors of the opaque pixels that the preview drew between two heights.
const drawnBetween = (top: number, bottom: number): number[][] => {
  const source = document.querySelector<HTMLCanvasElement>(".pluto-canvas--upper2d");
  if (source == null) throw new Error("the preview has no canvas");
  const { width, height } = SIZE;
  const ctx = new OffscreenCanvas(width, height).getContext("2d");
  if (ctx == null) throw new Error("no 2D context");
  ctx.drawImage(source, 0, 0, width, height);
  const { data } = ctx.getImageData(0, top, width, bottom - top);
  const colors: number[][] = [];
  for (let i = 0; i < data.length; i += 4)
    if (data[i + 3] > 200) colors.push([...data.slice(i, i + 3)]);
  return colors;
};

const isGray = (rgb: number[]): boolean => Math.max(...rgb) - Math.min(...rgb) < 40;

describe("Value.Preview", () => {
  it("should draw the number over a line, and name the time that the line covers", async () => {
    const { screen } = await setup({ written: TimeSpan.minutes(5) });
    await expect.element(screen.getByText("Last 2 min of data")).toBeInTheDocument();
    await vi.waitFor(() => {
      const number = drawnBetween(0, NUMBER_HEIGHT);
      expect(number.length).toBeGreaterThan(0);
      expect(number.every(isGray)).toBe(true);
      expect(drawnBetween(NUMBER_HEIGHT, SIZE.height).length).toBeGreaterThan(0);
    });
    expect(screen.getByText("No data yet").query()).toBeNull();
  });

  it("should draw the number in the warning color when the channel stopped", async () => {
    await setup({ written: TimeSpan.minutes(5), stopped: TimeSpan.minutes(1) });
    await vi.waitFor(() => {
      const number = drawnBetween(0, NUMBER_HEIGHT);
      expect(number.length).toBeGreaterThan(0);
      expect(number.some(isGray)).toBe(false);
    });
  });

  it("should say so when the channel has no samples, until one arrives", async () => {
    const { core, screen, key } = await setup({ written: TimeSpan.ZERO });
    await expect.element(screen.getByText("No data yet")).toBeInTheDocument();
    await vi.waitFor(() => expect(core.streams(key)).toBe(true));
    const parent = screen.getByTestId("parent").element();
    const labels = new Set<string>();
    const observer = new MutationObserver(() => labels.add(parent.textContent));
    observer.observe(parent, { childList: true, characterData: true, subtree: true });
    core.advance(TimeSpan.seconds(1));
    await expect.element(screen.getByText("Last 2 min of data")).toBeInTheDocument();
    observer.disconnect();
    expect([...labels]).toEqual(["Last 2 min of data"]);
  });

  it("should not call a channel that writes only NaN empty", async () => {
    const { screen } = await setup({ written: TimeSpan.minutes(5), nan: true });
    await expect
      .element(screen.getByText("Only NaN in the last 2 min of data"))
      .toBeInTheDocument();
    expect(screen.getByText("No data yet").query()).toBeNull();
  });

  it("should give the room of its label to the line beside a number", async () => {
    const { screen } = await setup({ written: TimeSpan.minutes(5), height: 40 });
    const label = screen.getByText("Last 2 min of data");
    await expect.element(label).toBeInTheDocument();
    await expect.element(label).not.toBeVisible();
  });

  it("should keep its label inside its parent, at the far side from the number", async () => {
    const { screen } = await setup({ written: TimeSpan.minutes(5) });
    const label = screen.getByText("Last 2 min of data");
    await expect.element(label).toBeInTheDocument();
    const { left, right, top } = label.element().getBoundingClientRect();
    const parent = screen.getByTestId("parent").element().getBoundingClientRect();
    expect(left).toBeGreaterThan(parent.left + SIZE.width / 2);
    expect(right).toBeLessThan(parent.right);
    expect(top).toBeGreaterThan(parent.top);
  });
});
