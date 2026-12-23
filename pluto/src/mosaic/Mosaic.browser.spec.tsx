// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Haul } from "@synnaxlabs/lyra/haul";
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { fireDragEvent } from "@synnaxlabs/lyra/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { Mosaic } from "@/mosaic";
import { LeafTabs, stubLeafRects } from "@/mosaic/testutil";

const WIDTH = 800;
const HEIGHT = 500;

const Leaf = ({ nodeKey }: { nodeKey: number }): ReactElement => (
  <Mosaic.Leaf nodeKey={nodeKey} data-testid={`leaf-${nodeKey}`}>
    <Tabs.Frame initialValue="a" data-testid={`tabs-${nodeKey}`}>
      <Tabs.Selector>
        <Tabs.Tab itemKey="a">Tab a</Tabs.Tab>
      </Tabs.Selector>
      <Tabs.Content itemKey="a">Content {nodeKey}</Tabs.Content>
    </Tabs.Frame>
  </Mosaic.Leaf>
);

const renderMosaic = async (): Promise<Element> => {
  const { container } = await renderThemed(
    <div style={{ width: WIDTH, height: HEIGHT }}>
      <Haul.Provider>
        <Mosaic.Frame>
          <Mosaic.Split nodeKey={1}>
            <Leaf nodeKey={2} />
            <Leaf nodeKey={3} />
          </Mosaic.Split>
        </Mosaic.Frame>
      </Haul.Provider>
    </div>,
  );
  const frame = container.querySelector(`.${CSS.B("mosaic")}`);
  if (frame == null) throw new Error("mosaic frame not found");
  return frame;
};

const leaf = (key: number): Element => {
  const el = document.querySelector(`[data-testid="leaf-${key}"]`);
  if (el == null) throw new Error(`leaf ${key} not found`);
  return el;
};

const DRAG = { dataTransfer: new DataTransfer() };

const TabSource = (): ReactElement => {
  const { startDrag } = Haul.useDrag({ type: "test-source", key: "source" });
  return (
    <button
      hidden
      data-testid="drag-source"
      onDragStart={(event) =>
        startDrag({ event, items: [Mosaic.createTabDropHaulItem("x")], preview: null })
      }
    />
  );
};

const startTabDrag = async (): Promise<Element> => {
  fireEvent.dragStart(screen.getByTestId("drag-source"), DRAG);
  return await waitFor(() => {
    const shield = document.querySelector(`.${CSS.BE("mosaic", "shield")}`);
    if (shield == null) throw new Error("the drop shield did not render");
    return shield;
  });
};

describe("Mosaic", () => {
  it("should keep its drop shield under an overlay above the mosaic", async () => {
    await renderThemed(
      <div style={{ position: "relative", width: WIDTH, height: HEIGHT }}>
        <Haul.Provider>
          <TabSource />
          <Mosaic.Frame>
            <LeafTabs nodeKey={1} tabs={["a"]} />
          </Mosaic.Frame>
          <div
            data-testid="overlay"
            style={{ position: "absolute", zIndex: 200, top: 200, left: 0, width: 100 }}
          >
            Overlay
          </div>
        </Haul.Provider>
      </div>,
    );
    await startTabDrag();
    // The overlay sits over the leaf's content, below the tab strip.
    const overlay = screen.getByTestId("overlay");
    const rect = overlay.getBoundingClientRect();
    expect(document.elementFromPoint(rect.left + 10, rect.top + 5)).toBe(overlay);
  });

  it("should keep its drop shield over the content of a leaf", async () => {
    await renderThemed(
      <Haul.Provider>
        <TabSource />
        <Mosaic.Frame>
          <Mosaic.Leaf nodeKey={1}>
            <div data-testid="content" style={{ position: "relative", zIndex: 100 }}>
              Content
            </div>
            <Mosaic.Shield />
          </Mosaic.Leaf>
        </Mosaic.Frame>
      </Haul.Provider>,
    );
    const content = screen.getByTestId("content");
    const { left, top } = content.getBoundingClientRect();
    expect(document.elementFromPoint(left + 5, top + 5)).toBe(content);
    const shield = await startTabDrag();
    expect(document.elementFromPoint(left + 5, top + 5)).toBe(shield);
  });

  it("should not cover the canvas that draws under its leaves", async () => {
    await renderThemed(
      <div style={{ position: "relative", width: WIDTH, height: HEIGHT }}>
        <div
          data-testid="canvas"
          style={{ position: "absolute", inset: 0, zIndex: 0 }}
        />
        <Haul.Provider>
          <Mosaic.Frame>
            <LeafTabs nodeKey={1} tabs={["a"]} />
          </Mosaic.Frame>
        </Haul.Provider>
      </div>,
    );
    const canvas = screen.getByTestId("canvas");
    const { left, top } = canvas.getBoundingClientRect();
    const stack = document.elementsFromPoint(left + WIDTH / 2, top + HEIGHT / 2);
    const mosaic = stack.findIndex((el) => el.classList.contains(CSS.B("mosaic")));
    expect(mosaic).toBeGreaterThan(-1);
    expect(stack.indexOf(canvas)).toBeGreaterThan(-1);
    expect(stack.indexOf(canvas)).toBeLessThan(mosaic);
  });

  it("should fill its container", async () => {
    const rect = (await renderMosaic()).getBoundingClientRect();
    expect(rect.width).toBe(WIDTH);
    expect(rect.height).toBe(HEIGHT);
  });

  it("should lay out as a block, not a flex box", async () => {
    expect(computed(await renderMosaic(), "display")).toBe("block");
  });

  it("should lift off the page with the lift shadow", async () => {
    expect(computed(await renderMosaic(), "box-shadow")).toBe(
      resolve("var(--pluto-shadow-lift)", "box-shadow"),
    );
  });

  it("should split its width between two full height leaves", async () => {
    const frame = (await renderMosaic()).getBoundingClientRect();
    const first = leaf(2).getBoundingClientRect();
    const second = leaf(3).getBoundingClientRect();
    expect(first.left).toBe(frame.left);
    expect(second.right).toBeCloseTo(frame.right, 0);
    expect(second.left).toBeGreaterThanOrEqual(first.right);
    for (const pane of [first, second]) {
      expect(pane.height).toBe(HEIGHT);
      expect(pane.width).toBeCloseTo(WIDTH / 2, -1);
    }
  });

  it("should fill each leaf with its tabs", async () => {
    await renderMosaic();
    const tabs = leaf(2).querySelector('[data-testid="tabs-2"]');
    if (tabs == null) throw new Error("tabs not found");
    const outer = leaf(2).getBoundingClientRect();
    const inner = tabs.getBoundingClientRect();
    expect(inner.width).toBe(outer.width);
    expect(inner.height).toBe(outer.height);
  });

  describe("useDragTab", () => {
    it("should picture a dragged tab without its close button", () => {
      const ClosableTab = (): ReactElement => {
        const { startDrag, onDragEnd } = Mosaic.useDragTab();
        return (
          <Tabs.Frame initialValue="a">
            <Tabs.Selector>
              <Tabs.Tab
                itemKey="a"
                draggable
                onDragStart={(e) => startDrag(e, "a")}
                onDragEnd={onDragEnd}
              >
                Tab a
                <Tabs.Close />
              </Tabs.Tab>
            </Tabs.Selector>
          </Tabs.Frame>
        );
      };
      render(
        <Haul.Provider>
          <ClosableTab />
        </Haul.Provider>,
      );
      fireEvent.dragStart(screen.getByRole("tab", { name: /Tab a/ }), DRAG);
      const layer = document.querySelector(".lyra-haul__layer");
      expect(layer?.textContent).toBe("Tab a");
      expect(layer?.querySelector('[aria-label="Close"]')).toBeNull();
      expect(screen.getByRole("button", { name: "Close" })).toBeDefined();
    });

    it("should paint the split mask in the strong drop highlight", async () => {
      await renderThemed(
        <Haul.Provider>
          <Mosaic.Frame onDrop={vi.fn()}>
            <LeafTabs nodeKey={1} tabs={["a", "b"]} />
            <LeafTabs nodeKey={2} tabs={["c"]} />
          </Mosaic.Frame>
        </Haul.Provider>,
      );
      fireEvent.dragStart(screen.getByRole("tab", { name: "Tab a" }), DRAG);
      const target = screen.getByTestId("leaf-2");
      stubLeafRects(target);
      fireDragEvent(target, "dragOver", { x: 200, y: 150 });
      const mask = target.querySelector(`.${CSS.BE("mosaic", "mask")}`);
      if (mask == null) throw new Error("the split mask did not render");
      expect(computed(mask, "background-color")).toBe(
        resolve("var(--haul-over-background)", "background-color"),
      );
    });

    it("should haul a tab dragged from one leaf onto another", () => {
      const onDrop = vi.fn();
      render(
        <Haul.Provider>
          <Mosaic.Frame onDrop={onDrop}>
            <LeafTabs nodeKey={1} tabs={["a", "b"]} />
            <LeafTabs nodeKey={2} tabs={["c"]} />
          </Mosaic.Frame>
        </Haul.Provider>,
      );
      fireEvent.dragStart(screen.getByRole("tab", { name: "Tab a" }), DRAG);
      const target = screen.getByTestId("leaf-2");
      stubLeafRects(target);
      fireDragEvent(target, "drop", { x: 200, y: 150 });
      expect(onDrop).toHaveBeenCalledWith({
        nodeKey: 2,
        tabKey: "a",
        location: "center",
        index: undefined,
      });
    });
  });
});
