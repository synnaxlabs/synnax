// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Table as PTable } from "@synnaxlabs/pluto";
import { act, renderHook } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { Provider } from "react-redux";
import { describe, expect, it } from "vitest";

import { Table } from "@/session/table";
import { createSliceStore, inWindow } from "@/session/window/testutil";

const KEY = "table-1";

const customState: Table.State = {
  editable: false,
  selectedCells: ["a", "b"],
  lastSelected: "b",
  indicatorsVisible: true,
  position: "top_left",
  toolbarTab: "properties",
  propertiesTab: "style",
  controlStatus: "acquired",
};

const storeWith = (slice: Table.SliceState) =>
  createSliceStore({
    name: Table.SLICE_NAME,
    reducer: Table.reducer,
    preloadedState: slice,
    middleware: Table.MIDDLEWARE,
  });

const wrapperFor = (
  store: ReturnType<typeof storeWith>,
  key: string,
): FC<PropsWithChildren> => {
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Provider store={store}>
      <PTable.Scope.Provider value={key}>{children}</PTable.Scope.Provider>
    </Provider>
  );
  Wrapper.displayName = "Wrapper";
  return Wrapper;
};

const createCustomStore = () =>
  storeWith({ ...Table.ZERO_SLICE_STATE, windows: inWindow({ [KEY]: customState }) });

describe("table selector hooks", () => {
  it("should resolve the key from the surrounding scope", () => {
    const { result } = renderHook(() => Table.useSelectSelectedCellKeys(), {
      wrapper: wrapperFor(createCustomStore(), KEY),
    });
    expect(result.current).toEqual(customState.selectedCells);
  });

  it("should let an explicit key override the scope", () => {
    const { result } = renderHook(() => Table.useSelectEditable({ key: "absent" }), {
      wrapper: wrapperFor(createCustomStore(), KEY),
    });
    expect(result.current).toBe(Table.ZERO_STATE.editable);
  });

  it("should return the editable flag", () => {
    const { result } = renderHook(() => Table.useSelectEditable(), {
      wrapper: wrapperFor(createCustomStore(), KEY),
    });
    expect(result.current).toBe(false);
  });

  it("should return whether the indicators are visible", () => {
    const { result } = renderHook(() => Table.useSelectIndicatorsVisible(), {
      wrapper: wrapperFor(createCustomStore(), KEY),
    });
    expect(result.current).toBe(true);
  });

  it("should return the position", () => {
    const { result } = renderHook(() => Table.useSelectPosition(), {
      wrapper: wrapperFor(createCustomStore(), KEY),
    });
    expect(result.current).toBe("top_left");
  });

  it("should return the toolbar tab", () => {
    const { result } = renderHook(() => Table.useSelectToolbarTab(), {
      wrapper: wrapperFor(createCustomStore(), KEY),
    });
    expect(result.current).toBe("properties");
  });

  it("should change cells only while the cell types are open with a selection", () => {
    const store = createCustomStore();
    const { result } = renderHook(() => Table.useSelectChanging(), {
      wrapper: wrapperFor(store, KEY),
    });
    expect(result.current).toBe(false);
    act(() => void store.dispatch(Table.selectToolbarTab({ key: KEY, tab: "cells" })));
    expect(result.current).toBe(true);
    act(() => void store.dispatch(Table.setSelectedCells({ key: KEY, cells: [] })));
    expect(result.current).toBe(false);
  });

  it("should return the cells whose properties were copied, from any table", () => {
    const store = createCustomStore();
    const { result } = renderHook(
      () => ({ copied: Table.useSelectCopied(), getCopied: Table.useGetCopied() }),
      { wrapper: wrapperFor(store, "another-table") },
    );
    expect(result.current.copied).toBeNull();
    const cells: Table.CopiedCell[][] = [
      [{ config: table.cellConfigZ.parse({ variant: "text" }), borders: {} }],
    ];
    act(() => void store.dispatch(Table.copyProperties({ cells })));
    expect(result.current.copied).toEqual(cells);
    expect(result.current.getCopied()).toEqual(cells);
  });

  it("should return the properties tab", () => {
    const { result } = renderHook(() => Table.useSelectPropertiesTab(), {
      wrapper: wrapperFor(createCustomStore(), KEY),
    });
    expect(result.current).toBe("style");
  });

  it("should return whether the table has control", () => {
    const { result } = renderHook(
      () => [
        Table.useSelectControlIsAcquired(),
        Table.useSelectControlIsAcquired({ key: "absent" }),
      ],
      { wrapper: wrapperFor(createCustomStore(), KEY) },
    );
    expect(result.current).toEqual([true, false]);
  });

  it("should return the selected cell keys", () => {
    const { result } = renderHook(() => Table.useSelectSelectedCellKeys(), {
      wrapper: wrapperFor(createCustomStore(), KEY),
    });
    expect(result.current).toEqual(["a", "b"]);
  });
});

describe("table selector stability under dispatch", () => {
  it("should keep a stable reference when an unrelated field changes", () => {
    const s = createCustomStore();
    const { result } = renderHook(() => Table.useSelectSelectedCellKeys(), {
      wrapper: wrapperFor(s, KEY),
    });
    const first = result.current;
    act(() => {
      s.dispatch(Table.setIndicatorsVisible({ key: KEY, indicatorsVisible: false }));
    });
    expect(result.current).toBe(first);
  });

  it("should return a new reference when the tracked field changes", () => {
    const s = createCustomStore();
    const { result } = renderHook(() => Table.useSelectSelectedCellKeys(), {
      wrapper: wrapperFor(s, KEY),
    });
    const first = result.current;
    act(() => {
      s.dispatch(Table.setSelectedCells({ key: KEY, cells: ["c"] }));
    });
    expect(result.current).not.toBe(first);
    expect(result.current).toEqual(["c"]);
  });

  it("should ignore changes to other tables", () => {
    const s = createCustomStore();
    const { result } = renderHook(() => Table.useSelectSelectedCellKeys(), {
      wrapper: wrapperFor(s, KEY),
    });
    const first = result.current;
    act(() => {
      s.dispatch(Table.create({ key: "table-2" }));
      s.dispatch(Table.setSelectedCells({ key: "table-2", cells: ["z"] }));
    });
    expect(result.current).toBe(first);
  });

  it("should re-point the selector when its key dependency changes", () => {
    const s = storeWith({
      ...Table.ZERO_SLICE_STATE,
      windows: inWindow({
        [KEY]: customState,
        "table-2": { ...Table.ZERO_STATE, selectedCells: ["z"] },
      }),
    });
    const { result, rerender } = renderHook(
      ({ key }: { key: string }) => Table.useSelectSelectedCellKeys({ key }),
      { wrapper: wrapperFor(s, KEY), initialProps: { key: KEY } },
    );
    expect(result.current).toEqual(["a", "b"]);
    rerender({ key: "table-2" });
    expect(result.current).toEqual(["z"]);
  });
});
