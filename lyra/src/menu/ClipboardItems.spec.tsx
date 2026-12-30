// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Menu } from "@/menu";
import { Shortcut } from "@/shortcut";

const createHandlers = () => ({ cut: vi.fn(), copy: vi.fn(), paste: vi.fn() });

const renderItems = <H extends Menu.ClipboardItemsProps>(handlers: H) => {
  const c = render(
    <Shortcut.Provider bindings={{}} os="Windows">
      <Menu.Menu>
        <Menu.ClipboardItems {...handlers} />
      </Menu.Menu>
    </Shortcut.Provider>,
  );
  return { c, ...handlers };
};

describe("ClipboardItems", () => {
  it("should run the handler that the clicked entry names", () => {
    const { c, cut, copy, paste } = renderItems(createHandlers());
    fireEvent.click(c.getByText("Cut"));
    expect(cut).toHaveBeenCalledOnce();
    expect(copy).not.toHaveBeenCalled();
    fireEvent.click(c.getByText("Copy"));
    expect(copy).toHaveBeenCalledOnce();
    expect(paste).not.toHaveBeenCalled();
    fireEvent.click(c.getByText("Paste"));
    expect(paste).toHaveBeenCalledOnce();
  });

  it("should show the keys of each command", () => {
    const { c } = renderItems(createHandlers());
    const hints = c.getAllByLabelText("shortcut").map((el) => el.textContent);
    expect(hints).toEqual(["CtrlX", "CtrlC", "CtrlV"]);
  });

  it.each([
    ["cut", "Cut"],
    ["copy", "Copy"],
    ["paste", "Paste"],
  ])("should leave out %s with no handler", (key, name) => {
    const { c } = renderItems({ ...createHandlers(), [key]: undefined });
    expect(c.queryByText(name)).toBeNull();
    expect(c.getAllByRole("menuitem")).toHaveLength(2);
  });
});
