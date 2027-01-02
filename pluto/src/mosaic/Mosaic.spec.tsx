// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Haul } from "@synnaxlabs/lyra/haul";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { fireDragEvent, mockBoundingClientRect } from "@synnaxlabs/lyra/testutil";
import { fireEvent, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, type Mock, vi } from "vitest";

import { Mosaic } from "@/mosaic";
import { LeafTabs, stubLeafRects } from "@/mosaic/testutil";

interface DragSourceProps {
  items: Haul.Item[];
}

const DragSource = ({ items }: DragSourceProps): ReactElement => {
  const { startDrag } = Haul.useDrag({ type: "test-source", key: "source" });
  return (
    <button
      data-testid="drag-source"
      onDragStart={(event) => startDrag({ event, items, preview: null })}
    />
  );
};

interface HarnessProps extends Omit<Mosaic.FrameProps, "children"> {
  tabs?: string[];
  items?: Haul.Item[];
}

const Harness = ({
  tabs = ["a", "b", "c"],
  items = [],
  ...rest
}: HarnessProps): ReactElement => (
  <Haul.Provider>
    <DragSource items={items} />
    <Mosaic.Frame {...rest}>
      <LeafTabs nodeKey={1} tabs={tabs} />
    </Mosaic.Frame>
  </Haul.Provider>
);

interface TargetProps {
  onDrop: () => void;
}

/** A drop target for items of type "range". */
const Target = ({ onDrop }: TargetProps): ReactElement => {
  const dropProps = Haul.useDrop({
    type: "target",
    canDrop: ({ items }) => items.some(({ type }) => type === "range"),
    onDrop: ({ items }) => {
      onDrop();
      return items;
    },
  });
  return <div data-testid="target" {...dropProps} />;
};

interface TargetLeafProps extends Pick<Mosaic.FrameProps, "onCreate"> {
  items: Haul.Item[];
  onTargetDrop: () => void;
}

/** A leaf whose content holds its own drop target. */
const TargetLeaf = ({
  items,
  onCreate,
  onTargetDrop,
}: TargetLeafProps): ReactElement => (
  <Haul.Provider>
    <DragSource items={items} />
    <Mosaic.Frame onCreate={onCreate}>
      <Mosaic.Leaf nodeKey={1} data-testid="leaf-1">
        <Target onDrop={onTargetDrop} />
        <Mosaic.Shield />
      </Mosaic.Leaf>
    </Mosaic.Frame>
  </Haul.Provider>
);

/** Renders the harness with a hauled tab and returns its drop handler. */
const renderTabDrag = (): Mock => {
  const onDrop = vi.fn();
  render(<Harness onDrop={onDrop} items={[Mosaic.createTabDropHaulItem("x")]} />);
  return onDrop;
};

const leaf = (key: number = 1): HTMLElement => screen.getByTestId(`leaf-${key}`);

const strip = (key: number = 1): HTMLElement => {
  const el = leaf(key).querySelector<HTMLElement>(Tabs.LIST_SELECTOR);
  if (el == null) throw new Error("tab strip not found");
  return el;
};

const beginDrag = (target: HTMLElement): void => {
  fireEvent.dragStart(screen.getByTestId("drag-source"));
  stubLeafRects(target);
};

const dragOver = (target: HTMLElement, x: number, y: number): void =>
  fireDragEvent(target, "dragOver", { x, y });

const drop = (target: HTMLElement, x: number, y: number): void =>
  fireDragEvent(target, "drop", { x, y });

const mask = (): HTMLElement | null => document.querySelector(".pluto-mosaic__mask");

const shield = (): HTMLElement | null =>
  document.querySelector(".pluto-mosaic__shield");

const ghost = (): HTMLElement | null => document.querySelector(".lyra-tabs__ghost");

describe("Mosaic", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  describe("Leaf", () => {
    it("should throw when rendered outside a Frame", () => {
      expect(() => render(<Mosaic.Leaf nodeKey={1}>content</Mosaic.Leaf>)).toThrow(
        "Mosaic.Leaf must be used within Mosaic.Frame",
      );
    });

    it("should report a center drop of a hauled tab", () => {
      const onDrop = renderTabDrag();
      beginDrag(leaf());
      drop(leaf(), 200, 150);
      expect(onDrop).toHaveBeenCalledTimes(1);
      expect(onDrop).toHaveBeenCalledWith({
        nodeKey: 1,
        tabKey: "x",
        location: "center",
        index: undefined,
      });
    });

    it.each<[string, number, number]>([
      ["left", 40, 150],
      ["right", 360, 150],
      ["top", 200, 40],
      ["bottom", 200, 280],
    ])("should report a %s drop at the matching edge", (location, x, y) => {
      const onDrop = renderTabDrag();
      beginDrag(leaf());
      drop(leaf(), x, y);
      expect(onDrop).toHaveBeenCalledWith(expect.objectContaining({ location }));
    });

    it.each<[string, number, number]>([
      ["top", 100, 75],
      ["top", 300, 75],
      ["bottom", 100, 225],
      ["bottom", 300, 225],
    ])("should report a %s drop on a diagonal of the leaf", (location, x, y) => {
      const onDrop = renderTabDrag();
      beginDrag(leaf());
      drop(leaf(), x, y);
      expect(onDrop).toHaveBeenCalledWith(expect.objectContaining({ location }));
    });

    it("should resolve strip drops to a center drop at the insertion index, claimed before the leaf multi-fires", () => {
      const onDrop = renderTabDrag();
      beginDrag(leaf());
      // The drop bubbles from the strip to the leaf, which is its own drop
      // target: a single onDrop call proves the strip claimed the event first.
      drop(strip(), 140, 16);
      expect(onDrop).toHaveBeenCalledTimes(1);
      expect(onDrop).toHaveBeenCalledWith({
        nodeKey: 1,
        tabKey: "x",
        location: "center",
        index: 1,
      });
    });

    it("should reject dropping a leaf's sole tab back onto its own strip", () => {
      const onDrop = vi.fn();
      render(
        <Harness
          tabs={["a"]}
          onDrop={onDrop}
          items={[Mosaic.createTabDropHaulItem("a")]}
        />,
      );
      beginDrag(leaf());
      drop(strip(), 50, 16);
      expect(onDrop).not.toHaveBeenCalled();
    });

    it("should resolve a drop past the last tab to the end of the strip", () => {
      const onDrop = renderTabDrag();
      beginDrag(leaf());
      drop(strip(), 380, 16);
      expect(onDrop).toHaveBeenCalledTimes(1);
      expect(onDrop).toHaveBeenCalledWith(expect.objectContaining({ index: 3 }));
    });

    it("should report creation drops on the strip with the insertion index", () => {
      const onCreate = vi.fn();
      render(
        <Harness
          onCreate={onCreate}
          items={[Mosaic.createTabCreateHaulItem("tab:1")]}
        />,
      );
      beginDrag(leaf());
      drop(strip(), 140, 16);
      expect(onCreate).toHaveBeenCalledTimes(1);
      expect(onCreate).toHaveBeenCalledWith({
        nodeKey: 1,
        location: "center",
        tabKeys: ["tab:1"],
        index: 1,
      });
    });

    it("should treat any drop on an empty leaf as a center drop", () => {
      const onDrop = vi.fn();
      render(
        <Harness
          tabs={[]}
          onDrop={onDrop}
          items={[Mosaic.createTabDropHaulItem("x")]}
        />,
      );
      beginDrag(leaf());
      drop(leaf(), 40, 150);
      expect(onDrop).toHaveBeenCalledWith(
        expect.objectContaining({ location: "center" }),
      );
    });

    it("should refuse a drop containing all of the leaf's own tabs", () => {
      const onDrop = vi.fn();
      render(
        <Harness
          tabs={["a"]}
          onDrop={onDrop}
          items={[Mosaic.createTabDropHaulItem("a")]}
        />,
      );
      beginDrag(leaf());
      drop(leaf(), 200, 150);
      expect(onDrop).not.toHaveBeenCalled();
    });

    it("should accept a drop of the leaf's own tab when others remain", () => {
      const onDrop = vi.fn();
      render(
        <Harness
          tabs={["a", "b"]}
          onDrop={onDrop}
          items={[Mosaic.createTabDropHaulItem("a")]}
        />,
      );
      beginDrag(leaf());
      drop(leaf(), 200, 150);
      expect(onDrop).toHaveBeenCalledWith(expect.objectContaining({ tabKey: "a" }));
    });

    it("should report creation drops with every created key", () => {
      const onCreate = vi.fn();
      render(
        <Harness
          onCreate={onCreate}
          items={[
            Mosaic.createTabCreateHaulItem("tab:1"),
            Mosaic.createTabCreateHaulItem("tab:2"),
          ]}
        />,
      );
      beginDrag(leaf());
      drop(leaf(), 40, 150);
      expect(onCreate).toHaveBeenCalledWith({
        nodeKey: 1,
        location: "left",
        tabKeys: ["tab:1", "tab:2"],
        index: undefined,
      });
    });

    it("should hand file drops to onFileDrop with the drop location", () => {
      const onFileDrop = vi.fn();
      render(<Harness onFileDrop={onFileDrop} items={[Haul.FILE]} />);
      beginDrag(leaf());
      drop(leaf(), 200, 150);
      expect(onFileDrop).toHaveBeenCalledWith(
        expect.objectContaining({ nodeKey: 1, location: "center" }),
      );
    });

    it("should resolve file drops on the tab strip to a center drop", () => {
      const onFileDrop = vi.fn();
      render(<Harness onFileDrop={onFileDrop} items={[Haul.FILE]} />);
      beginDrag(leaf());
      drop(strip(), 150, 16);
      expect(onFileDrop).toHaveBeenCalledTimes(1);
      expect(onFileDrop).toHaveBeenCalledWith(
        expect.objectContaining({ nodeKey: 1, location: "center" }),
      );
    });

    it("should mask the whole leaf while a file drag is over the strip", () => {
      render(<Harness onFileDrop={vi.fn()} items={[Haul.FILE]} />);
      beginDrag(leaf());
      dragOver(strip(), 150, 16);
      const el = mask();
      expect(el).not.toBeNull();
      expect(el?.className).toContain("pluto-mosaic__mask--center");
    });

    it("should ignore file drops when the frame has no onFileDrop", () => {
      const onDrop = vi.fn();
      const onCreate = vi.fn();
      render(<Harness onDrop={onDrop} onCreate={onCreate} items={[Haul.FILE]} />);
      beginDrag(leaf());
      drop(leaf(), 200, 150);
      expect(onDrop).not.toHaveBeenCalled();
      expect(onCreate).not.toHaveBeenCalled();
    });

    it("should mask the affected half while dragging over an edge", () => {
      renderTabDrag();
      beginDrag(leaf());
      dragOver(leaf(), 40, 150);
      const el = mask();
      expect(el).not.toBeNull();
      expect(el?.className).toContain("pluto-mosaic__mask--left");
    });

    it("should swap the mask for the strip's ghost slot over the strip", () => {
      renderTabDrag();
      beginDrag(leaf());
      dragOver(leaf(), 40, 150);
      expect(mask()).not.toBeNull();
      // Crossing from the leaf body into the strip fires dragleave on the leaf;
      // jsdom does not synthesize it, so fire it by hand before the strip dragover.
      fireEvent.dragLeave(leaf(), { relatedTarget: strip() });
      dragOver(strip(), 150, 16);
      expect(mask()).toBeNull();
      expect(ghost()).not.toBeNull();
    });

    it("should not re-mask the leaf while dragging over the strip", () => {
      renderTabDrag();
      beginDrag(leaf());
      dragOver(strip(), 150, 16);
      expect(ghost()).not.toBeNull();
      expect(mask()).toBeNull();
    });

    it("should clear the mask when the drag leaves the leaf", () => {
      renderTabDrag();
      beginDrag(leaf());
      dragOver(leaf(), 40, 150);
      expect(mask()).not.toBeNull();
      fireEvent.dragLeave(leaf());
      expect(mask()).toBeNull();
    });

    it("should clear the mask and ghost once a drop lands", () => {
      renderTabDrag();
      beginDrag(leaf());
      dragOver(strip(), 150, 16);
      expect(ghost()).not.toBeNull();
      drop(strip(), 150, 16);
      expect(ghost()).toBeNull();
      expect(mask()).toBeNull();
    });

    it("should shield the leaf's content while a tab drag is in flight", () => {
      renderTabDrag();
      expect(shield()).toBeNull();
      beginDrag(leaf());
      expect(shield()).not.toBeNull();
      drop(leaf(), 200, 150);
      expect(shield()).toBeNull();
    });

    it("should not shield the leaf for unrelated drags", () => {
      render(<Harness items={[{ type: "unrelated", key: "u" }]} />);
      beginDrag(leaf());
      expect(shield()).toBeNull();
    });

    it("should leave the content uncovered for a yielding tab-create drag", () => {
      render(
        <Harness items={[Mosaic.createTabCreateHaulItem("y", { yielding: true })]} />,
      );
      beginDrag(leaf());
      expect(shield()).toBeNull();
    });

    it("should create a yielding tab dropped on content with no target of its own", () => {
      const onCreate = vi.fn();
      render(
        <Harness
          onCreate={onCreate}
          items={[Mosaic.createTabCreateHaulItem("y", { yielding: true })]}
        />,
      );
      beginDrag(leaf());
      drop(screen.getByText("Content a"), 200, 150);
      expect(onCreate).toHaveBeenCalledWith(
        expect.objectContaining({ nodeKey: 1, tabKeys: ["y"] }),
      );
    });

    it("should give a yielding drag to a drop target in the content", () => {
      const onCreate = vi.fn();
      const onTargetDrop = vi.fn();
      render(
        <TargetLeaf
          onCreate={onCreate}
          onTargetDrop={onTargetDrop}
          items={[
            { type: "range", key: "r" },
            Mosaic.createTabCreateHaulItem("r", { yielding: true }),
          ]}
        />,
      );
      beginDrag(leaf());
      drop(screen.getByTestId("target"), 200, 150);
      expect(onTargetDrop).toHaveBeenCalledTimes(1);
      expect(onCreate).not.toHaveBeenCalled();
    });

    // Without the shield a tab's own content swallows the drag, so the leaf never
    // resolves a region and an OS file drop lands nowhere.
    it("should shield the leaf's content while an OS file drag is in flight", () => {
      render(<Harness onFileDrop={vi.fn()} items={[Haul.FILE]} />);
      expect(shield()).toBeNull();
      beginDrag(leaf());
      expect(shield()).not.toBeNull();
      drop(leaf(), 200, 150);
      expect(shield()).toBeNull();
    });

    it("should not shield the leaf for a file drag the frame does not accept", () => {
      render(<Harness items={[Haul.FILE]} />);
      beginDrag(leaf());
      expect(shield()).toBeNull();
    });
  });

  describe("Split", () => {
    beforeEach(() => {
      vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(
        mockBoundingClientRect(0, 0, 1000, 1000),
      );
    });

    it("should render both children", () => {
      render(
        <Mosaic.Frame>
          <Mosaic.Split nodeKey={1}>
            <p>First</p>
            <p>Last</p>
          </Mosaic.Split>
        </Mosaic.Frame>,
      );
      expect(screen.getByText("First")).toBeTruthy();
      expect(screen.getByText("Last")).toBeTruthy();
    });

    it("should report the committed ratio to the frame's onResize", () => {
      const onResize = vi.fn();
      const c = render(
        <Mosaic.Frame onResize={onResize}>
          <Mosaic.Split nodeKey={2}>
            <p>First</p>
            <p>Last</p>
          </Mosaic.Split>
        </Mosaic.Frame>,
      );
      const handle = c.container.querySelector<HTMLElement>(".lyra-resize__handle");
      if (handle == null) throw new Error("resize handle not found");
      fireEvent.pointerDown(handle, {
        pointerId: 1,
        button: 0,
        isPrimary: true,
        clientX: 500,
        clientY: 0,
      });
      fireEvent.pointerMove(window, { pointerId: 1, clientX: 750, clientY: 0 });
      fireEvent.pointerUp(window, { pointerId: 1, clientX: 750, clientY: 0 });
      expect(onResize).toHaveBeenCalledTimes(1);
      const [splitKey, size] = onResize.mock.lastCall as [number, number];
      expect(splitKey).toEqual(2);
      expect(size).toBeCloseTo(0.75, 2);
    });
  });

  describe("Frame", () => {
    it("should render children inside a mosaic container", () => {
      render(
        <Mosaic.Frame>
          <p>child</p>
        </Mosaic.Frame>,
      );
      expect(document.querySelector(".pluto-mosaic")).not.toBeNull();
      expect(screen.getByText("child")).toBeTruthy();
    });
  });
});
