// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu as Base } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Menu } from "@/vis/diagram/menu";
import { BINDINGS } from "@/vis/diagram/testutil";

interface RenderProps extends Partial<Menu.ClipboardItemsProps> {}

const renderItems = ({
  cut = vi.fn(),
  copy = vi.fn(),
  paste = vi.fn(),
  duplicate,
  hasSelection = true,
}: RenderProps = {}) => {
  const c = render(
    <Shortcut.Provider bindings={BINDINGS} os="Windows">
      <Base.Menu>
        <Menu.ClipboardItems
          cut={cut}
          copy={copy}
          paste={paste}
          duplicate={duplicate}
          hasSelection={hasSelection}
        />
      </Base.Menu>
    </Shortcut.Provider>,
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

  it("should show the keys of the cut, copy, and paste commands", () => {
    const { c } = renderItems();
    const [cutHint, copyHint, pasteHint] = c.getAllByLabelText("trigger-indicator");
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

    it("should show the keys of the duplicate command", () => {
      const { c } = renderItems({ duplicate: vi.fn() });
      const hint = c.getAllByLabelText("trigger-indicator")[3];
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
