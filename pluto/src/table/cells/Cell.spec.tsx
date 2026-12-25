// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu } from "@synnaxlabs/lyra/menu";
import { box } from "@synnaxlabs/x";
import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Cell } from "@/table/cells/Cell";

const BOX = box.construct({ x: 5, y: 6 }, { width: 120, height: 36 });

const renderCell = (selected: boolean) => {
  const onSelect = vi.fn();
  const { container } = render(
    <table>
      <tbody>
        <tr>
          <Cell cellKey="a" box={BOX} selected={selected} onSelect={onSelect}>
            Zone 1
          </Cell>
        </tr>
      </tbody>
    </table>,
  );
  return { cell: container.querySelector("td") as HTMLElement, onSelect };
};

describe("Cell", () => {
  it("should take the size of its box", () => {
    const { cell } = renderCell(false);
    expect(cell.style.width).toBe("120px");
    expect(cell.style.height).toBe("36px");
  });

  it("should select on a click and on a context menu", () => {
    const { cell, onSelect } = renderCell(false);
    fireEvent.click(cell);
    fireEvent.contextMenu(cell);
    expect(onSelect.mock.calls.map(([key]) => key)).toEqual(["a", "a"]);
  });

  it.each([true, false])(
    "should tell the context menu if it is selected: %s",
    (selected) => {
      const { cell } = renderCell(selected);
      expect(cell.classList.contains(Menu.CONTEXT_TARGET)).toBe(true);
      expect(cell.classList.contains(Menu.CONTEXT_SELECTED)).toBe(selected);
    },
  );
});
