// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { SyntheticCore } from "@synnaxlabs/client/testutil";
import { Rate, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import { render } from "vitest-browser-react";

import { telemTest } from "@/telem/aether/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { Canvas } from "@/vis/canvas";
import { canvas } from "@/vis/canvas/aether";
import { Value } from "@/vis/value";
import { value } from "@/vis/value/aether";

const SIZE = { width: 400, height: 144 };

// Renders the preview of a channel that has the span of samples, on a canvas with no
// WebGL.
const setup = async (written: TimeSpan) => {
  const now = TimeStamp.now();
  const start = now.sub(written);
  const core = new SyntheticCore({ rate: Rate.hz(10), start, now });
  const Wrapper = createSynnaxWrapper({
    client: null,
    additionalRegistry: { ...canvas.REGISTRY, ...value.REGISTRY },
    telemFactories: [telemTest.createRemoteFactory(core)],
  });
  const screen = await render(
    <Wrapper>
      <div data-testid="parent" style={SIZE}>
        <Canvas.Canvas webgl={false} style={{ width: "100%", height: "100%" }}>
          <Value.Preview channel={core.data[0].key} />
        </Canvas.Canvas>
      </div>
    </Wrapper>,
  );
  return { core, screen, key: core.data[0].key };
};

describe("Value.Preview", () => {
  it("should name the time that its plot covers", async () => {
    const { screen } = await setup(TimeSpan.minutes(5));
    await expect.element(screen.getByText("Last 2 min of data")).toBeInTheDocument();
    expect(screen.getByText("No data yet").query()).toBeNull();
  });

  it("should say so when the channel has no samples, until one arrives", async () => {
    const { core, screen, key } = await setup(TimeSpan.ZERO);
    await expect.element(screen.getByText("No data yet")).toBeInTheDocument();
    await vi.waitFor(() => expect(core.streams(key)).toBe(true));
    core.advance(TimeSpan.seconds(1));
    await expect.element(screen.getByText("Last 2 min of data")).toBeInTheDocument();
    expect(screen.getByText("No data yet").query()).toBeNull();
  });

  it("should keep its label inside its parent, at the far side from the number", async () => {
    const { screen } = await setup(TimeSpan.minutes(5));
    const label = screen.getByText("Last 2 min of data");
    await expect.element(label).toBeInTheDocument();
    const { left, right, top } = label.element().getBoundingClientRect();
    const parent = screen.getByTestId("parent").element().getBoundingClientRect();
    expect(left).toBeGreaterThan(parent.left + SIZE.width / 2);
    expect(right).toBeLessThan(parent.right);
    expect(top).toBeGreaterThan(parent.top);
  });
});
