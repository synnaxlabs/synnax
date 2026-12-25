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
import { act, fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Cell } from "@/table/cells";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { value } from "@/vis/value/aether";

const BOX = box.construct({ x: 5, y: 6 }, { width: 120, height: 36 });

interface RenderProps {
  selected?: boolean;
  droppable?: boolean;
  dragOver?: boolean;
}

const renderCell = async (
  variant: Cell.Variant,
  { selected = false, droppable, dragOver }: RenderProps = {},
) => {
  const Wrapper = await createAsyncSynnaxWrapper({
    client: null,
    additionalRegistry: {
      ...value.REGISTRY,
      ...setpoint.REGISTRY,
      ...button.REGISTRY,
      ...stateIndicator.REGISTRY,
    },
    telemFactories: [],
    renderContext: canvasTest.record(),
  });
  const { Cell: Component, schema } = Cell.resolveSpec(variant);
  const onSelect = vi.fn();
  const { container } = render(
    <Wrapper>
      <table>
        <tbody>
          <tr>
            <Component
              {...schema.parse({ variant })}
              cellKey="a"
              box={BOX}
              selected={selected}
              droppable={droppable}
              dragOver={dragOver}
              editable
              onSelect={onSelect}
              onChange={vi.fn()}
            />
          </tr>
        </tbody>
      </table>
    </Wrapper>,
  );
  await act(async () => {});
  const cell = container.querySelector("td");
  if (cell == null) throw new Error("expected a cell");
  return { cell, onSelect };
};

const VARIANTS = Object.values(Cell.REGISTRY).map(({ key }) => key);

describe.each(VARIANTS)("a %s cell", (variant) => {
  it("should take the size of its box", async () => {
    const { cell } = await renderCell(variant);
    expect(cell.style.width).toBe("120px");
    expect(cell.style.height).toBe("36px");
  });

  it("should select on a click and on a context menu", async () => {
    const { cell, onSelect } = await renderCell(variant);
    fireEvent.click(cell);
    fireEvent.contextMenu(cell);
    expect(onSelect.mock.calls.map(([key]) => key)).toEqual(["a", "a"]);
  });

  it.each([true, false])(
    "should tell the context menu if it is selected: %s",
    async (selected) => {
      const { cell } = await renderCell(variant, { selected });
      expect(cell.classList.contains(Menu.CONTEXT_TARGET)).toBe(true);
      expect(cell.classList.contains(Menu.CONTEXT_SELECTED)).toBe(selected);
    },
  );

  it("should mark a drag that it can take", async () => {
    const { cell } = await renderCell(variant, { droppable: true });
    expect(cell.hasAttribute("data-droppable")).toBe(true);
    expect(cell.hasAttribute("data-drag-over")).toBe(false);
  });

  it("should mark a drag over it", async () => {
    const { cell } = await renderCell(variant, { droppable: true, dragOver: true });
    expect(cell.hasAttribute("data-drag-over")).toBe(true);
  });

  it("should have no drag mark without a drag", async () => {
    const { cell } = await renderCell(variant);
    expect(cell.hasAttribute("data-droppable")).toBe(false);
    expect(cell.hasAttribute("data-drag-over")).toBe(false);
  });
});
