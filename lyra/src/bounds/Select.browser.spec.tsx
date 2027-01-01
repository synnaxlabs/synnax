// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { closedBounds } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { fireEvent, render } from "@testing-library/react";
import { assert, beforeAll, describe, expect, it, vi } from "vitest";

import { Bounds } from "@/bounds";
import { renderThemed, resolve } from "@/styletest";
import { mockBoundingClientRect } from "@/testutil";

const DATA: closedBounds.ClosedBounds[] = [
  { lower: -10, upper: 10 },
  { lower: -5, upper: 5 },
  { lower: 0, upper: 5 },
];

describe("Bounds", () => {
  beforeAll(() => {
    Element.prototype.getBoundingClientRect = mockBoundingClientRect(0, 0, 100, 100);
  });

  describe("format", () => {
    it("should show bounds symmetric about zero with a plus-minus sign", () => {
      expect(Bounds.format({ lower: -10, upper: 10 }, "V")).toBe("±10 V");
    });

    it("should show other bounds as a span", () => {
      expect(Bounds.format({ lower: 0, upper: 0.2 })).toBe("0 to 0.2");
    });

    it("should show reversed symmetric bounds as a span", () => {
      expect(Bounds.format({ lower: 10, upper: -10 })).toBe("10 to -10");
    });

    it("should show empty bounds at zero as a span", () => {
      expect(Bounds.format({ lower: 0, upper: 0 })).toBe("0 to 0");
    });

    it("should add no space for empty units", () => {
      expect(Bounds.format({ lower: -10, upper: 10 }, "")).toBe("±10");
    });
  });

  describe("Select", () => {
    it("should show the bounds that equal the value", () => {
      const c = render(
        <Bounds.Select
          data={DATA}
          value={{ lower: -5, upper: 5 }}
          onChange={vi.fn()}
          units="V"
        />,
      );
      expect(c.getByText("±5 V")).toBeTruthy();
    });

    it("should show Custom when the value equals no bounds", () => {
      const c = render(
        <Bounds.Select
          data={DATA}
          value={{ lower: -3, upper: 3 }}
          onChange={vi.fn()}
          resourceName="input bounds"
        />,
      );
      expect(c.getByText("Custom")).toBeTruthy();
      expect(c.queryByText("±10")).toBeNull();
    });

    it("should pick nothing for a value with reversed ends", () => {
      const c = render(
        <Bounds.Select
          data={DATA}
          value={{ lower: 5, upper: -5 }}
          onChange={vi.fn()}
          resourceName="input bounds"
        />,
      );
      expect(c.getByText("Custom")).toBeTruthy();
      expect(c.queryByText("±5")).toBeNull();
    });

    it("should call onChange with the bounds that the user picks", () => {
      const onChange = vi.fn();
      const c = render(
        <Bounds.Select
          data={DATA}
          value={{ lower: -3, upper: 3 }}
          onChange={onChange}
          resourceName="input bounds"
        />,
      );
      fireEvent.click(c.getByText("Custom"));
      fireEvent.click(c.getByText("0 to 5"));
      expect(onChange).toHaveBeenCalledWith({ lower: 0, upper: 5 });
    });

    it("should list bounds that appear twice once", () => {
      const c = render(
        <Bounds.Select
          data={[...DATA, { lower: 0, upper: 5 }]}
          value={{ lower: -3, upper: 3 }}
          onChange={vi.fn()}
          resourceName="input bounds"
        />,
      );
      fireEvent.click(c.getByText("Custom"));
      expect(c.getAllByText("0 to 5")).toHaveLength(1);
    });

    it("should dim Custom as the placeholder of an empty select", async () => {
      const c = await renderThemed(
        <Bounds.Select data={DATA} value={{ lower: 0, upper: 3 }} onChange={vi.fn()} />,
      );
      const label = c.container.querySelector(".lyra-select__label");
      assert(label != null);
      await vi.waitFor(() => expect(label.textContent).toBe("Custom"));
      expect(getComputedStyle(label).color).toBe(
        resolve("var(--pluto-text-placeholder)"),
      );
    });

    it("should show its whole label beside a field that grows", async () => {
      const c = await renderThemed(
        <div style={{ display: "flex", width: "20rem" }}>
          <Bounds.Select
            data={DATA}
            value={mustAt(DATA, 0)}
            onChange={vi.fn()}
            units="V"
          />
          <input aria-label="Minimum value" style={{ flex: "1 1 100rem" }} />
        </div>,
      );
      const label = c.container.querySelector(".lyra-select__label");
      assert(label != null);
      await vi.waitFor(() => expect(label.textContent).toBe("±10 V"));
      expect(label.scrollWidth).toBeLessThanOrEqual(label.clientWidth);
    });
  });
});
