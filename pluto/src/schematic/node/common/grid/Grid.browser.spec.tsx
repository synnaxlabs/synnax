// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { renderThemed, treatment } from "@synnaxlabs/lyra/styletest";
import type { location } from "@synnaxlabs/x";
import { fireEvent, render, renderHook, screen } from "@testing-library/react";
import { type Node, ReactFlowProvider, ResizeControlVariant } from "@xyflow/react";
import { type ReactElement, type ReactNode, useEffect } from "react";
import { describe, expect, it, vi } from "vitest";

import { Grid } from "@/schematic/node/common/grid";

const NODE_KEY = "node-1";

interface GridHostProps extends Omit<Grid.GridProps, "children"> {
  children: ReactNode;
  initialNodes?: Node[];
}

const lockedNode = (key: string): Node => ({
  id: key,
  position: { x: 0, y: 0 },
  data: {},
  draggable: false,
});

// Wraps Grid in a ReactFlowProvider (the lock gate reads the node store), inside
// `data-id={nodeKey}` as React Flow draws a node.
const GridHost = ({ children, initialNodes, ...rest }: GridHostProps): ReactElement => (
  <ReactFlowProvider initialNodes={initialNodes}>
    <div data-id={rest.nodeKey}>
      <Grid.Grid {...rest}>{children}</Grid.Grid>
    </div>
  </ReactFlowProvider>
);

const slot = (container: HTMLElement, loc: location.Location): HTMLElement | null =>
  container.querySelector(`.pluto-grid__item.lyra--location-${loc}`);

const dragHandle = (container: HTMLElement): HTMLElement | null =>
  container.querySelector(".pluto-drag-handle");

const rotateButton = (container: HTMLElement): HTMLElement | null =>
  container.querySelector(".pluto-grid__rotate");

describe("Grid item tagging", () => {
  it("should keep its body mounted while an item comes and goes", () => {
    const Badge = Grid.createItem(({ shown }: { shown: boolean }) =>
      shown ? (
        <Grid.Item itemKey="badge" location="bottom">
          <div />
        </Grid.Item>
      ) : null,
    );
    const mounted = vi.fn();
    const Body = (): ReactElement => {
      useEffect(mounted, []);
      return <div />;
    };
    const grid = (shown: boolean): ReactElement => (
      <GridHost editable={false} nodeKey={NODE_KEY}>
        <Badge shown={shown} />
        <Body />
      </GridHost>
    );
    const { rerender } = render(grid(false));
    rerender(grid(true));
    rerender(grid(false));
    expect(mounted).toHaveBeenCalledTimes(1);
  });

  it("should let createItem produce components that splitChildren resolves as items", () => {
    const Tagged = Grid.createItem<{ itemKey: string; loc: location.Location }>(
      ({ itemKey, loc }) => (
        <Grid.Item itemKey={itemKey} location={loc}>
          <div data-testid={`tagged-${itemKey}`}>{itemKey}</div>
        </Grid.Item>
      ),
    );
    const { container } = render(
      <GridHost editable={false} nodeKey={NODE_KEY}>
        <Tagged itemKey="a" loc="top" />
        <span data-testid="body-text">body content</span>
      </GridHost>,
    );
    const top = slot(container, "top");
    expect(top?.querySelector('[data-testid="tagged-a"]')).not.toBeNull();
    expect(
      dragHandle(container)?.querySelector('[data-testid="body-text"]'),
    ).not.toBeNull();
  });

  it("should treat untagged components as body content even when shaped like an item", () => {
    const Untagged = ({ itemKey }: { itemKey: string }) => (
      <Grid.Item itemKey={itemKey} location="top">
        <div data-testid={`untagged-${itemKey}`}>{itemKey}</div>
      </Grid.Item>
    );
    const { container } = render(
      <GridHost editable={false} nodeKey={NODE_KEY}>
        <Untagged itemKey="ghost" />
      </GridHost>,
    );
    expect(slot(container, "top")).toBeNull();
    expect(
      dragHandle(container)?.querySelector('[data-testid="untagged-ghost"]'),
    ).not.toBeNull();
  });

  it("should treat tagged components that do not return a Grid.Item as body content", () => {
    const TaggedButWrong = Grid.createItem<{ label: string }>(({ label }) => (
      <div data-testid="not-an-item">{label}</div>
    ));
    const { container } = render(
      <GridHost editable={false} nodeKey={NODE_KEY}>
        <TaggedButWrong label="hello" />
      </GridHost>,
    );
    // resolveItem returns null when the rendered element is not Grid.Item, and
    // splitChildren puts null-resolving children into `body`. So the original
    // TaggedButWrong component lands inside the drag-handle wrapper.
    const handle = dragHandle(container);
    expect(handle).not.toBeNull();
    expect(handle?.querySelector('[data-testid="not-an-item"]')).not.toBeNull();
    // It is not promoted into a slot.
    expect(slot(container, "top")).toBeNull();
  });
});

describe("Grid slot layout", () => {
  it("should route each item into the slot that matches its location", () => {
    const { container } = render(
      <GridHost editable={false} nodeKey={NODE_KEY}>
        <Grid.Item itemKey="t" location="top">
          <div data-testid="t">T</div>
        </Grid.Item>
        <Grid.Item itemKey="r" location="right">
          <div data-testid="r">R</div>
        </Grid.Item>
        <Grid.Item itemKey="b" location="bottom">
          <div data-testid="b">B</div>
        </Grid.Item>
        <Grid.Item itemKey="l" location="left">
          <div data-testid="l">L</div>
        </Grid.Item>
      </GridHost>,
    );
    expect(slot(container, "top")?.querySelector('[data-testid="t"]')).not.toBeNull();
    expect(slot(container, "right")?.querySelector('[data-testid="r"]')).not.toBeNull();
    expect(
      slot(container, "bottom")?.querySelector('[data-testid="b"]'),
    ).not.toBeNull();
    expect(slot(container, "left")?.querySelector('[data-testid="l"]')).not.toBeNull();
  });

  it("should keep an item on its start side when the body cannot hold it", () => {
    const places = schematic.placesZ.parse({
      items: [{ item: "label", side: "center" }],
    });
    const { container } = render(
      <GridHost editable nodeKey={NODE_KEY} places={places}>
        <Grid.Item itemKey="label" location="top">
          <div data-testid="c">C</div>
        </Grid.Item>
      </GridHost>,
    );
    expect(slot(container, "center")).toBeNull();
    expect(slot(container, "top")?.querySelector('[data-testid="c"]')).not.toBeNull();
  });

  it("should render an item in the center that the body can hold", () => {
    const { container } = render(
      <GridHost editable nodeKey={NODE_KEY} inside={["label"]}>
        <Grid.Item itemKey="label" location="center">
          <div data-testid="c">C</div>
        </Grid.Item>
      </GridHost>,
    );
    expect(
      slot(container, "center")?.querySelector('[data-testid="c"]'),
    ).not.toBeNull();
  });

  it.each([
    { editable: false, drags: "the symbol" },
    { editable: true, drags: "the item" },
  ])(
    "should let a press on an item in the center move $drags when editable is $editable",
    ({ editable }) => {
      const { container } = render(
        <GridHost
          editable={editable}
          nodeKey={NODE_KEY}
          inside={["label"]}
          onPlacesChange={vi.fn()}
        >
          <Grid.Item itemKey="label" location="center">
            <div data-testid="c">C</div>
          </Grid.Item>
        </GridHost>,
      );
      const item = container.querySelector('[data-testid="c"]');
      expect(item?.classList.contains("pluto-drag-handle")).toBe(!editable);
      expect(item?.classList.contains("nodrag")).toBe(editable);
    },
  );

  it("should render body content inside the drag-handle wrapper", () => {
    const { container } = render(
      <GridHost editable={false} nodeKey={NODE_KEY}>
        <Grid.Item itemKey="t" location="top">
          <div data-testid="t">T</div>
        </Grid.Item>
        <div data-testid="symbol">{"<symbol>"}</div>
      </GridHost>,
    );
    expect(
      dragHandle(container)?.querySelector('[data-testid="symbol"]'),
    ).not.toBeNull();
    // And the item is NOT inside the drag-handle.
    expect(dragHandle(container)?.querySelector('[data-testid="t"]')).toBeNull();
  });

  it("should not render an empty static slot when no items target that edge", () => {
    const { container } = render(
      <GridHost editable={false} nodeKey={NODE_KEY}>
        <Grid.Item itemKey="t" location="top">
          <div data-testid="t">T</div>
        </Grid.Item>
      </GridHost>,
    );
    expect(slot(container, "top")).not.toBeNull();
    expect(slot(container, "left")).toBeNull();
    expect(slot(container, "right")).toBeNull();
    expect(slot(container, "bottom")).toBeNull();
  });
});

describe("Grid rotate control", () => {
  it("should not render the rotate button when editable is false", () => {
    const { container } = render(
      <GridHost editable={false} nodeKey={NODE_KEY}>
        <div>body</div>
      </GridHost>,
    );
    expect(rotateButton(container)).toBeNull();
  });

  it("should render the rotate button when editable is true", () => {
    const { container } = render(
      <GridHost editable nodeKey={NODE_KEY}>
        <div>body</div>
      </GridHost>,
    );
    expect(rotateButton(container)).not.toBeNull();
  });

  it("should hide the rotate button when the node is not draggable", () => {
    const { container } = render(
      <GridHost editable nodeKey={NODE_KEY} initialNodes={[lockedNode(NODE_KEY)]}>
        <div>body</div>
      </GridHost>,
    );
    expect(rotateButton(container)).toBeNull();
  });

  it("should hide the rotate button when allowRotate is false", () => {
    const { container } = render(
      <GridHost editable nodeKey={NODE_KEY} allowRotate={false}>
        <div>body</div>
      </GridHost>,
    );
    expect(rotateButton(container)).toBeNull();
  });

  it.each<[location.Outer, location.Outer]>([
    ["left", "bottom"],
    ["bottom", "right"],
    ["right", "top"],
    ["top", "left"],
  ])(
    "should rotate orientation %s to %s clockwise on click",
    (orientation, expected) => {
      const onRotate = vi.fn();
      const { container } = render(
        <GridHost
          editable
          nodeKey={NODE_KEY}
          orientation={orientation}
          onRotate={onRotate}
        >
          <div>body</div>
        </GridHost>,
      );
      fireEvent.click(rotateButton(container) as HTMLElement);
      expect(onRotate).toHaveBeenCalledTimes(1);
      expect(onRotate).toHaveBeenCalledWith({ orientation: expected });
    },
  );
});

describe("Grid resize controls", () => {
  it("uses the theme's tabular digits for live measurements", async () => {
    const label = "Shaft length · 70 px";
    await renderThemed(<Grid.Readout anchor={document.body} label={label} />);
    expect(treatment(screen.getByText(label))).toBe("numeric");
  });

  const EDGES = ["top", "right", "bottom", "left"];
  const CORNERS = ["top-left", "top-right", "bottom-left", "bottom-right"];

  const ResizableHost = ({
    editable = true,
    onResize,
    initialNodes,
  }: Partial<Grid.GridProps> & { initialNodes?: Node[] }): ReactElement => (
    <ReactFlowProvider initialNodes={initialNodes}>
      <div data-id={NODE_KEY}>
        <Grid.Grid editable={editable} nodeKey={NODE_KEY} onResize={onResize}>
          <div>body</div>
        </Grid.Grid>
      </div>
    </ReactFlowProvider>
  );

  const controlEls = (c: HTMLElement) =>
    c.querySelectorAll<HTMLElement>(".react-flow__resize-control");
  const hasControl = (c: HTMLElement, ...classes: string[]) =>
    Array.from(controlEls(c)).some((el) =>
      classes.every((cl) => el.classList.contains(cl)),
    );

  describe("render gating", () => {
    it("should render no controls when the node is not editable", () => {
      const { container } = render(
        <ResizableHost editable={false} onResize={vi.fn()} />,
      );
      expect(controlEls(container)).toHaveLength(0);
    });

    it("should render no controls when no onResize handler is provided", () => {
      const { container } = render(<ResizableHost />);
      expect(controlEls(container)).toHaveLength(0);
    });

    it("should render no controls when the node is not draggable", () => {
      const { container } = render(
        <ResizableHost onResize={vi.fn()} initialNodes={[lockedNode(NODE_KEY)]} />,
      );
      expect(controlEls(container)).toHaveLength(0);
    });

    it("should render eight controls when editable and resizable", () => {
      const { container } = render(<ResizableHost onResize={vi.fn()} />);
      expect(controlEls(container)).toHaveLength(8);
    });
  });

  describe("control rendering", () => {
    it("should render each edge as a line-variant control at its position", () => {
      const { container } = render(<ResizableHost onResize={vi.fn()} />);
      for (const edge of EDGES)
        expect(hasControl(container, edge, ResizeControlVariant.Line)).toBe(true);
    });

    it("should render each corner as a handle-variant control at its position", () => {
      const { container } = render(<ResizableHost onResize={vi.fn()} />);
      for (const corner of CORNERS) {
        const [vertical, horizontal] = corner.split("-");
        expect(
          hasControl(container, vertical, horizontal, ResizeControlVariant.Handle),
        ).toBe(true);
      }
    });
  });
});

describe("Grid inline resize", () => {
  it("should change the inline size by the change in dragged width", () => {
    const onChange = vi.fn();
    const { result } = renderHook(() => Grid.useInlineResize(100, onChange));
    expect(result.current.resizeHandles).toEqual(["left", "right"]);
    result.current.onResizeStart?.({ width: 150, height: 40 });
    result.current.onResize?.({ width: 210, height: 40 });
    expect(onChange).toHaveBeenLastCalledWith(160);
  });

  it("should start from the width that the symbol draws", () => {
    const onChange = vi.fn();
    const { result } = renderHook(() => Grid.useInlineResize(100, onChange, () => 130));
    result.current.onResizeStart?.({ width: 150, height: 40 });
    result.current.onResize?.({ width: 160, height: 40 });
    expect(onChange).toHaveBeenLastCalledWith(140);
  });

  it("should not shrink the inline size below the minimum", () => {
    const onChange = vi.fn();
    const { result } = renderHook(() => Grid.useInlineResize(100, onChange));
    result.current.onResizeStart?.({ width: 150, height: 40 });
    result.current.onResize?.({ width: 10, height: 40 });
    expect(onChange).toHaveBeenLastCalledWith(40);
  });

  it("should round the inline size to whole pixels", () => {
    const onChange = vi.fn();
    const { result } = renderHook(() => Grid.useInlineResize(100, onChange));
    result.current.onResizeStart?.({ width: 150, height: 40 });
    result.current.onResize?.({ width: 180.6, height: 40 });
    expect(onChange).toHaveBeenLastCalledWith(131);
  });
});
