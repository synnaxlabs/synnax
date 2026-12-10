// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, render } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Cursor } from "@/cursor";

describe("Cursor.useDragReport", () => {
  const renderInScope = (scope: Cursor.DragListener) => {
    let report: Cursor.DragListener | null = null;
    const Reporter = (): ReactElement | null => {
      report = Cursor.useDragReport();
      return null;
    };
    const { unmount } = render(
      <Cursor.DragScope {...scope}>
        <Reporter />
      </Cursor.DragScope>,
    );
    const get = (): Cursor.DragListener => {
      if (report == null) throw new Error("the reporter did not render");
      return report;
    };
    return { get, unmount };
  };

  it("should tell the scope when a reported drag starts and when it ends", () => {
    const scope = { onStart: vi.fn(), onEnd: vi.fn() };
    const { get } = renderInScope(scope);
    act(() => get().onStart());
    expect(scope.onStart).toHaveBeenCalledTimes(1);
    expect(scope.onEnd).not.toHaveBeenCalled();
    act(() => get().onEnd());
    expect(scope.onEnd).toHaveBeenCalledTimes(1);
  });

  it("should end a started drag when the reporter unmounts", () => {
    const scope = { onStart: vi.fn(), onEnd: vi.fn() };
    const { get, unmount } = renderInScope(scope);
    act(() => get().onStart());
    unmount();
    expect(scope.onEnd).toHaveBeenCalledTimes(1);
  });

  it("should end a drag only once", () => {
    const scope = { onStart: vi.fn(), onEnd: vi.fn() };
    const { get, unmount } = renderInScope(scope);
    act(() => get().onStart());
    act(() => get().onEnd());
    act(() => get().onEnd());
    unmount();
    expect(scope.onEnd).toHaveBeenCalledTimes(1);
  });

  it("should tell the scope nothing when the reporter unmounts with no drag", () => {
    const scope = { onStart: vi.fn(), onEnd: vi.fn() };
    const { unmount } = renderInScope(scope);
    unmount();
    expect(scope.onEnd).not.toHaveBeenCalled();
  });

  it("should report nothing outside a scope", () => {
    let report: Cursor.DragListener | null = null;
    const Reporter = (): ReactElement | null => {
      report = Cursor.useDragReport();
      return null;
    };
    const { unmount } = render(<Reporter />);
    expect(() => {
      report?.onStart();
      unmount();
    }).not.toThrow();
  });
});
