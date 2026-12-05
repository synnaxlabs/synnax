// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu as Base } from "@synnaxlabs/lyra/menu";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Diagram } from "@/vis/diagram";
import { Menu } from "@/vis/diagram/menu";

interface RenderProps extends Partial<Menu.ClipboardItemsProps> {}

const renderItems = ({
  cut = vi.fn(),
  copy = vi.fn(),
  paste = vi.fn(),
  duplicate,
  hasSelection = true,
}: RenderProps = {}) => {
  const c = render(
    <Base.Menu>
      <Menu.ClipboardItems
        cut={cut}
        copy={copy}
        paste={paste}
        duplicate={duplicate}
        hasSelection={hasSelection}
      />
    </Base.Menu>,
  );
  return { c, cut, copy, paste, duplicate };
};

describe("Menu.ClipboardItems", () => {
  it("should run the handler the clicked entry names", () => {
    const { c, cut, copy, paste } = renderItems();
    fireEvent.click(c.getByText("Cut"));
    expect(cut).toHaveBeenCalledTimes(1);
    expect(copy).not.toHaveBeenCalled();
    fireEvent.click(c.getByText("Copy"));
    expect(copy).toHaveBeenCalledTimes(1);
    fireEvent.click(c.getByText("Paste"));
    expect(paste).toHaveBeenCalledTimes(1);
  });

  it("should advertise the shortcuts its host binds", () => {
    const { c } = renderItems();
    // The entries never bind the shortcut themselves, so a hint that drifted from
    // Triggers.CUT / COPY / PASTE would advertise keys that do nothing. Modifiers
    // render as icons, so the cap count is what ties the hint back to the constant.
    const [cutHint, copyHint, pasteHint] = c.getAllByLabelText("trigger-indicator");
    const caps = (el: HTMLElement): number =>
      el.querySelectorAll(".lyra-text--keyboard").length;
    expect(caps(cutHint)).toBe(Triggers.CUT.length);
    expect(caps(copyHint)).toBe(Triggers.COPY.length);
    expect(caps(pasteHint)).toBe(Triggers.PASTE.length);
    expect(cutHint.textContent).toContain("X");
    expect(copyHint.textContent).toContain("C");
    expect(pasteHint.textContent).toContain("V");
  });

  it("should disable cut and copy without a selection", () => {
    const { c, cut, copy, paste } = renderItems({ hasSelection: false });
    const disabled = (label: string): string | null =>
      c.getByText(label).closest("button")?.getAttribute("aria-disabled") ?? null;
    expect(disabled("Cut")).toBe("true");
    expect(disabled("Copy")).toBe("true");
    fireEvent.click(c.getByText("Cut"));
    fireEvent.click(c.getByText("Copy"));
    expect(cut).not.toHaveBeenCalled();
    expect(copy).not.toHaveBeenCalled();
    fireEvent.click(c.getByText("Paste"));
    expect(paste).toHaveBeenCalledTimes(1);
  });

  describe("duplicate", () => {
    it("should show Duplicate after Paste and run its handler", () => {
      const { c, duplicate } = renderItems({ duplicate: vi.fn() });
      const paste = c.getByText("Paste").closest("button");
      const item = c.getByText("Duplicate").closest("button");
      expect(paste?.nextElementSibling).toBe(item);
      fireEvent.click(c.getByText("Duplicate"));
      expect(duplicate).toHaveBeenCalledOnce();
    });

    it("should advertise the duplicate shortcut", () => {
      const { c } = renderItems({ duplicate: vi.fn() });
      const hint = c.getAllByLabelText("trigger-indicator")[3];
      expect(hint.querySelectorAll(".lyra-text--keyboard")).toHaveLength(
        Diagram.DUPLICATE_TRIGGER.length,
      );
      expect(hint.textContent).toContain("D");
    });

    it("should disable Duplicate without a selection", () => {
      const { c, duplicate } = renderItems({
        duplicate: vi.fn(),
        hasSelection: false,
      });
      fireEvent.click(c.getByText("Duplicate"));
      expect(duplicate).not.toHaveBeenCalled();
    });

    it("should leave out Duplicate without a handler", () => {
      const { c } = renderItems();
      expect(c.queryByText("Duplicate")).toBeNull();
    });
  });
});
