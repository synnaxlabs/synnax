// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Menu } from "@/menu";

describe("openContextMenu", () => {
  const element = document.createElement("div");
  document.body.appendChild(element);
  vi.spyOn(element, "getBoundingClientRect").mockReturnValue(
    new DOMRect(10, 20, 30, 40),
  );
  const handler = vi.fn((e: MouseEvent) => [e.clientX, e.clientY, e.target]);
  document.body.addEventListener("contextmenu", handler);
  afterEach(() => handler.mockClear());

  it("should open at the bottom left of the element", () => {
    Menu.openContextMenu(element);
    expect(handler).toHaveBeenCalledOnce();
    expect(mustAt(handler.mock.results, 0).value).toEqual([10, 60, element]);
  });

  it("should open at the point it is given", () => {
    Menu.openContextMenu(element, { x: 100, y: 200 });
    expect(handler).toHaveBeenCalledOnce();
    expect(mustAt(handler.mock.results, 0).value).toEqual([100, 200, element]);
  });
});

const keyEvent = (type: "keydown" | "keyup", init: KeyboardEventInit): KeyboardEvent =>
  new KeyboardEvent(type, { cancelable: true, ...init });

const SHIFT_F10: KeyboardEventInit = { key: "F10", code: "F10", shiftKey: true };
const MENU_KEY: KeyboardEventInit = { key: "ContextMenu", code: "ContextMenu" };

describe("menu keys", () => {
  it("should open on each press of Shift+F10 and keep the browser out", () => {
    const open = vi.fn();
    const first = keyEvent("keydown", SHIFT_F10);
    expect(Menu.menuKeyDown(first, open)).toBe(true);
    expect(Menu.menuKeyDown(keyEvent("keydown", SHIFT_F10), open)).toBe(true);
    expect(open).toHaveBeenCalledTimes(2);
    expect(first.defaultPrevented).toBe(true);
  });

  it("should not open again while Shift+F10 is held", () => {
    const open = vi.fn();
    Menu.menuKeyDown(keyEvent("keydown", SHIFT_F10), open);
    const held = keyEvent("keydown", { ...SHIFT_F10, repeat: true });
    expect(Menu.menuKeyDown(held, open)).toBe(true);
    expect(open).toHaveBeenCalledOnce();
    expect(held.defaultPrevented).toBe(true);
  });

  it.each(["ctrlKey", "metaKey", "altKey"])(
    "should leave Shift+F10 with %s to the browser",
    (modifier) => {
      const open = vi.fn();
      const e = keyEvent("keydown", { ...SHIFT_F10, [modifier]: true });
      expect(Menu.menuKeyDown(e, open)).toBe(false);
      expect(open).not.toHaveBeenCalled();
      expect(e.defaultPrevented).toBe(false);
    },
  );

  it("should open on the release of the Menu key", () => {
    const open = vi.fn();
    const down = keyEvent("keydown", MENU_KEY);
    expect(Menu.menuKeyDown(down, open)).toBe(true);
    expect(open).not.toHaveBeenCalled();
    expect(down.defaultPrevented).toBe(true);
    const up = keyEvent("keyup", MENU_KEY);
    expect(Menu.menuKeyUp(up, open)).toBe(true);
    expect(open).toHaveBeenCalledOnce();
    expect(up.defaultPrevented).toBe(true);
  });
});
