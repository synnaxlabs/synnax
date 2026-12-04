// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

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
    expect(handler.mock.results[0].value).toEqual([10, 60, element]);
  });

  it("should open at the point it is given", () => {
    Menu.openContextMenu(element, { x: 100, y: 200 });
    expect(handler).toHaveBeenCalledOnce();
    expect(handler.mock.results[0].value).toEqual([100, 200, element]);
  });
});
