// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render } from "@testing-library/react";
import type { ReactElement, ReactNode } from "react";
import { afterEach, assert, beforeEach, describe, expect, it, vi } from "vitest";

import { Shortcut } from "@/shortcut";
import { createRect } from "@/testutil";
import { Tooltip } from "@/tooltip";

const DELAY = TimeSpan.milliseconds(100);
const SKIP_DELAY = TimeSpan.milliseconds(300);

const BUTTON_RECT = createRect(100, 100, 100, 40);

const ZERO_RECT = createRect(0, 0, 0, 0);

const getTooltip = (): HTMLElement | null =>
  document.querySelector<HTMLElement>(".lyra-tooltip");

const mockRect = (el: HTMLElement, rect: DOMRect = BUTTON_RECT): void => {
  el.getBoundingClientRect = () => (el.isConnected ? rect : ZERO_RECT);
};

// The left edge that centers the tooltip's real width on x.
const centeredLeft = (tip: HTMLElement, x: number): string =>
  `${Math.round(x - tip.offsetWidth / 2)}px`;

const Wrapper = ({ children }: { children: ReactNode }): ReactElement => (
  <Shortcut.Provider>
    <Tooltip.Config delay={DELAY} skipDelay={SKIP_DELAY}>
      {children}
    </Tooltip.Config>
  </Shortcut.Provider>
);

const hover = (el: HTMLElement): void => {
  fireEvent.pointerOver(el, { pointerType: "mouse" });
};

const unhover = (el: HTMLElement): void => {
  fireEvent.pointerOut(el, { pointerType: "mouse" });
};

const advance = (span: TimeSpan): void => {
  act(() => {
    vi.advanceTimersByTime(span.milliseconds);
  });
};

const PAST_DELAY = TimeSpan.milliseconds(DELAY.milliseconds + 10);
const PAST_CLOSE = TimeSpan.milliseconds(200);

describe("Tooltip.Dialog", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  const mountButton = (key: string = "a") => {
    const res = render(
      <Tooltip.Dialog>
        Tip content
        <button key={key}>Target</button>
      </Tooltip.Dialog>,
      { wrapper: Wrapper },
    );
    const btn = res.getByText("Target");
    mockRect(btn);
    return { ...res, btn };
  };

  describe("opening", () => {
    it("should show the tooltip above the trigger after the delay", () => {
      const { btn } = mountButton();
      hover(btn);
      expect(getTooltip()).toBeNull();
      advance(PAST_DELAY);
      const tooltip = getTooltip();
      expect(tooltip).not.toBeNull();
      assert(tooltip != null);
      expect(tooltip.style.left).toBe(centeredLeft(tooltip, 150));
      expect(tooltip.style.top).toBe(`${94 - tooltip.offsetHeight}px`);
      expect(tooltip?.textContent).toBe("Tip content");
    });

    it("should not show the tooltip when the cursor leaves before the delay", () => {
      const { btn } = mountButton();
      hover(btn);
      advance(TimeSpan.milliseconds(50));
      unhover(btn);
      advance(PAST_DELAY);
      expect(getTooltip()).toBeNull();
    });

    it("should never open for touch pointers", () => {
      const { btn } = mountButton();
      fireEvent.pointerOver(btn, { pointerType: "touch" });
      advance(PAST_DELAY);
      expect(getTooltip()).toBeNull();
    });

    it("should not open when hide is set", () => {
      const res = render(
        <Tooltip.Dialog hide>
          Tip content
          <button>Target</button>
        </Tooltip.Dialog>,
        { wrapper: Wrapper },
      );
      const btn = res.getByText("Target");
      mockRect(btn);
      hover(btn);
      advance(PAST_DELAY);
      expect(getTooltip()).toBeNull();
    });

    describe("hide function", () => {
      const mountWithHide = (hide: (anchor: HTMLElement) => boolean) => {
        const res = render(
          <Tooltip.Dialog hide={hide}>
            Tip content
            <button>Target</button>
          </Tooltip.Dialog>,
          { wrapper: Wrapper },
        );
        const btn = res.getByText("Target");
        mockRect(btn);
        return btn;
      };

      it("should ask the function with the anchor on each hover", () => {
        const hide = vi.fn(() => true);
        const btn = mountWithHide(hide);
        hover(btn);
        advance(PAST_DELAY);
        expect(getTooltip()).toBeNull();
        expect(hide).toHaveBeenCalledWith(btn);
      });

      it("should open when the function returns false", () => {
        const btn = mountWithHide(() => false);
        hover(btn);
        advance(PAST_DELAY);
        expect(getTooltip()?.textContent).toBe("Tip content");
      });
    });
  });

  describe("closing", () => {
    it("should close after the cursor leaves the trigger", () => {
      const { btn } = mountButton();
      hover(btn);
      advance(PAST_DELAY);
      expect(getTooltip()).not.toBeNull();
      unhover(btn);
      advance(PAST_CLOSE);
      expect(getTooltip()).toBeNull();
    });

    it("should close when the cursor leaves before the open renders", () => {
      const { btn } = mountButton();
      hover(btn);
      act(() => {
        vi.advanceTimersByTime(PAST_DELAY.milliseconds);
        unhover(btn);
      });
      advance(PAST_CLOSE);
      expect(getTooltip()).toBeNull();
    });

    it("should close immediately on pointer down", () => {
      const { btn } = mountButton();
      hover(btn);
      advance(PAST_DELAY);
      fireEvent.pointerDown(btn, { pointerType: "mouse" });
      expect(getTooltip()).toBeNull();
    });

    it("should close on Escape", () => {
      const { btn, container } = mountButton();
      hover(btn);
      advance(PAST_DELAY);
      expect(getTooltip()).not.toBeNull();
      fireEvent.keyDown(container, { key: "Escape", code: "Escape" });
      expect(getTooltip()).toBeNull();
    });

    it("should close on an Escape that the cancel command also takes", () => {
      const onCancel = vi.fn();
      const Cancel = (): null => {
        Shortcut.useCommand(Shortcut.CANCEL_COMMAND, onCancel);
        return null;
      };
      const res = render(
        <>
          <Cancel />
          <Tooltip.Dialog>
            Tip content
            <button>Target</button>
          </Tooltip.Dialog>
        </>,
        { wrapper: Wrapper },
      );
      const btn = res.getByText("Target");
      mockRect(btn);
      hover(btn);
      advance(PAST_DELAY);
      expect(getTooltip()).not.toBeNull();
      fireEvent.keyDown(btn, { key: "Escape", code: "Escape" });
      expect(onCancel).toHaveBeenCalledOnce();
      expect(getTooltip()).toBeNull();
    });

    it("should close when an ancestor of the trigger scrolls", () => {
      const { btn } = mountButton();
      hover(btn);
      advance(PAST_DELAY);
      expect(getTooltip()).not.toBeNull();
      fireEvent.scroll(document);
      expect(getTooltip()).toBeNull();
    });

    it("should close when hide becomes true while open", () => {
      const { btn, rerender } = mountButton();
      hover(btn);
      advance(PAST_DELAY);
      expect(getTooltip()).not.toBeNull();
      rerender(
        <Tooltip.Dialog hide>
          Tip content
          <button key="a">Target</button>
        </Tooltip.Dialog>,
      );
      expect(getTooltip()).toBeNull();
    });
  });

  describe("warm window", () => {
    it("should reopen instantly within the skip delay after a close", () => {
      const { btn } = mountButton();
      hover(btn);
      advance(PAST_DELAY);
      unhover(btn);
      advance(PAST_CLOSE);
      expect(getTooltip()).toBeNull();
      hover(btn);
      expect(getTooltip()).not.toBeNull();
    });

    it("should wait for the full delay once the warm window expires", () => {
      const { btn } = mountButton();
      hover(btn);
      advance(PAST_DELAY);
      unhover(btn);
      advance(PAST_CLOSE);
      advance(SKIP_DELAY);
      hover(btn);
      expect(getTooltip()).toBeNull();
      advance(PAST_DELAY);
      expect(getTooltip()).not.toBeNull();
    });
  });

  describe("anchor replacement", () => {
    it("should never render at the screen corner when the trigger is replaced", () => {
      const { btn, rerender } = mountButton("a");
      hover(btn);
      rerender(
        <Tooltip.Dialog>
          Tip content
          <button key="b">Target</button>
        </Tooltip.Dialog>,
      );
      expect(btn.isConnected).toBe(false);
      advance(PAST_DELAY);
      expect(getTooltip()).toBeNull();
    });
  });

  describe("singleton", () => {
    it("should close an open tooltip when another opens", () => {
      const res = render(
        <>
          <Tooltip.Dialog>
            Tip A<button>A</button>
          </Tooltip.Dialog>
          <Tooltip.Dialog>
            Tip B<button>B</button>
          </Tooltip.Dialog>
        </>,
        { wrapper: Wrapper },
      );
      const a = res.getByText("A");
      const b = res.getByText("B");
      mockRect(a);
      mockRect(b);
      hover(a);
      advance(PAST_DELAY);
      expect(getTooltip()?.textContent).toBe("Tip A");
      hover(b);
      advance(PAST_DELAY);
      const tooltips = document.querySelectorAll(".lyra-tooltip");
      expect(tooltips).toHaveLength(1);
      expect(mustAt(tooltips, 0).textContent).toBe("Tip B");
    });
  });

  describe("open", () => {
    const Opened = ({ open }: { open: boolean }): ReactElement => (
      <Tooltip.Dialog open={open}>
        Keyed tip
        <button>Keyed</button>
      </Tooltip.Dialog>
    );

    it("should open at once while open is true and close when it turns false", () => {
      const res = render(<Opened open={false} />, { wrapper: Wrapper });
      mockRect(res.getByText("Keyed"));
      expect(getTooltip()).toBeNull();
      res.rerender(<Opened open />);
      expect(getTooltip()?.textContent).toBe("Keyed tip");
      res.rerender(<Opened open={false} />);
      expect(getTooltip()).toBeNull();
    });

    it("should close a hovered tooltip, so only one shows", () => {
      const res = render(
        <>
          <Tooltip.Dialog>
            Hover tip<button>Hovered</button>
          </Tooltip.Dialog>
          <Opened open={false} />
        </>,
        { wrapper: Wrapper },
      );
      const hovered = res.getByText("Hovered");
      mockRect(hovered);
      mockRect(res.getByText("Keyed"));
      hover(hovered);
      advance(PAST_DELAY);
      expect(getTooltip()?.textContent).toBe("Hover tip");
      res.rerender(
        <>
          <Tooltip.Dialog>
            Hover tip<button>Hovered</button>
          </Tooltip.Dialog>
          <Opened open />
        </>,
      );
      const tooltips = document.querySelectorAll(".lyra-tooltip");
      expect(tooltips).toHaveLength(1);
      expect(tooltips[0].textContent).toBe("Keyed tip");
    });

    it("should stay open when the pointer leaves the anchor", () => {
      const res = render(<Opened open={false} />, { wrapper: Wrapper });
      const keyed = res.getByText("Keyed");
      mockRect(keyed);
      res.rerender(<Opened open />);
      hover(keyed);
      unhover(keyed);
      advance(PAST_CLOSE);
      expect(getTooltip()?.textContent).toBe("Keyed tip");
    });

    it("should open again after a hovered tooltip that took its place closes", async () => {
      const Both = ({ open }: { open: boolean }): ReactElement => (
        <>
          <Tooltip.Dialog>
            Hover tip<button>Hovered</button>
          </Tooltip.Dialog>
          <Opened open={open} />
        </>
      );
      const res = render(<Both open={false} />, { wrapper: Wrapper });
      const hovered = res.getByText("Hovered");
      mockRect(hovered);
      mockRect(res.getByText("Keyed"));
      res.rerender(<Both open />);
      expect(getTooltip()?.textContent).toBe("Keyed tip");
      hover(hovered);
      advance(PAST_DELAY);
      const tips = (): string[] =>
        Array.from(document.querySelectorAll(".lyra-tooltip")).map(
          (el) => el.textContent ?? "",
        );
      expect(tips()).toEqual(["Hover tip"]);
      await act(async () => unhover(hovered));
      advance(PAST_CLOSE);
      expect(tips()).toEqual(["Keyed tip"]);
    });

    it("should stay closed after a hovered tooltip closes once open turns false", async () => {
      const Both = ({ open }: { open: boolean }): ReactElement => (
        <>
          <Tooltip.Dialog>
            Hover tip<button>Hovered</button>
          </Tooltip.Dialog>
          <Opened open={open} />
        </>
      );
      const res = render(<Both open={false} />, { wrapper: Wrapper });
      const hovered = res.getByText("Hovered");
      mockRect(hovered);
      mockRect(res.getByText("Keyed"));
      res.rerender(<Both open />);
      hover(hovered);
      advance(PAST_DELAY);
      res.rerender(<Both open={false} />);
      await act(async () => unhover(hovered));
      advance(PAST_CLOSE);
      expect(getTooltip()).toBeNull();
    });

    it("should not open again once it unmounts", async () => {
      const Both = ({
        open,
        keyed,
      }: {
        open: boolean;
        keyed: boolean;
      }): ReactElement => (
        <>
          <Tooltip.Dialog>
            Hover tip<button>Hovered</button>
          </Tooltip.Dialog>
          {keyed && <Opened open={open} />}
        </>
      );
      const res = render(<Both open={false} keyed />, { wrapper: Wrapper });
      const hovered = res.getByText("Hovered");
      mockRect(hovered);
      mockRect(res.getByText("Keyed"));
      res.rerender(<Both open keyed />);
      hover(hovered);
      advance(PAST_DELAY);
      res.rerender(<Both open keyed={false} />);
      await act(async () => unhover(hovered));
      advance(PAST_CLOSE);
      expect(getTooltip()).toBeNull();
      hover(hovered);
      advance(PAST_DELAY);
      expect(getTooltip()?.textContent).toBe("Hover tip");
    });

    it("should follow a scroll that keeps the anchor in view", () => {
      const res = render(<Opened open={false} />, { wrapper: Wrapper });
      const keyed = res.getByText("Keyed");
      mockRect(keyed);
      res.rerender(<Opened open />);
      const before = getTooltip()?.style.top;
      mockRect(keyed, createRect(100, 300, 100, 40));
      fireEvent.scroll(document);
      const tip = getTooltip();
      assert(tip != null);
      expect(tip.style.top).not.toBe(before);
    });

    it("should close when a scroll moves the anchor out of view", () => {
      const res = render(<Opened open={false} />, { wrapper: Wrapper });
      const keyed = res.getByText("Keyed");
      mockRect(keyed);
      res.rerender(<Opened open />);
      mockRect(keyed, createRect(100, -200, 100, 40));
      fireEvent.scroll(document);
      expect(getTooltip()).toBeNull();
    });

    it("should stay closed while hide is set", () => {
      const res = render(
        <Tooltip.Dialog open hide>
          Keyed tip
          <button>Keyed</button>
        </Tooltip.Dialog>,
        { wrapper: Wrapper },
      );
      mockRect(res.getByText("Keyed"));
      expect(getTooltip()).toBeNull();
    });

    it("should keep the anchor's own ref", () => {
      const ref = vi.fn();
      const res = render(
        <Tooltip.Dialog open={false}>
          Keyed tip
          <button ref={ref}>Keyed</button>
        </Tooltip.Dialog>,
        { wrapper: Wrapper },
      );
      expect(ref).toHaveBeenCalledWith(res.getByText("Keyed"));
    });
  });

  describe("accessibility", () => {
    it("should describe the trigger with the tooltip while open", () => {
      const { btn } = mountButton();
      expect(btn.getAttribute("aria-describedby")).toBeNull();
      hover(btn);
      advance(PAST_DELAY);
      const tooltip = getTooltip();
      expect(tooltip?.getAttribute("role")).toBe("tooltip");
      expect(btn.getAttribute("aria-describedby")).toBe(tooltip?.id);
      unhover(btn);
      advance(PAST_CLOSE);
      expect(btn.getAttribute("aria-describedby")).toBeNull();
    });

    it("should keep the trigger's own description while open", () => {
      const res = render(
        <Tooltip.Dialog>
          Tip content
          <button aria-describedby="help">Target</button>
        </Tooltip.Dialog>,
        { wrapper: Wrapper },
      );
      const btn = res.getByText("Target");
      mockRect(btn);
      hover(btn);
      advance(PAST_DELAY);
      const tooltip = getTooltip();
      assert(tooltip != null);
      expect(btn.getAttribute("aria-describedby")).toBe(`help ${tooltip.id}`);
      unhover(btn);
      advance(PAST_CLOSE);
      expect(btn.getAttribute("aria-describedby")).toBe("help");
    });

    it("should open instantly on keyboard focus and close on blur", () => {
      const { btn } = mountButton();
      act(() => btn.focus());
      expect(btn.matches(":focus-visible")).toBe(true);
      expect(getTooltip()).not.toBeNull();
      act(() => btn.blur());
      expect(getTooltip()).toBeNull();
    });

    it("should wait the delay on hover while a focused tooltip is open", () => {
      const c = render(
        <>
          <Tooltip.Dialog>
            Focus tip
            <button>Focused</button>
          </Tooltip.Dialog>
          <Tooltip.Dialog>
            Hover tip
            <button>Hovered</button>
          </Tooltip.Dialog>
        </>,
        { wrapper: Wrapper },
      );
      const focused = c.getByText("Focused");
      const hovered = c.getByText("Hovered");
      mockRect(focused);
      mockRect(hovered);
      act(() => focused.focus());
      hover(hovered);
      expect(getTooltip()?.textContent).toBe("Focus tip");
      advance(PAST_DELAY);
      expect(getTooltip()?.textContent).toBe("Hover tip");
    });
  });
});
