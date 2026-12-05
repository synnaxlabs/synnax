// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, TimeSpan } from "@synnaxlabs/x";
import { act, fireEvent, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Switch } from "@/schematic/node/general/switch/Primitive";

const getRoot = (container: HTMLElement): HTMLElement => {
  const el = container.firstElementChild;
  if (el == null) throw new Error("expected a switch element");
  return el as HTMLElement;
};

const getInput = (container: HTMLElement): HTMLInputElement => {
  const el = container.querySelector<HTMLInputElement>("input");
  if (el == null) throw new Error("expected a switch input");
  return el;
};

describe("switch symbol", () => {
  describe("color", () => {
    // The track and knob are painted from the display var in switch.css; jsdom cannot
    // compute it, so we assert the marker classes and the source var.
    it("should carry the symbol-colored + colored classes and set the source color", () => {
      const { container } = render(<Switch strokeColor="#ff0000" />);
      const root = getRoot(container);
      const cls = root.getAttribute("class") ?? "";
      expect(cls).toContain("lyra-symbol-colored");
      expect(cls).toContain("pluto-switch-symbol--colored");
      expect(root.style.getPropertyValue("--pluto-symbol-color")).toBe("255, 0, 0, 1");
    });

    it("should carry the alpha channel so a translucent color stays translucent", () => {
      const { container } = render(<Switch strokeColor={[255, 0, 0, 51]} />);
      expect(getRoot(container).style.getPropertyValue("--pluto-symbol-color")).toBe(
        "255, 0, 0, 0.2",
      );
    });

    // An unset color must leave the switch on the input theme it draws itself from.
    it("should pass a fully transparent color through as a choice", () => {
      const { container } = render(<Switch strokeColor={color.TRANSPARENT} />);
      const root = getRoot(container);
      expect(root.getAttribute("class") ?? "").toContain("lyra-symbol-colored");
      expect(root.style.getPropertyValue("--pluto-symbol-color")).toBe("0, 0, 0, 0");
    });

    it("should stay uncolored when no color is given", () => {
      const { container } = render(<Switch />);
      expect(getRoot(container).getAttribute("class")).not.toContain(
        "pluto-switch-symbol--colored",
      );
    });

    // The stale color reaches the primitive as an ordinary color, so both states color.
    it("should color an enabled switch the same way as a disabled one", () => {
      const { container } = render(<Switch strokeColor="#ff0000" enabled />);
      const root = getRoot(container);
      expect(root.getAttribute("class")).toContain("pluto-switch-symbol--colored");
      expect(root.style.getPropertyValue("--pluto-symbol-color")).toBe("255, 0, 0, 1");
    });
  });

  describe("scale", () => {
    // The dimensions are computed from the scale var in Switch.css; jsdom cannot
    // compute them, so we assert the source var.
    it("should set the scale var from the scale prop", () => {
      const { container } = render(<Switch scale={3} />);
      expect(getRoot(container).style.getPropertyValue("--pluto-switch-scale")).toBe(
        "3",
      );
    });

    it("should default the scale var to 1", () => {
      const { container } = render(<Switch />);
      expect(getRoot(container).style.getPropertyValue("--pluto-switch-scale")).toBe(
        "1",
      );
    });

    // A zero or negative scale would size the switch to nothing.
    it.each([0, -2, NaN])("should render a scale of %s at 1", (scale) => {
      const { container } = render(<Switch scale={scale} />);
      expect(getRoot(container).style.getPropertyValue("--pluto-switch-scale")).toBe(
        "1",
      );
    });
  });

  describe("disabled", () => {
    it("should keep the switch mounted while disabled", () => {
      const { container } = render(<Switch disabled />);
      expect(getInput(container).disabled).toBe(true);
      expect(container.querySelector(".lyra-input__switch-indicator")).not.toBeNull();
    });
  });

  describe("orientation", () => {
    // The box swap and rotation live in switch.css; jsdom cannot compute them, so we
    // assert the direction class that keys them.
    it("should carry the direction class for the orientation prop", () => {
      const { container } = render(<Switch orientation="bottom" />);
      expect(getRoot(container).getAttribute("class")).toContain("lyra--direction-y");
    });

    it("should default to the x direction", () => {
      const { container } = render(<Switch />);
      expect(getRoot(container).getAttribute("class")).toContain("lyra--direction-x");
    });
  });

  describe("enabled", () => {
    it("should reflect the enabled state on the input", () => {
      const { container } = render(<Switch enabled />);
      expect(getInput(container).checked).toBe(true);
    });

    it("should default to off", () => {
      const { container } = render(<Switch />);
      expect(getInput(container).checked).toBe(false);
    });

    it("should call onClick when clicked", () => {
      const onClick = vi.fn();
      const { container } = render(<Switch onClick={onClick} />);
      fireEvent.click(getInput(container));
      expect(onClick).toHaveBeenCalledOnce();
    });
  });

  describe("click delay", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });

    afterEach(() => {
      vi.useRealTimers();
    });

    it("should call onClick once a press on the input is held for the delay", () => {
      const onClick = vi.fn();
      const { container } = render(
        <Switch onClick={onClick} onClickDelay={TimeSpan.milliseconds(500)} />,
      );
      const input = getInput(container);
      fireEvent.mouseDown(input);
      act(() => {
        vi.advanceTimersByTime(499);
      });
      expect(onClick).not.toHaveBeenCalled();
      act(() => {
        vi.advanceTimersByTime(1);
      });
      expect(onClick).toHaveBeenCalledOnce();
    });

    it("should not call onClick when the press ends before the delay", () => {
      const onClick = vi.fn();
      const { container } = render(
        <Switch onClick={onClick} onClickDelay={TimeSpan.milliseconds(500)} />,
      );
      const input = getInput(container);
      fireEvent.mouseDown(input);
      fireEvent.mouseUp(input);
      fireEvent.click(input);
      act(() => {
        vi.advanceTimersByTime(500);
      });
      expect(onClick).not.toHaveBeenCalled();
    });
  });
});
