// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { location } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import { assert, describe, expect, it, vi } from "vitest";

import { Portal } from "@/portal";
import { createRect } from "@/testutil";
import { Tooltip } from "@/tooltip";

const ANCHOR_RECT = createRect(100, 100, 100, 40);

const MOVED_RECT = createRect(300, 100, 100, 40);

const ZERO_RECT = createRect(0, 0, 0, 0);

const getFrame = (): HTMLElement | null =>
  document.querySelector<HTMLElement>(".lyra-tooltip");

// The left edge that centers the tooltip's real width on x.
const centeredLeft = (tip: HTMLElement, x: number): string =>
  `${Math.round(x - tip.offsetWidth / 2)}px`;

const createAnchor = (rect: DOMRect = ANCHOR_RECT): HTMLElement => {
  const el = document.createElement("div");
  el.getBoundingClientRect = () => rect;
  document.body.appendChild(el);
  return el;
};

describe("Tooltip.Frame", () => {
  it("should render a tooltip above the anchor by default", () => {
    const anchor = createAnchor();
    render(<Tooltip.Frame anchor={anchor}>Tip</Tooltip.Frame>);
    const frame = getFrame();
    assert(frame != null);
    expect(frame.getAttribute("role")).toBe("tooltip");
    expect(frame.textContent).toBe("Tip");
    expect(frame.style.left).toBe(centeredLeft(frame, 150));
    expect(frame.style.top).toBe(`${94 - frame.offsetHeight}px`);
  });

  it("should honor the preferred location", () => {
    const anchor = createAnchor();
    render(
      <Tooltip.Frame anchor={anchor} location={{ x: "center", y: "bottom" }}>
        Tip
      </Tooltip.Frame>,
    );
    const frame = getFrame();
    assert(frame != null);
    expect(frame.style.left).toBe(centeredLeft(frame, 150));
    expect(frame.style.top).toBe("146px");
  });

  describe("prefer", () => {
    const PREFER = [
      { targetCorner: location.BOTTOM_CENTER, dialogCorner: location.TOP_CENTER },
      { targetCorner: location.TOP_CENTER, dialogCorner: location.BOTTOM_CENTER },
    ];
    const renderAt = (top: number): HTMLElement => {
      const anchor = createAnchor(createRect(100, top, 100, 40));
      render(
        <Tooltip.Frame anchor={anchor} prefer={PREFER}>
          <div style={{ height: 120 }}>Tip</div>
        </Tooltip.Frame>,
      );
      const frame = getFrame();
      assert(frame != null);
      return frame;
    };

    it("should open at the first place that fits", () => {
      expect(renderAt(100).style.top).toBe("146px");
    });

    it("should open at the next place when the first has no room", () => {
      const top = window.innerHeight - 60;
      const frame = renderAt(top);
      expect(frame.style.top).toBe(`${top - 6 - frame.offsetHeight}px`);
    });
  });

  it("should apply the id and class name", () => {
    const anchor = createAnchor();
    render(
      <Tooltip.Frame anchor={anchor} id="tip" className="custom">
        Tip
      </Tooltip.Frame>,
    );
    const frame = getFrame();
    expect(frame?.id).toBe("tip");
    expect(frame?.classList).toContain("custom");
  });

  it("should follow the anchor when it moves", () => {
    const anchor = createAnchor();
    const { rerender } = render(<Tooltip.Frame anchor={anchor}>Tip</Tooltip.Frame>);
    anchor.getBoundingClientRect = () => MOVED_RECT;
    rerender(<Tooltip.Frame anchor={anchor}>Tip</Tooltip.Frame>);
    const frame = getFrame();
    assert(frame != null);
    expect(frame.style.left).toBe(centeredLeft(frame, 350));
  });

  it("should keep the tooltip inside the window's right edge", () => {
    const anchor = createAnchor({ ...ANCHOR_RECT, left: 980, right: 1000, x: 980 });
    render(<Tooltip.Frame anchor={anchor}>Tip</Tooltip.Frame>);
    const frame = getFrame() as HTMLElement;
    Object.defineProperty(frame, "offsetWidth", { get: () => 200 });
    window.dispatchEvent(new Event("resize"));
    expect(frame.style.left).toBe(`${window.innerWidth - 200}px`);
  });

  it("should keep its size when the anchor moves it off the right edge", async () => {
    const errors: string[] = [];
    const handleError = (e: ErrorEvent): void => {
      errors.push(e.message);
    };
    window.addEventListener("error", handleError);
    // Wider than the room on either side of the anchor, the tooltip runs past the
    // right edge when centered above it.
    const width = window.innerWidth;
    const anchor = document.createElement("div");
    anchor.style.cssText = "position: fixed; top: 300px; height: 20px";
    anchor.style.left = `${Math.round(width * 0.36)}px`;
    anchor.style.width = `${Math.round(width * 0.6)}px`;
    document.body.appendChild(anchor);
    // A fractional width wraps in any narrower box.
    const tipWidth = Math.floor(width * 0.68) + 0.3;
    render(
      <Tooltip.Frame anchor={anchor} location={{ x: "center", y: "top" }}>
        <span style={{ display: "inline-block", width: `${tipWidth}px` }}>a</span>
        <span style={{ display: "inline-block", width: "20px" }}>b</span>
      </Tooltip.Frame>,
    );
    const frame = getFrame();
    assert(frame != null);
    const { left } = frame.style;
    expect(left).toBe(`${width - frame.offsetWidth}px`);
    const height = frame.offsetHeight;
    anchor.style.left = `${Math.round(width * 0.12)}px`;
    anchor.style.width = `${Math.round(width * 0.48)}px`;
    await expect.poll(() => frame.style.left).not.toBe(left);
    window.removeEventListener("error", handleError);
    anchor.remove();
    expect(errors).toEqual([]);
    expect(frame.offsetHeight).toBe(height);
  });

  it("should wrap a long word with no spaces inside the box", () => {
    const anchor = createAnchor();
    render(<Tooltip.Frame anchor={anchor}>{"pressure_".repeat(40)}</Tooltip.Frame>);
    const frame = getFrame();
    assert(frame != null);
    expect(frame.scrollWidth).toBe(frame.clientWidth);
    anchor.remove();
  });

  it("should report a lost anchor once it leaves the document", () => {
    const anchor = createAnchor();
    const onAnchorLost = vi.fn();
    const { rerender } = render(
      <Tooltip.Frame anchor={anchor} onAnchorLost={onAnchorLost}>
        Tip
      </Tooltip.Frame>,
    );
    expect(onAnchorLost).not.toHaveBeenCalled();
    anchor.remove();
    rerender(
      <Tooltip.Frame anchor={anchor} onAnchorLost={onAnchorLost}>
        Tip
      </Tooltip.Frame>,
    );
    expect(onAnchorLost).toHaveBeenCalled();
  });

  it("should portal into the root element by default", () => {
    const root = document.createElement("div");
    root.id = "root";
    document.body.appendChild(root);
    render(<Tooltip.Frame anchor={createAnchor()}>Tip</Tooltip.Frame>);
    expect(getFrame()?.parentElement).toBe(root);
    root.remove();
  });

  it("should portal into a Portal.Target", () => {
    const target = document.createElement("div");
    document.body.appendChild(target);
    render(
      <Portal.Target element={target}>
        <Tooltip.Frame anchor={createAnchor()}>Tip</Tooltip.Frame>
      </Portal.Target>,
    );
    expect(getFrame()?.parentElement).toBe(target);
    target.remove();
  });

  it("should report a lost anchor when it has no area", () => {
    const anchor = createAnchor(ZERO_RECT);
    const onAnchorLost = vi.fn();
    render(
      <Tooltip.Frame anchor={anchor} onAnchorLost={onAnchorLost}>
        Tip
      </Tooltip.Frame>,
    );
    expect(onAnchorLost).toHaveBeenCalled();
  });
});
