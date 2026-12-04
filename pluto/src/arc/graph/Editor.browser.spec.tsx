// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { id, sleep, TimeSpan } from "@synnaxlabs/x";
import { act, fireEvent, render, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";

import { Arc } from "@/arc";
import { Errors } from "@/errors";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { Viewport } from "@/viewport";
import type { Diagram } from "@/vis/diagram";
import { diagram } from "@/vis/diagram/aether";
import { canvasTest } from "@/vis/render/testutil";

const client = createTestClient();

const noop = (): void => {};

const VIEWPORT: Diagram.Viewport = { position: { x: 0, y: 0 }, zoom: 0.75 };

const container = (): HTMLElement => {
  const el = document.querySelector<HTMLElement>(".pluto-diagram__container");
  if (el == null) throw new Error("the editor drew no canvas");
  return el;
};

// Renders an empty graph at a zoom of 75%, with the canvas focused.
const renderEditor = async () => {
  const arc = await client.arcs.create({
    name: `arc_${id.create()}`,
    type: "automation",
    source: { mode: "graph", graph: { nodes: [], edges: [] } },
  });
  const wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: diagram.REGISTRY,
    renderContext: canvasTest.record(),
  });
  const onViewportChange = vi.fn<(viewport: Diagram.Viewport) => void>();
  const View = (): ReactElement => (
    <Triggers.Provider>
      <Haul.Provider>
        <Errors.SuspenseBoundary loading={null}>
          <Arc.Suspended arcKey={arc.key}>
            <div style={{ width: 1000, height: 600 }}>
              <Arc.Graph.Editor
                editable
                visible
                viewport={VIEWPORT}
                onViewportChange={onViewportChange}
                onEditableChange={noop}
                fitViewOnResize={false}
                setFitViewOnResize={noop}
                viewportMode="select"
                onViewportModeChange={noop}
                triggers={Viewport.DEFAULT_TRIGGERS.select}
                selected={[]}
                onSelectionChange={noop}
              />
            </div>
          </Arc.Suspended>
        </Errors.SuspenseBoundary>
      </Haul.Provider>
    </Triggers.Provider>
  );
  await act(async () => {
    render(<View />, { wrapper });
  });
  await waitFor(() => expect(container().querySelector(".react-flow")).not.toBeNull());
  // The editor fits its view once on load, which would undo a zoom before it.
  await waitFor(() => expect(onViewportChange).toHaveBeenCalled());
  act(() => container().focus());
  return { onViewportChange };
};

// Holds Control, presses the key, and lets both go. It returns false when a handler
// kept the browser from acting on the key.
const pressControl = (code: string): boolean => {
  fireEvent.keyDown(container(), { code: "ControlLeft", ctrlKey: true });
  const reached = fireEvent.keyDown(container(), { code, ctrlKey: true });
  fireEvent.keyUp(container(), { code, ctrlKey: true });
  fireEvent.keyUp(container(), { code: "ControlLeft" });
  return reached;
};

describe("Arc graph editor", () => {
  // Canvas.useRegion measures against the lower2d canvas and bails without it.
  const canvas = document.createElement("div");

  beforeAll(() => {
    canvas.className = "pluto-canvas--lower2d";
    document.body.appendChild(canvas);
  });

  afterAll(() => canvas.remove());

  it.each([
    { code: "Equal", limit: 0.9 },
    { code: "Minus", limit: 0.5 },
  ])(
    "should step the zoom on Control+$code and stop at $limit",
    async ({ code, limit }) => {
      const { onViewportChange } = await renderEditor();
      for (let i = 0; i < 4; i++) pressControl(code);
      // A step animates for 200 ms, so the zoom settles after it.
      await sleep.sleep(TimeSpan.milliseconds(400));
      expect(onViewportChange.mock.lastCall?.[0].zoom).toBeCloseTo(limit);
    },
  );

  it("should leave Control+D to the browser", async () => {
    await renderEditor();
    expect(pressControl("KeyD")).toBe(true);
  });
});
