// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Suggestions } from "@/platform/suggestions";
import { renderWithConsole } from "@/testutil";

describe("Suggestions", () => {
  describe("move", () => {
    it.each([
      { active: -1, key: "ArrowDown", next: 0 },
      { active: 0, key: "ArrowDown", next: 1 },
      { active: 2, key: "ArrowDown", next: 0 },
      { active: -1, key: "ArrowUp", next: 2 },
      { active: 1, key: "ArrowUp", next: 0 },
      { active: 0, key: "ArrowUp", next: 2 },
    ] as const)(
      "should move from $active on $key to $next of 3",
      ({ active, key, next }) => {
        expect(Suggestions.move(active, 3, key)).toBe(next);
      },
    );

    it("should highlight nothing in an empty list", () => {
      expect(Suggestions.move(-1, 0, "ArrowDown")).toBe(-1);
      expect(Suggestions.move(-1, 0, "ArrowUp")).toBe(-1);
    });
  });

  describe("List", () => {
    it("should keep the focus in the field on a press beside the options", async () => {
      await renderWithConsole(
        <Suggestions.List aria-label="Fruits">No fruits</Suggestions.List>,
      );
      // fireEvent returns false when a handler prevents the default, which keeps the
      // focus in the field.
      expect(fireEvent.mouseDown(screen.getByRole("listbox"))).toBe(false);
    });
  });

  describe("Option", () => {
    it("should pick the option on mouse down and keep the focus in the field", async () => {
      const onChoose = vi.fn();
      await renderWithConsole(
        <Suggestions.List aria-label="Fruits">
          <Suggestions.Option active={false} onChoose={onChoose}>
            apple
          </Suggestions.Option>
        </Suggestions.List>,
      );
      const option = screen.getByRole("option", { name: "apple" });
      expect(fireEvent.mouseDown(option)).toBe(false);
      expect(onChoose).toHaveBeenCalledOnce();
    });

    it("should mark the option that the arrow keys highlight as selected", async () => {
      await renderWithConsole(
        <Suggestions.List aria-label="Fruits">
          <Suggestions.Option active={false} onChoose={vi.fn()}>
            apple
          </Suggestions.Option>
          <Suggestions.Option active onChoose={vi.fn()}>
            pear
          </Suggestions.Option>
        </Suggestions.List>,
      );
      const list = screen.getByRole("listbox", { name: "Fruits" });
      const selected = within(list)
        .getAllByRole("option")
        .map((o) => o.getAttribute("aria-selected"));
      expect(selected).toEqual(["false", "true"]);
    });
  });
});
