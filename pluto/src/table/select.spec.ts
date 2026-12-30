// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";
import { act, renderHook } from "@testing-library/react";
import type { KeyboardEvent } from "react";
import { describe, expect, it, vi } from "vitest";

import { Merge } from "@/table/merge";
import { useSelect } from "@/table/select";

const COLUMNS = [{ size: 60 }, { size: 60 }];
const FROZEN = { count: xy.ZERO, size: xy.ZERO };

const rowsOf = (keys: number[]) =>
  keys.map((y) => ({ key: `${y}`, size: 40, cells: [`A${y}`, `B${y}`] }));

const press = (key: string): KeyboardEvent =>
  ({
    key,
    nativeEvent: new KeyboardEvent("keydown", { key }),
    target: document.createElement("td"),
    preventDefault: vi.fn(),
  }) as unknown as KeyboardEvent;

describe("useSelect", () => {
  it("should select all of the merged cell that takes the place of a deleted row", () => {
    const onChange = vi.fn();
    const merges = Merge.construct([
      ["A2", "B2"].map((key, x) => ({ key, x, mark: "f", isEmpty: x > 0 })),
    ]);
    const { result, rerender } = renderHook(
      ({ rows, selected }) =>
        useSelect({
          rows,
          merges,
          columns: COLUMNS,
          inset: 0,
          frozen: FROZEN,
          selected,
          editable: true,
          ref: { current: null },
          onChange,
        }),
      { initialProps: { rows: rowsOf([1, 2, 3]), selected: ["A1", "B1"] } },
    );
    rerender({ rows: rowsOf([2, 3]), selected: [] });
    act(() => result.current.onKeyDownCapture(press("ArrowDown")));
    expect(onChange).toHaveBeenLastCalledWith(["A2", "B2"]);
  });
});
