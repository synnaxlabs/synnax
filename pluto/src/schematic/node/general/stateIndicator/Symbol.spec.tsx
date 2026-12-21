// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { render } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Aether } from "@/aether";
import { aether } from "@/aether/aether";
import { StateIndicator } from "@/schematic/node/general/stateIndicator";
import { resizeHandlers } from "@/schematic/node/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { stateIndicator } from "@/vis/stateIndicator/aether";

vi.mock(
  "@xyflow/react",
  async (importOriginal) =>
    await (await import("@/schematic/node/testutil")).mockResizeControl(importOriginal),
);

const state = z.object({}).loose();

// Stands in for the state indicator worker component.
class StubStateIndicator extends aether.Leaf<typeof state> {
  static readonly TYPE = "StateIndicator";
  override schema = state;
}

describe("StateIndicator.Symbol", () => {
  beforeEach(() => {
    resizeHandlers.length = 0;
  });

  it("should round the inline size of a resize to whole pixels", () => {
    const [workerSide, mainSide] = aether.createMockPair();
    aether.render({
      worker: workerSide,
      registry: { [StubStateIndicator.TYPE]: StubStateIndicator },
    });
    const onConfigChange = vi.fn();
    render(
      <Aether.Provider worker={mainSide} strictWriters>
        <ReactFlowProvider>
          <Haul.Provider>
            <div data-id="s1">
              <StateIndicator.spec.Node
                nodeKey="s1"
                selected
                name=""
                onNameChange={() => {}}
                onConfigChange={onConfigChange}
                config={schematic.stateIndicatorNodeConfigZ.parse({
                  variant: "state_indicator",
                })}
              />
            </div>
          </Haul.Provider>
        </ReactFlowProvider>
      </Aether.Provider>,
    );
    expect(resizeHandlers.length).toBeGreaterThan(0);
    resizeHandlers[0]({}, { width: 120.6, height: 30 });
    expect(onConfigChange).toHaveBeenLastCalledWith({ inlineSize: 121 });
  });
});

const StaleWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: stalenessTest.createRegistry(
    stateIndicator.StateIndicator.TYPE,
    stateIndicator.stateZ,
  ),
  telemFactories: [],
});

describe("StateIndicator.Symbol staleness", () => {
  it("should show the stale indicator below the symbol", async () => {
    const { findByRole } = render(
      <StaleWrapper>
        <ReactFlowProvider>
          <StateIndicator.spec.Node
            nodeKey="s1"
            selected={false}
            name=""
            onNameChange={vi.fn()}
            onConfigChange={vi.fn()}
            config={schematic.stateIndicatorNodeConfigZ.parse({
              variant: "state_indicator",
              channel: 1,
            })}
          />
        </ReactFlowProvider>
      </StaleWrapper>,
    );
    const indicator = await findByRole("img", { name: "Stale" });
    expect(indicator.closest(".pluto-grid__item")?.classList).toContain(
      "lyra--location-bottom",
    );
  });
});

describe("StateIndicator.Symbol states", () => {
  it("should draw the unknown state of a node that names no enumeration", async () => {
    const { findByText } = render(
      <StaleWrapper>
        <ReactFlowProvider>
          <StateIndicator.spec.Node
            nodeKey="s1"
            selected={false}
            name=""
            onNameChange={vi.fn()}
            onConfigChange={vi.fn()}
            config={schematic.stateIndicatorNodeConfigZ.parse({
              variant: "state_indicator",
            })}
          />
        </ReactFlowProvider>
      </StaleWrapper>,
    );
    expect(await findByText("Unknown")).toBeTruthy();
  });
});
