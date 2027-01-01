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
import type { record } from "@synnaxlabs/x";
import { fireEvent, render } from "@testing-library/react";
import { type Node as RFNode, ReactFlowProvider, useOptionsStore } from "@xyflow/react";
import type { ReactElement } from "react";
import { assert, describe, expect, it, vi } from "vitest";

import type { Node } from "@/schematic/node";
import { GroupBox } from "@/schematic/node/groupBox";

const initialNodes: RFNode[] = [
  { id: "g1", position: { x: -20, y: -40 }, data: {} },
  { id: "m1", position: { x: 0, y: 0 }, measured: { width: 40, height: 20 }, data: {} },
  {
    id: "m2",
    position: { x: 100, y: 60 },
    measured: { width: 50, height: 40 },
    data: {},
  },
];

// The config that the upgrade gives a group of 0.62.
const UPGRADED = GroupBox.createConfig({
  label: schematic.labelConfigZ.parse({ hidden: true }),
  padding: { top: 40, right: 20, bottom: 20, left: 20 },
});

const PARENTS = new Map([
  ["m1", "g1"],
  ["m2", "g1"],
]);

interface SymbolProps extends Partial<Node.NodeProps<GroupBox.Config>> {
  locked?: string[];
  /** Called with the key of a box whose padlock a person clicks. */
  onLock?: (key: record.Key) => void;
}

const renderSymbol = (
  { locked = [], onLock, ...props }: SymbolProps = {},
  parents: ReadonlyMap<string, string> = PARENTS,
): ReturnType<typeof render> =>
  render(
    <ReactFlowProvider initialNodes={initialNodes}>
      <Haul.Provider>
        <GroupBox.Parents.Context value={parents}>
          <GroupBox.Locked.Context value={locked} onItem={onLock}>
            <div data-id="g1">
              <GroupBox.spec.Node
                nodeKey="g1"
                selected={false}
                name=""
                onNameChange={vi.fn()}
                onConfigChange={vi.fn()}
                config={UPGRADED}
                {...props}
              />
            </div>
          </GroupBox.Locked.Context>
        </GroupBox.Parents.Context>
      </Haul.Provider>
    </ReactFlowProvider>,
  );

const box = (container: HTMLElement): HTMLElement => {
  const el = container.querySelector<HTMLElement>(".pluto-group-box");
  assert(el != null);
  return el;
};

const chip = (container: HTMLElement): HTMLElement => {
  const el = container.querySelector<HTMLElement>(".pluto-group-box__lock");
  assert(el != null);
  return el;
};

describe("GroupBox.spec.Node", () => {
  it("should size the box to its members' bounds plus padding", () => {
    // Far member edge: m2 at (100, 60) measuring 50x40. Box anchored at (-20, -40):
    // width = 150 - (-20) + 20, height = 100 - (-40) + 20.
    const { container } = renderSymbol();
    expect(box(container).style.width).toBe("190px");
    expect(box(container).style.height).toBe("160px");
  });

  it("should fall back to the padding rectangle without members", () => {
    const { container } = renderSymbol({}, new Map());
    expect(box(container).style.width).toBe("40px");
    expect(box(container).style.height).toBe("60px");
  });

  it("should track a member growing and shrinking", () => {
    const resized = (m2: { width: number; height: number }): RFNode[] =>
      initialNodes.map((n) => (n.id === "m2" ? { ...n, measured: m2 } : n));
    const Resize = ({
      label,
      nodes,
    }: {
      label: string;
      nodes: RFNode[];
    }): ReactElement => {
      const setNodes = useOptionsStore((s) => s.setNodes);
      return <button onClick={() => setNodes(nodes)}>{label}</button>;
    };
    const { container, getByText } = render(
      <ReactFlowProvider initialNodes={initialNodes}>
        <Haul.Provider>
          <GroupBox.Parents.Context value={PARENTS}>
            <div data-id="g1">
              <GroupBox.spec.Node
                nodeKey="g1"
                selected={false}
                name=""
                onNameChange={vi.fn()}
                onConfigChange={vi.fn()}
                config={UPGRADED}
              />
            </div>
          </GroupBox.Parents.Context>
          <Resize label="grow" nodes={resized({ width: 80, height: 90 })} />
          <Resize label="shrink" nodes={resized({ width: 10, height: 10 })} />
        </Haul.Provider>
      </ReactFlowProvider>,
    );
    expect(box(container).style.width).toBe("190px");
    fireEvent.click(getByText("grow"));
    expect(box(container).style.width).toBe("220px");
    expect(box(container).style.height).toBe("210px");
    fireEvent.click(getByText("shrink"));
    expect(box(container).style.width).toBe("150px");
    expect(box(container).style.height).toBe("130px");
  });

  it("should show the lock chip when selected", () => {
    const { container } = renderSymbol({ selected: true });
    expect(container.querySelector(".pluto-group-box__lock")).not.toBeNull();
  });

  it("should hide the lock chip when not selected", () => {
    const { container } = renderSymbol();
    expect(container.querySelector(".pluto-group-box__lock")).toBeNull();
  });

  it("should hide the lock chip on a nested group", () => {
    const { container } = renderSymbol({ selected: true, draggable: false });
    expect(container.querySelector(".pluto-group-box__lock")).toBeNull();
  });

  it("should keep the chip on a locked, undraggable box", () => {
    const { container } = renderSymbol({
      selected: true,
      draggable: false,
      locked: ["g1"],
    });
    expect(container.querySelector(".pluto-group-box__lock")).not.toBeNull();
  });

  it("should show the open padlock while unlocked, and report a click on it", () => {
    const onLock = vi.fn();
    const { container } = renderSymbol({ selected: true, locked: ["g2"], onLock });
    expect(container.querySelector(".lyra-icon--unlock")).not.toBeNull();
    expect(container.querySelector(".lyra-icon--lock")).toBeNull();
    fireEvent.click(chip(container));
    expect(onLock).toHaveBeenCalledWith("g1");
  });

  it("should show the closed padlock while locked, and report a click on it", () => {
    const onLock = vi.fn();
    const { container } = renderSymbol({ selected: true, locked: ["g1"], onLock });
    expect(container.querySelector(".lyra-icon--lock")).not.toBeNull();
    fireEvent.click(chip(container));
    expect(onLock).toHaveBeenCalledWith("g1");
  });
});
