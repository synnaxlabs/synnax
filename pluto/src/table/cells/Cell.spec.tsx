// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu } from "@synnaxlabs/lyra/menu";
import { box, xy } from "@synnaxlabs/x";
import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Cell } from "@/table/cells";

const renderCell = (props: Partial<Cell.CellProps> = {}): HTMLElement => {
  const { container } = render(
    <table>
      <tbody>
        <tr>
          <Cell.Cell
            cellKey="a"
            box={box.construct({ x: 5, y: 6 }, { width: 120, height: 36 })}
            shift={xy.ZERO}
            selected={false}
            onSelect={vi.fn()}
            {...props}
          />
        </tr>
      </tbody>
    </table>,
  );
  const cell = container.querySelector("td");
  if (cell == null) throw new Error("expected a cell");
  return cell;
};

describe("Cell.Cell", () => {
  it("should take the size of its box", () => {
    const { style } = renderCell();
    expect(style.width).toBe("120px");
    expect(style.height).toBe("36px");
  });

  it("should select on a click and on a context menu", () => {
    const onSelect = vi.fn();
    const cell = renderCell({ onSelect });
    fireEvent.click(cell);
    fireEvent.contextMenu(cell);
    expect(onSelect.mock.calls.map(([key]) => key)).toEqual(["a", "a"]);
  });

  it.each([true, false])(
    "should tell the context menu if it is selected: %s",
    (selected) => {
      const { classList } = renderCell({ selected });
      expect(classList.contains(Menu.CONTEXT_TARGET)).toBe(true);
      expect(classList.contains(Menu.CONTEXT_SELECTED)).toBe(selected);
    },
  );
});
