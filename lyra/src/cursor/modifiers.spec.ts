// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, fireEvent, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Cursor } from "@/cursor";

describe("Cursor.useModifiersRef", () => {
  it("should hold no modifier before any event", () => {
    const { result } = renderHook(() => Cursor.useModifiersRef());
    expect(result.current.current).toEqual({
      shiftKey: false,
      altKey: false,
      ctrlKey: false,
      metaKey: false,
    });
  });

  it("should read the modifiers of a key press and its release", () => {
    const { result } = renderHook(() => Cursor.useModifiersRef());
    fireEvent.keyDown(window, { key: "Shift", shiftKey: true });
    expect(result.current.current.shiftKey).toBe(true);
    fireEvent.keyUp(window, { key: "Shift", shiftKey: false });
    expect(result.current.current.shiftKey).toBe(false);
  });

  it("should read the modifiers of a pointer event", () => {
    const { result } = renderHook(() => Cursor.useModifiersRef());
    fireEvent.pointerDown(document.body, { ctrlKey: true, metaKey: true });
    expect(result.current.current).toMatchObject({ ctrlKey: true, metaKey: true });
  });

  it("should read a click on an element that stops the event from bubbling", () => {
    const { result } = renderHook(() => Cursor.useModifiersRef());
    const el = document.createElement("button");
    el.addEventListener("click", (e) => e.stopPropagation());
    document.body.appendChild(el);
    fireEvent.click(el, { altKey: true });
    expect(result.current.current.altKey).toBe(true);
    el.remove();
  });

  it("should clear the modifiers when the window loses focus", () => {
    const { result } = renderHook(() => Cursor.useModifiersRef());
    fireEvent.keyDown(window, { key: "Shift", shiftKey: true });
    act(() => {
      window.dispatchEvent(new FocusEvent("blur"));
    });
    expect(result.current.current.shiftKey).toBe(false);
  });

  it("should ignore a wheel event, which a trackpad pinch sends with Control", () => {
    const { result } = renderHook(() => Cursor.useModifiersRef());
    fireEvent.wheel(window, { ctrlKey: true });
    expect(result.current.current.ctrlKey).toBe(false);
  });

  it("should stop listening when it unmounts", () => {
    const { result, unmount } = renderHook(() => Cursor.useModifiersRef());
    const ref = result.current;
    unmount();
    fireEvent.keyDown(window, { key: "Shift", shiftKey: true });
    expect(ref.current.shiftKey).toBe(false);
  });
});
