// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { act, fireEvent, render } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import { describe, expect, it, vi } from "vitest";

import { ControlKey } from "@/schematic/controlKey";
import { Node } from "@/schematic/node";
import { createChannelTelem } from "@/schematic/node/testutil";
import { controlTest } from "@/telem/control/aether/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";

const COMMAND = 7;

const renderButton = async (mode: schematic.ButtonMode) => {
  const { sinks, factory } = createChannelTelem();
  const Wrapper = createSynnaxWrapper({
    client: null,
    additionalRegistry: { ...button.REGISTRY, ...controlTest.createRegistry() },
    telemFactories: [factory],
  });
  const keys = [schematic.controlKeyZ.parse({ function: 4, node: "b1" })];
  render(
    <Wrapper>
      <ControlKey.Provider>
        <ReactFlowProvider>
          <Node.REGISTRY.button.Node
            nodeKey="b1"
            selected={false}
            onConfigChange={vi.fn()}
            config={schematic.buttonNodeConfigZ.parse({
              variant: "button",
              commandChannel: COMMAND,
              mode,
              control: { hidden: true },
            })}
          />
        </ReactFlowProvider>
        <ControlKey.Listener schematic="main" name="Main" keys={keys} acquired />
      </ControlKey.Provider>
    </Wrapper>,
  );
  await act(async () => await vi.waitFor(() => expect(sinks.has(COMMAND)).toBe(true)));
  return () => sinks.get(COMMAND)?.values ?? [];
};

const F4 = { key: "F4", code: "F4" };

describe("Button node control keys", () => {
  it.each([
    ["momentary", [1], [1, 0]],
    ["pulse", [1, 0], [1, 0]],
    ["fire", [], [1]],
  ] as const)(
    "should write a %s press as the pointer does",
    async (mode, afterDown, afterUp) => {
      const written = await renderButton(mode);
      fireEvent.keyDown(window, F4);
      await expect.poll(written).toEqual(afterDown);
      fireEvent.keyUp(window, F4);
      await expect.poll(written).toEqual(afterUp);
    },
  );
});
