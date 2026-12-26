// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { ReactFlowProvider } from "@xyflow/react";
import { describe, expect, it } from "vitest";

import { Button } from "@/schematic/node/general/button";

const LONG = "Open the main fuel valve on the upper stage";
const UNBROKEN = "MAIN_FUEL_ISOLATION_VALVE_ON_THE_UPPER_STAGE";
const TWO_LINES = "LAUNCH\nPUMP VC";

const renderButton = async (
  label: Partial<schematic.LabelConfig>,
  name: string = "",
  fill?: string,
): Promise<HTMLElement> => {
  const { container } = await renderThemed(
    <ReactFlowProvider>
      <Button.spec.Node
        nodeKey="b"
        name={name}
        selected={false}
        config={schematic.buttonNodeConfigZ.parse({
          variant: "button",
          label,
          fillColor: fill == null ? undefined : { type: "fixed", value: fill },
        })}
        onNameChange={() => {}}
        onConfigChange={() => {}}
      />
    </ReactFlowProvider>,
  );
  const el = container.querySelector<HTMLElement>(".lyra-btn");
  if (el == null) throw new Error("expected a button element");
  return el;
};

const lineRects = (el: HTMLElement): DOMRect[] => {
  const range = document.createRange();
  range.selectNodeContents(el);
  return [...range.getClientRects()].filter((r) => r.width > 0);
};

const lineCount = (el: HTMLElement): number =>
  new Set(lineRects(el).map((r) => Math.round(r.top))).size;

describe("button symbol text", () => {
  it("should draw its name when the label has no text", async () => {
    expect((await renderButton({}, "Start")).textContent).toBe("Start");
  });

  it("should draw its own text in place of its name", async () => {
    expect((await renderButton({ text: "GO" }, "Start")).textContent).toBe("GO");
  });

  it("should keep its text when the label is hidden", async () => {
    expect((await renderButton({ hidden: true }, "Start")).textContent).toBe("Start");
  });
});

describe("button symbol text color", () => {
  // Black takes over at a lightness of 0.6. The first red is at 0.595, and the teal is
  // less than 1e-6 under it.
  it.each([
    ["#d6453d", "oklch(1 0 0)"],
    ["#01948a", "oklch(1 0 0)"],
    ["#db4840", "oklch(0 0 0)"],
  ])("should draw on %s in black or white, never in a gray", async (fill, text) => {
    const el = await renderButton({ text: "Stop" }, "", fill);
    expect(computed(el, "color")).toBe(resolve(text));
  });
});

describe("button symbol layout", () => {
  it("should wrap a long label at the default wrap width", async () => {
    const el = await renderButton({ text: LONG });
    expect(lineCount(el)).toBeGreaterThan(1);
    expect(el.getBoundingClientRect().width).toBeLessThanOrEqual(150);
  });

  it("should wrap a long label at a chosen wrap width", async () => {
    const el = await renderButton({ text: LONG, maxInlineSize: 100 });
    expect(lineCount(el)).toBeGreaterThan(1);
    expect(el.getBoundingClientRect().width).toBeLessThanOrEqual(100);
  });

  it("should break an unbroken label inside the button", async () => {
    const el = await renderButton({ text: UNBROKEN, maxInlineSize: 100 });
    const { left, right } = el.getBoundingClientRect();
    const rects = lineRects(el);
    expect(lineCount(el)).toBeGreaterThan(1);
    expect(Math.min(...rects.map((r) => r.left))).toBeGreaterThanOrEqual(left);
    expect(Math.max(...rects.map((r) => r.right))).toBeLessThanOrEqual(right);
  });

  it("should start a new line at a newline", async () => {
    expect(lineCount(await renderButton({ text: TWO_LINES }))).toBe(2);
  });

  it("should grow the button to hold every line", async () => {
    const single = await renderButton({ text: "LAUNCH" });
    const double = await renderButton({ text: TWO_LINES });
    expect(double.getBoundingClientRect().height).toBeGreaterThan(
      single.getBoundingClientRect().height,
    );
  });

  it("should collapse repeated spaces", async () => {
    const single = await renderButton({ text: "A B" });
    const repeated = await renderButton({ text: "A   B" });
    expect(repeated.getBoundingClientRect().width).toBe(
      single.getBoundingClientRect().width,
    );
  });

  it("should align lines to the start", async () => {
    const [first, second] = lineRects(
      await renderButton({ text: TWO_LINES, align: "start" }),
    );
    expect(first.left).toBeCloseTo(second.left, 0);
  });

  it("should align lines to the end", async () => {
    const [first, second] = lineRects(
      await renderButton({ text: TWO_LINES, align: "end" }),
    );
    expect(first.right).toBeCloseTo(second.right, 0);
  });

  it("should center lines by default", async () => {
    const [first, second] = lineRects(await renderButton({ text: TWO_LINES }));
    expect(first.left - second.left).toBeCloseTo(second.right - first.right, 0);
  });
});
