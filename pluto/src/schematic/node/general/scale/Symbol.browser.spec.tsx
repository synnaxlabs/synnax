// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";
import "@xyflow/react/dist/base.css";

import { schematic } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { type NodeTypes, ReactFlow, ReactFlowProvider } from "@xyflow/react";
import { describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { Scale } from "@/schematic/node/general/scale";
import { createSynnaxWrapper } from "@/testutil";
import { gauge } from "@/vis/gauge/aether";
import { canvasTest } from "@/vis/render/testutil";

const Synnax = createSynnaxWrapper({
  client: null,
  additionalRegistry: gauge.REGISTRY,
  renderContext: canvasTest.record(),
  telemFactories: [],
});

const LENGTH = 160;

const renderScale = async (orientation: schematic.ScaleNodeConfig["orientation"]) => {
  const onConfigChange = vi.fn();
  const config = schematic.scaleNodeConfigZ.parse({
    variant: "scale",
    length: LENGTH,
    orientation,
  });
  const nodeTypes: NodeTypes = {
    scale: ({ id }) => (
      <Scale.spec.Node
        nodeKey={id}
        selected
        config={config}
        name="Scale"
        onNameChange={vi.fn()}
        onConfigChange={onConfigChange}
      />
    ),
  };
  const { container } = await renderThemed(
    <Synnax>
      <ReactFlowProvider>
        <Haul.Provider>
          <div style={{ width: 600, height: 600 }}>
            <ReactFlow
              className={CSS.B("schematic")}
              nodes={[
                {
                  id: "scale",
                  type: "scale",
                  position: { x: 100, y: 100 },
                  data: {},
                  selected: true,
                },
              ]}
              edges={[]}
              nodeTypes={nodeTypes}
              defaultViewport={{ x: 0, y: 0, zoom: 1 }}
            />
          </div>
        </Haul.Provider>
      </ReactFlowProvider>
    </Synnax>,
  );
  const node = container.querySelector(".react-flow__node");
  if (node == null) throw new Error("no node");
  await vi.waitFor(() => expect(getComputedStyle(node).visibility).toBe("visible"));
  return { container, onConfigChange };
};

const controls = (container: Element): string[] =>
  ["left", "right", "top", "bottom"].filter(
    (side) => container.querySelector(`.react-flow__resize-control.${side}`) != null,
  );

// Drags a control by px and returns what the scale stored last.
const drag = async (
  orientation: schematic.ScaleNodeConfig["orientation"],
  control: string,
  by: { x: number; y: number },
): Promise<unknown> => {
  const { container, onConfigChange } = await renderScale(orientation);
  await vi.waitFor(() => expect(controls(container)).toContain(control));
  const el = container.querySelector(`.react-flow__resize-control.${control}`);
  if (el == null) throw new Error("no resize control");
  const { x, y, width, height } = el.getBoundingClientRect();
  const send = (type: string, ratio: number): void => {
    (type === "mousedown" ? el : window).dispatchEvent(
      new MouseEvent(type, {
        bubbles: true,
        view: window,
        button: 0,
        clientX: x + width / 2 + by.x * ratio,
        clientY: y + height / 2 + by.y * ratio,
      }),
    );
  };
  send("mousedown", 0);
  send("mousemove", 0.5);
  send("mousemove", 1);
  send("mouseup", 1);
  await vi.waitFor(() => expect(onConfigChange).toHaveBeenCalled());
  return onConfigChange.mock.lastCall?.[0];
};

describe("Scale.Symbol", () => {
  it("should resize only along its bar", async () => {
    const standing = await renderScale("top");
    await vi.waitFor(() =>
      expect(controls(standing.container)).toEqual(["top", "bottom"]),
    );
    const lying = await renderScale("right");
    await vi.waitFor(() =>
      expect(controls(lying.container)).toEqual(["left", "right"]),
    );
  });

  it.each([
    ["top", "bottom", { x: 0, y: 40 }],
    ["top", "top", { x: 0, y: -40 }],
    ["right", "right", { x: 40, y: 0 }],
    ["right", "left", { x: -40, y: 0 }],
  ] as const)(
    "should add what a person drags to the length of a scale that faces %s, from the %s",
    async (orientation, control, by) => {
      expect(await drag(orientation, control, by)).toEqual({ length: LENGTH + 40 });
    },
  );

  it("should keep a bar that a person drags to nothing", async () => {
    expect(await drag("top", "bottom", { x: 0, y: -400 })).toEqual({ length: 20 });
  });
});
