// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@xyflow/react/dist/base.css";
import "@/schematic/Schematic.css";

import { type channel, schematic } from "@synnaxlabs/client";
import { SyntheticCore } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Rate, scheduler, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { render } from "vitest-browser-react";

import type { aether } from "@/aether/aether";
import { Input } from "@/schematic/node/general/input";
import { Setpoint } from "@/schematic/node/general/setpoint";
import { telemTest } from "@/telem/aether/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { input } from "@/vis/input/aether";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";

interface SymbolSpec {
  name: string;
  registry: aether.ComponentRegistry;
  renderNode: (nodeKey: string, stateChannel: channel.Key) => ReactElement;
}

const NODE_PROPS = {
  selected: false,
  name: "",
  onNameChange: vi.fn(),
  onConfigChange: vi.fn(),
};

const SYMBOLS: SymbolSpec[] = [
  {
    name: "Input.Symbol",
    registry: input.REGISTRY,
    renderNode: (nodeKey, stateChannel) => (
      <Input.spec.Node
        {...NODE_PROPS}
        nodeKey={nodeKey}
        config={schematic.inputNodeConfigZ.parse({ variant: "input", stateChannel })}
      />
    ),
  },
  {
    name: "Setpoint.Symbol",
    registry: setpoint.REGISTRY,
    renderNode: (nodeKey, stateChannel) => (
      <Setpoint.spec.Node
        {...NODE_PROPS}
        nodeKey={nodeKey}
        config={schematic.setpointNodeConfigZ.parse({
          variant: "setpoint",
          stateChannel,
        })}
      />
    ),
  },
];

describe.each(SYMBOLS)("$name staleness", ({ registry, renderNode }) => {
  // The readback beside it reads a channel that sends, so the state channel is the only
  // difference.
  it("should never show the stale indicator with no state channel", async () => {
    // Fakes only the sweep's clock, so React and the worker still run on real timers.
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "performance"] });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    // Stamps every sample a minute ago, so a readback is stale once one arrives.
    const now = TimeStamp.now().sub(TimeSpan.minutes(1));
    const core = new SyntheticCore({ rate: Rate.hz(10), start: now, now });
    const Wrapper = createSynnaxWrapper({
      client: null,
      controlled: true,
      additionalRegistry: { ...readout.REGISTRY, ...registry },
      telemFactories: [telemTest.createRemoteFactory(core)],
      renderContext: canvasTest.record(),
    });
    const node = (nodeKey: string, stateChannel: channel.Key): ReactElement => (
      <div data-testid={nodeKey}>{renderNode(nodeKey, stateChannel)}</div>
    );
    const [reading] = core.data;
    const screen = await render(
      <Wrapper>
        <ReactFlowProvider>
          <Haul.Provider>
            {node("reading", reading.key)}
            {node("idle", 0)}
          </Haul.Provider>
        </ReactFlowProvider>
      </Wrapper>,
    );
    await vi.waitFor(() => expect(core.streams(reading.key)).toBe(true));
    core.advance(TimeSpan.seconds(1));
    await expect
      .element(screen.getByTestId("reading").getByRole("img", { name: "Stale" }))
      .toBeInTheDocument();
    vi.advanceTimersByTime(TimeSpan.minutes(1).milliseconds);
    await scheduler.nextFrame();
    expect(
      screen.getByTestId("idle").getByRole("img", { name: "Stale" }).query(),
    ).toBeNull();
  });
});
