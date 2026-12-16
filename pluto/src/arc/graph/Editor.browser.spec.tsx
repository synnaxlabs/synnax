// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { id, TimeSpan, TimeStamp, xy } from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type CSSProperties, type ReactElement, useState } from "react";
import { afterAll, beforeAll, describe, expect, it, type Mock, vi } from "vitest";

import { Arc } from "@/arc";
import { Errors } from "@/errors";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { Viewport } from "@/viewport";
import { Diagram } from "@/vis/diagram";
import { diagram } from "@/vis/diagram/aether";
import { BINDINGS } from "@/vis/diagram/testutil";
import { canvasTest } from "@/vis/render/testutil";

const client = createTestClient();

const N1 = "n1";
const N2 = "n2";
const EDGE = "edge-n1-n2";

const createGraphArc = async (): Promise<arc.Arc> =>
  await client.arcs.create({
    name: `editor_${id.create()}`,
    type: "automation",
    source: {
      mode: "graph",
      graph: {
        nodes: [
          { key: N1, position: { x: 0, y: 0 } },
          { key: N2, position: { x: 200, y: 0 } },
        ],
        edges: [
          {
            key: EDGE,
            source: { node: N1, param: "output" },
            target: { node: N2, param: "a" },
            kind: arc.ir.EdgeKind.continuous,
          },
        ],
        inputs: { [N1]: { type: "constant", value: 1 }, [N2]: { type: "add" } },
        functions: [],
      },
    },
  });

// The diagram fills its parent, so the parent gives it a size.
const SIZE: CSSProperties = { width: 1000, height: 500 };

// A child of the editor reads the cached nodes and the commands, and edits the arc
// through its history.
let nodes: ReturnType<typeof Arc.useAllNodes> = [];
let dispatch: ReturnType<typeof Arc.useSingleDispatch> | undefined;
let shortcuts: Shortcut.ContextValue | undefined;
const Probe = (): null => {
  nodes = Arc.useAllNodes();
  dispatch = Arc.useSingleDispatch();
  shortcuts = Shortcut.useContext();
  return null;
};

// Waits on the commands themselves, since the editor provides them in effects that can
// run after its children render.
const waitForSelectAll = async (available: boolean): Promise<void> =>
  await waitFor(() =>
    expect(shortcuts?.available(Diagram.SELECT_ALL_COMMAND)).toBe(available),
  );

// Renders the editor in edit mode. The editor is controlled, so the harness feeds each
// selection back as a caller does.
const renderEditor = async ({
  selected: initial = [],
}: { selected?: string[] } = {}) => {
  nodes = [];
  dispatch = undefined;
  shortcuts = undefined;
  const { key } = await createGraphArc();
  const wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: diagram.REGISTRY,
    renderContext: canvasTest.record(),
    telemFactories: [],
  });
  const onSelectionChange = vi.fn<(selected: string[]) => void>();
  const Harness = ({ editable }: { editable: boolean }): ReactElement => {
    const [selected, setSelected] = useState(initial);
    const handleSelectionChange = (next: string[]): void => {
      setSelected(next);
      onSelectionChange(next);
    };
    return (
      <Shortcut.Provider bindings={BINDINGS} os="Windows">
        <Errors.SuspenseBoundary loading={null}>
          <Arc.Suspended arcKey={key}>
            <div style={SIZE}>
              <Arc.Graph.Editor
                editable={editable}
                visible
                viewport={{ position: xy.ZERO, zoom: 1 }}
                onViewportChange={() => {}}
                onEditableChange={() => {}}
                fitViewOnResize={false}
                setFitViewOnResize={() => {}}
                viewportMode="zoom"
                onViewportModeChange={() => {}}
                selected={selected}
                onSelectionChange={handleSelectionChange}
              >
                <Probe />
              </Arc.Graph.Editor>
            </div>
          </Arc.Suspended>
        </Errors.SuspenseBoundary>
      </Shortcut.Provider>
    );
  };
  let utils!: ReturnType<typeof render>;
  await act(async () => {
    utils = render(<Harness editable />, { wrapper });
  });
  await waitForSelectAll(true);
  await waitFor(() => expect(nodes).toHaveLength(2));
  const container = utils.container.querySelector<HTMLElement>(
    ".pluto-diagram__container",
  );
  if (container == null) throw new Error("the editor drew no container");
  container.focus();
  onSelectionChange.mockClear();
  const setEditable = async (editable: boolean): Promise<void> =>
    await act(async () => utils.rerender(<Harness editable={editable} />));
  return { container, onSelectionChange, setEditable };
};

// Presses a key with its character and code. Returns false when a command took the key,
// since it then prevents its default.
const press = async (
  target: HTMLElement,
  key: string,
  init: KeyboardEventInit = {},
): Promise<boolean> => {
  const code = key.length === 1 ? `Key${key.toUpperCase()}` : key;
  let free = true;
  await act(async () => {
    free = fireEvent.keyDown(target, { key, code, ...init });
    fireEvent.keyUp(target, { key, code, ...init });
  });
  return free;
};

const noop = (): void => {};

const VIEWPORT: Diagram.Viewport = { position: { x: 0, y: 0 }, zoom: 0.75 };

const canvasOf = (): HTMLElement => {
  const el = document.querySelector<HTMLElement>(".pluto-diagram__container");
  if (el == null) throw new Error("the editor drew no canvas");
  return el;
};

const STAGE_SOURCE = "Stage";

// StageSource starts a drag of a stage, as the stage list does.
const StageSource = (): ReactElement => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: "test-source" });
  return (
    <div
      draggable
      aria-label={STAGE_SOURCE}
      onDragStart={(event) =>
        startDrag({ event, items: [Arc.createHaulItem("constant")], preview: null })
      }
      onDragEnd={onDragEnd}
    />
  );
};

// Renders an empty graph at a zoom of 75%, with the canvas focused.
const renderEmptyEditor = async () => {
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
    <Shortcut.Provider bindings={BINDINGS} os="Windows">
      <Haul.Provider>
        <StageSource />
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
                gestures={Viewport.DEFAULT_GESTURES.select}
                selected={[]}
                onSelectionChange={noop}
              />
            </div>
          </Arc.Suspended>
        </Errors.SuspenseBoundary>
      </Haul.Provider>
    </Shortcut.Provider>
  );
  await act(async () => {
    render(<View />, { wrapper });
  });
  await waitFor(() => expect(canvasOf().querySelector(".react-flow")).not.toBeNull());
  // The editor fits its view once on load, which would undo a zoom before it.
  await waitFor(() => expect(onViewportChange).toHaveBeenCalled());
  act(() => canvasOf().focus());
  return { onViewportChange };
};

// Longer than the 200 ms that a zoom step animates.
const SETTLE = TimeSpan.milliseconds(250);

// Waits until the editor reports a viewport after the first `after` reports, then none
// for SETTLE. Returns the last zoom it reported.
const settledZoom = async (
  onViewportChange: Mock<(viewport: Diagram.Viewport) => void>,
  after: number,
): Promise<number | undefined> => {
  let count = after;
  let last = TimeStamp.now();
  await waitFor(
    () => {
      const { length } = onViewportChange.mock.calls;
      if (length !== count) {
        count = length;
        last = TimeStamp.now();
      }
      expect(count).toBeGreaterThan(after);
      expect(TimeStamp.since(last).greaterThan(SETTLE)).toBe(true);
    },
    { timeout: 5000 },
  );
  return onViewportChange.mock.lastCall?.[0].zoom;
};

// Holds Control, presses the key, and lets both go. It returns false when a handler
// kept the browser from acting on the key.
const pressControl = (code: string): boolean => {
  fireEvent.keyDown(canvasOf(), { code: "ControlLeft", ctrlKey: true });
  const reached = fireEvent.keyDown(canvasOf(), { code, ctrlKey: true });
  fireEvent.keyUp(canvasOf(), { code, ctrlKey: true });
  fireEvent.keyUp(canvasOf(), { code: "ControlLeft" });
  return reached;
};

describe("Arc.Graph.Editor", () => {
  // Canvas.useRegion measures against the lower2d canvas and bails without it.
  const canvas = document.createElement("div");

  beforeAll(() => {
    canvas.className = "pluto-canvas--lower2d";
    document.body.appendChild(canvas);
  });

  afterAll(() => {
    canvas.remove();
  });

  describe("edit mode", () => {
    it("should select every node and edge on Control+A", async () => {
      const { container, onSelectionChange } = await renderEditor();
      expect(await press(container, "a", { ctrlKey: true })).toBe(false);
      expect(onSelectionChange).toHaveBeenLastCalledWith([N1, N2, EDGE]);
    });

    it("should clear the selection on Escape and take the key", async () => {
      const { container, onSelectionChange } = await renderEditor({ selected: [N1] });
      expect(await press(container, "Escape")).toBe(false);
      expect(onSelectionChange).toHaveBeenLastCalledWith([]);
    });

    it("should leave Escape to the next area with nothing selected", async () => {
      const { container, onSelectionChange } = await renderEditor();
      expect(await press(container, "Escape")).toBe(true);
      expect(onSelectionChange).not.toHaveBeenCalled();
    });

    it("should undo an edit on Control+Z and redo it on Control+Shift+Z", async () => {
      const { container } = await renderEditor();
      const positionOf = () => nodes.find((n) => n.key === N1)?.position;
      act(() =>
        dispatch?.(arc.setNodePosition({ key: N1, position: { x: 80, y: 80 } })),
      );
      await waitFor(() => expect(positionOf()).toEqual({ x: 80, y: 80 }));
      expect(await press(container, "z", { ctrlKey: true })).toBe(false);
      await waitFor(() => expect(positionOf()).toEqual({ x: 0, y: 0 }));
      expect(await press(container, "Z", { ctrlKey: true, shiftKey: true })).toBe(
        false,
      );
      await waitFor(() => expect(positionOf()).toEqual({ x: 80, y: 80 }));
    });

    it.each([
      { code: "Equal", limit: 0.9 },
      { code: "Minus", limit: 0.5 },
    ])(
      "should step the zoom on Control+$code and stop at $limit",
      async ({ code, limit }) => {
        const { onViewportChange } = await renderEmptyEditor();
        const before = onViewportChange.mock.calls.length;
        for (let i = 0; i < 4; i++) pressControl(code);
        expect(await settledZoom(onViewportChange, before)).toBeCloseTo(limit);
      },
    );

    it("should leave Control+D to the browser", async () => {
      await renderEmptyEditor();
      expect(pressControl("KeyD")).toBe(true);
    });

    it("should mark the canvas as a drop target while a stage drags", async () => {
      await renderEmptyEditor();
      const flow = canvasOf().querySelector(".react-flow");
      if (flow == null) throw new Error("the editor drew no flow");
      expect(flow).not.toHaveAttribute("data-droppable");
      fireEvent.dragStart(screen.getByLabelText(STAGE_SOURCE), {
        dataTransfer: new DataTransfer(),
      });
      expect(flow).toHaveAttribute("data-droppable");
      expect(flow).not.toHaveAttribute("data-drag-over");
      fireEvent.dragEnter(flow);
      expect(flow).toHaveAttribute("data-drag-over");
    });
  });

  describe("view mode", () => {
    it("should leave Control+A and Escape to the page", async () => {
      const { container, onSelectionChange, setEditable } = await renderEditor({
        selected: [N1],
      });
      await setEditable(false);
      await waitForSelectAll(false);
      expect(await press(container, "a", { ctrlKey: true })).toBe(true);
      expect(await press(container, "Escape")).toBe(true);
      expect(onSelectionChange).not.toHaveBeenCalled();
    });
  });
});
