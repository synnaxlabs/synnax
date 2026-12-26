// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import { act, fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Indicator } from "@/table/indicator";

const createResize = () => ({ show: vi.fn(), commit: vi.fn(), cancel: vi.fn() });

const renderIndicator = (props: Partial<React.ComponentProps<typeof Indicator.Item>>) =>
  render(
    <table>
      <tbody>
        <tr>
          <Indicator.Item
            direction="x"
            index={0}
            itemKey="c0"
            value={80}
            editable
            onResizeStart={() => createResize()}
            onSelect={() => {}}
            {...props}
          />
        </tr>
      </tbody>
    </table>,
  );

describe("Indicator.Item", () => {
  it("renders the resize button when editable", () => {
    const { container } = renderIndicator({ editable: true });
    expect(container.querySelector("button")).not.toBeNull();
  });

  it("omits the resize button when not editable", () => {
    const { container } = renderIndicator({ editable: false });
    expect(container.querySelector("button")).toBeNull();
  });

  it("forwards click and context menu to onSelect with the event", () => {
    const onSelect = vi.fn();
    const { container } = renderIndicator({ editable: false, onSelect });
    const td = container.querySelector("td.pluto-table__resizer");
    fireEvent.click(td!);
    fireEvent.contextMenu(td!);
    expect(onSelect).toHaveBeenCalledTimes(2);
    expect(onSelect).toHaveBeenNthCalledWith(
      1,
      0,
      expect.objectContaining({ type: "click" }),
    );
    expect(onSelect).toHaveBeenNthCalledWith(
      2,
      0,
      expect.objectContaining({ type: "contextmenu" }),
    );
  });
});

describe("Indicator.Item resize", () => {
  const at = (x: number) => ({ pointerId: 1, button: 0, isPrimary: true, clientX: x });

  const drag = async () => {
    const resize = createResize();
    const onResizeStart = vi.fn(() => resize);
    const { getByLabelText } = renderIndicator({ editable: true, onResizeStart });
    fireEvent.pointerDown(getByLabelText("Resize column A"), at(100));
    fireEvent.pointerMove(window, at(130));
    // Moves are coalesced and delivered on the next animation frame.
    await act(scheduler.nextFrame);
    return { onResizeStart, resize };
  };

  it("starts with the key of its row or column and commits the distance shown", async () => {
    const { onResizeStart, resize } = await drag();
    expect(resize.commit).not.toHaveBeenCalled();
    fireEvent.pointerUp(window, at(130));
    expect(onResizeStart).toHaveBeenCalledExactlyOnceWith("c0");
    expect(resize.show).toHaveBeenLastCalledWith(30);
    expect(resize.commit).toHaveBeenCalledTimes(1);
    expect(resize.cancel).not.toHaveBeenCalled();
  });

  it("cancels on Escape", async () => {
    const { resize } = await drag();
    fireEvent.keyDown(window, { key: "Escape" });
    fireEvent.pointerUp(window, at(130));
    expect(resize.cancel).toHaveBeenCalledTimes(1);
    expect(resize.commit).not.toHaveBeenCalled();
  });
});

describe("Indicator.getCellColumn", () => {
  it.each([
    [0, "A"],
    [25, "Z"],
    [26, "AA"],
    [27, "AB"],
    [51, "AZ"],
    [52, "BA"],
    [701, "ZZ"],
    [702, "AAA"],
  ])("labels index %i as %s", (index, label) => {
    expect(Indicator.getCellColumn(index)).toEqual(label);
  });

  it("renders the label on a column indicator past the alphabet", () => {
    const { container } = renderIndicator({ index: 26 });
    expect(container.textContent).toContain("AA");
  });
});

describe("Indicator.Columns", () => {
  const renderColumns = (selected: string[]) =>
    render(
      <table>
        <tbody>
          <Indicator.Columns
            columns={[
              { key: "c0", size: 80 },
              { key: "c1", size: 80 },
            ]}
            rows={[{ key: "r1", size: 36, cells: ["c", "d"] }]}
            selected={selected}
            editable
            onSelect={() => {}}
            onSelectAll={() => {}}
            onResizeStart={() => createResize()}
          />
        </tbody>
      </table>,
    );
  const selectAllSelected = (container: HTMLElement) =>
    container
      .querySelector("td.pluto-table__select-all")
      ?.classList.contains("lyra--selected");

  it("marks select-all when every cell is selected", () => {
    const { container } = renderColumns(["c", "d"]);
    expect(selectAllSelected(container)).toBe(true);
  });

  it("does not mark select-all for keys of cells the table no longer holds", () => {
    const { container } = renderColumns(["a", "b"]);
    expect(selectAllSelected(container)).toBe(false);
  });

  it("does not mark select-all when a stale key fills the count", () => {
    const { container } = renderColumns(["a", "d"]);
    expect(selectAllSelected(container)).toBe(false);
  });
});
