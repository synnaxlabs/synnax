// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import type { Component } from "@synnaxlabs/lyra/component";
import { Haul } from "@synnaxlabs/lyra/haul";
import { act, render, type RenderResult } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import { describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { Input } from "@/schematic/node/general/input";
import { telemTest } from "@/telem/aether/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { input } from "@/vis/input/aether";
import { canvasTest } from "@/vis/render/testutil";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { stringValue } from "@/vis/stringValue/aether";

const NODE_KEY = "i1";

const Wrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: { ...stringValue.REGISTRY, ...input.REGISTRY },
  telemFactories: [new telemTest.TestFactory()],
  renderContext: canvasTest.record(),
});

const readoutTag = async (size: Component.Size): Promise<string | undefined> => {
  let result: RenderResult | undefined;
  await act(async () => {
    result = render(
      <Wrapper>
        <ReactFlowProvider>
          <Haul.Provider>
            <Input.spec.Node
              nodeKey={NODE_KEY}
              selected={false}
              name=""
              onNameChange={vi.fn()}
              onConfigChange={vi.fn()}
              config={schematic.inputNodeConfigZ.parse({
                variant: "input",
                stateChannel: 7,
                size,
              })}
            />
          </Haul.Provider>
        </ReactFlowProvider>
      </Wrapper>,
    );
  });
  return result?.container.querySelector(`.${CSS.BE("symbol-field", "readout-value")}`)
    ?.tagName;
};

describe("Input.Symbol", () => {
  it("should size the readout from the field's size", async () => {
    expect(await readoutTag("medium")).toBe("P");
    expect(await readoutTag("large")).toBe("H4");
  });
});

const StaleWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: {
    ...input.REGISTRY,
    ...stalenessTest.createRegistry(
      stringValue.StringValue.TYPE,
      stringValue.StringValue.z,
    ),
  },
  telemFactories: [new telemTest.TestFactory()],
  renderContext: canvasTest.record(),
});

describe("Input.Symbol staleness", () => {
  it("should show the stale indicator on the control chip", async () => {
    const { findByRole } = render(
      <StaleWrapper>
        <ReactFlowProvider>
          <Haul.Provider>
            <Input.spec.Node
              nodeKey={NODE_KEY}
              selected={false}
              name=""
              onNameChange={vi.fn()}
              onConfigChange={vi.fn()}
              config={schematic.inputNodeConfigZ.parse({
                variant: "input",
                stateChannel: 7,
              })}
            />
          </Haul.Provider>
        </ReactFlowProvider>
      </StaleWrapper>,
    );
    const indicator = await findByRole("img", { name: "Stale" });
    expect(indicator.closest(".pluto-control-state")).not.toBeNull();
  });
});
