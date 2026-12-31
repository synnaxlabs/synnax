// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import { act, fireEvent, waitFor } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { assert, describe, expect, it, vi } from "vitest";

import { LinePlot } from "@/lineplot";
import { lineplot } from "@/lineplot/aether";
import { Rule } from "@/lineplot/rule";
import { rule } from "@/lineplot/rule/aether";
import { render } from "@/testutil";

const RULE_PATH = [
  "alamos",
  "status",
  "synnax",
  "theming",
  "series",
  "telem",
  "staleness",
  "render",
  "plot",
  "rule",
];

const POINTER = { pointerId: 1, button: 0, isPrimary: true };

const press = async (el: Element, dy: number): Promise<void> => {
  fireEvent.pointerDown(el, { ...POINTER, clientX: 0, clientY: 0 });
  fireEvent.pointerMove(window, { ...POINTER, clientX: 0, clientY: dy });
  // Moves are coalesced and delivered on the next animation frame.
  await act(scheduler.nextFrame);
};

const release = (dy: number): void => {
  fireEvent.pointerUp(window, { ...POINTER, clientX: 0, clientY: dy });
};

const drag = async (el: Element, dy: number): Promise<void> => {
  await press(el, dy);
  release(dy);
};

const tagTop = (container: HTMLElement): string | undefined =>
  container.querySelector<HTMLElement>(".pluto-rule")?.style.top;

const RemountableViewport = (): ReactElement => {
  const [key, setKey] = useState(0);
  return (
    <>
      <button onClick={() => setKey((k) => k + 1)}>remount</button>
      <LinePlot.Viewport key={key} />
    </>
  );
};

// The rule mounts before the viewport, as in a line plot.
const setup = async (
  viewport: ReactElement = <LinePlot.Viewport />,
  props: Partial<Rule.RuleProps> = {},
) => {
  const rendered = render(
    <LinePlot.Frame aetherKey="plot">
      <Rule.Rule aetherKey="rule" position={1} color="#ff0000" {...props} />
      {viewport}
    </LinePlot.Frame>,
    { render: true, registry: lineplot.REGISTRY },
  );
  const leaf = await waitFor(() => {
    const found = rendered.root.findChildAtPath(RULE_PATH);
    assert(found instanceof rule.Rule);
    return found;
  });
  act(() => leaf.setState((p) => ({ ...p, pixelPosition: 10 })));
  await waitFor(() =>
    expect(rendered.container.querySelector(".pluto-rule")).not.toBeNull(),
  );
  return { ...rendered, leaf };
};

describe("Rule", () => {
  it.each([
    [0, "0.00"],
    [1, "1.00"],
    [-725.18868, "-725.19"],
    [0.5, "0.500"],
    [-0.0344738, "-0.0345"],
    [1e-300, `0.${"0".repeat(100)}`],
  ])("should format the position %d as %s", (position, expected) => {
    expect(Rule.formatPosition(position)).toBe(expected);
  });

  it("should render inside the plot viewport", async () => {
    const { container } = await setup();
    expect(
      container.querySelector(".pluto-line-plot__viewport .pluto-rule"),
    ).not.toBeNull();
  });

  it("should move into the viewport when the viewport mounts again", async () => {
    const { container, getByText } = await setup(<RemountableViewport />);
    const old = container.querySelector(".pluto-line-plot__viewport");
    fireEvent.click(getByText("remount"));
    await waitFor(() => {
      const viewport = container.querySelector(".pluto-line-plot__viewport");
      expect(viewport).not.toBe(old);
      expect(viewport?.querySelector(".pluto-rule")).not.toBeNull();
    });
  });

  it("should start each drag from where the worker last drew the rule", async () => {
    const { container, leaf } = await setup(undefined, { onPositionChange: () => {} });
    const handle = container.querySelector(".pluto-rule__drag-handle");
    assert(handle != null);
    await press(handle, 20);
    await waitFor(() => expect(leaf.state.drag).toBe(30));
    expect(tagTop(container)).toBe("calc(30px - 0.5rem)");
    release(20);
    await waitFor(() => expect(leaf.state.drag).toBeNull());
    act(() => leaf.setState((p) => ({ ...p, pixelPosition: 30 })));
    await waitFor(() => expect(tagTop(container)).toBe("calc(30px - 0.5rem)"));
    await press(handle, 5);
    await waitFor(() => expect(leaf.state.drag).toBe(35));
    release(5);
  });

  it("should call onPositionChange once for each worker proposal", async () => {
    const onPositionChange = vi.fn();
    const { container, leaf } = await setup(undefined, { onPositionChange });
    act(() => leaf.setState((p) => ({ ...p, proposal: { key: 1, position: 4 } })));
    await waitFor(() => expect(onPositionChange).toHaveBeenCalledWith(4));
    act(() => leaf.setState((p) => ({ ...p, pixelPosition: 20 })));
    await waitFor(() => expect(tagTop(container)).toBe("calc(20px - 0.5rem)"));
    expect(onPositionChange).toHaveBeenCalledTimes(1);
  });

  it("should not call onPositionChange when the worker moves the rule", async () => {
    const onPositionChange = vi.fn();
    const { container } = await setup(undefined, { onPositionChange });
    expect(tagTop(container)).toBe("calc(10px - 0.5rem)");
    expect(onPositionChange).not.toHaveBeenCalled();
  });

  it("should show the value the worker draws at, when it has one", async () => {
    const { getByText, leaf } = await setup();
    act(() => leaf.setState((p) => ({ ...p, value: 2.5 })));
    await waitFor(() => expect(getByText("2.50")).toBeDefined());
    act(() => leaf.setState((p) => ({ ...p, value: null })));
    await waitFor(() => expect(getByText("1.00")).toBeDefined());
  });

  it("should keep three digits of a position under one", async () => {
    const { getByText } = await setup(<LinePlot.Viewport />, { position: 0.0344738 });
    expect(getByText("0.0345")).toBeDefined();
  });

  it("should show the position again after a commit of no number", async () => {
    const onPositionChange = vi.fn();
    const { getByText } = await setup(undefined, { onPositionChange });
    const text = getByText("1.00");
    fireEvent.dblClick(text);
    text.innerText = "abc";
    fireEvent.keyDown(text, { key: "Enter" });
    expect(onPositionChange).not.toHaveBeenCalled();
    await waitFor(() => expect(text.innerText).toBe("1.00"));
  });

  it("should show the position after a commit that formats to it", async () => {
    const onPositionChange = vi.fn();
    const { getByText } = await setup(undefined, { onPositionChange });
    const text = getByText("1.00");
    fireEvent.dblClick(text);
    text.innerText = "1.001";
    fireEvent.keyDown(text, { key: "Enter" });
    expect(onPositionChange).toHaveBeenCalledWith(1.001);
    await waitFor(() => expect(text.innerText).toBe("1.00"));
  });

  describe("without change handlers", () => {
    it("should show the label, position, and units as plain text", async () => {
      const { getByText } = await setup(undefined, { label: "Limit", units: "psi" });
      for (const text of ["Limit", "1.00", "psi"])
        expect(getByText(text).getAttribute("contenteditable")).toBeNull();
    });

    it("should not move when dragged", async () => {
      const { container, leaf } = await setup();
      const handle = container.querySelector(".pluto-rule__drag-handle");
      assert(handle != null);
      await drag(handle, 20);
      expect(leaf.state.drag).toBeNull();
      expect(leaf.state.pixelPosition).toBe(10);
    });
  });

  it("should show the label as editable with a change handler", async () => {
    const { getByText } = await setup(undefined, {
      label: "Limit",
      onLabelChange: () => {},
    });
    expect(getByText("Limit").getAttribute("contenteditable")).not.toBeNull();
  });
});
