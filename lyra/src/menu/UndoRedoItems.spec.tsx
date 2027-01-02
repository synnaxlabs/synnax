// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Menu } from "@/menu";
import { Shortcut } from "@/shortcut";

interface RenderProps extends Partial<Menu.UndoRedoItemsProps> {}

const renderItems = ({
  undo = vi.fn(),
  redo = vi.fn(),
  canUndo = true,
  canRedo = true,
}: RenderProps = {}) => {
  const c = render(
    <Shortcut.Provider bindings={{}} os="Windows">
      <Menu.Menu>
        <Menu.UndoRedoItems
          undo={undo}
          redo={redo}
          canUndo={canUndo}
          canRedo={canRedo}
        />
      </Menu.Menu>
    </Shortcut.Provider>,
  );
  return { c, undo, redo };
};

describe("UndoRedoItems", () => {
  it("should run the handler the clicked entry names", () => {
    const { c, undo, redo } = renderItems();
    fireEvent.click(c.getByText("Undo"));
    expect(undo).toHaveBeenCalledTimes(1);
    expect(redo).not.toHaveBeenCalled();
    fireEvent.click(c.getByText("Redo"));
    expect(redo).toHaveBeenCalledTimes(1);
  });

  it("should show the keys of the undo and redo commands", () => {
    const { c } = renderItems();
    const hints = c.getAllByLabelText("shortcut");
    expect(mustAt(hints, 0).textContent).toBe("CtrlZ");
    expect(mustAt(hints, 1).textContent).toBe("CtrlShiftZ");
  });

  it("should not run undo when its key is pressed", () => {
    const { undo } = renderItems();
    fireEvent.keyDown(document.body, { key: "z", code: "KeyZ", ctrlKey: true });
    expect(undo).not.toHaveBeenCalled();
  });

  it("should disable an entry whose direction has no history", () => {
    const { c, undo } = renderItems({ canUndo: false });
    const item = c.getByText("Undo").closest("button");
    expect(item?.getAttribute("aria-disabled")).toBe("true");
    fireEvent.click(c.getByText("Undo"));
    expect(undo).not.toHaveBeenCalled();
  });
});
