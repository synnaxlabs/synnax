// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { color as xcolor, id } from "@synnaxlabs/x";
import { render, waitFor } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import { assert, describe, expect, it } from "vitest";

import { CSS } from "@/css";
import { Primitive } from "@/schematic/node/common/primitive";
import { Box } from "@/schematic/node/general/box";
import { createAsyncSynnaxWrapper } from "@/testutil";

/** cornerRadii returns the x and y radii of each corner on the box's outline. */
const cornerRadii = (config: schematic.BoxNodeConfig): string[] => {
  const { container } = render(
    <ReactFlowProvider>
      <Box.spec.Preview {...config} />
    </ReactFlowProvider>,
  );
  const outline = container.querySelector(`.${CSS.BE("box", "tint")}`);
  assert(outline != null);
  const arcs = (outline.getAttribute("d") ?? "").matchAll(/A([\d.]+) ([\d.]+)/g);
  return [...arcs].map(([, x, y]) => `${x},${y}`);
};

const client = createTestClient();

const createNamed = async (light: string): Promise<color.Named> =>
  await client.colors.create({ name: `box-${id.create()}`, light });

const fillOf = (container: HTMLElement): string | null | undefined =>
  container.querySelector(`.${CSS.BE("box", "body")}`)?.getAttribute("fill");

const strokeOf = (container: HTMLElement): string | undefined =>
  container
    .querySelector<HTMLElement>(`.${CSS.B("box")}`)
    ?.style.getPropertyValue(Primitive.SYMBOL_COLOR);

describe("Box.spec.Preview", () => {
  it("should draw 3 px corners when the border radius is absent", () => {
    expect(cornerRadii(schematic.boxNodeConfigZ.parse({ variant: "box" }))).toEqual(
      Array(4).fill("3,3"),
    );
  });

  it("should draw the border radius the config sets", () => {
    expect(
      cornerRadii(schematic.boxNodeConfigZ.parse({ variant: "box", borderRadius: 8 })),
    ).toEqual(Array(4).fill("8,8"));
  });

  it("should draw its stroke and its fill in their own named colors", async () => {
    const stroke = await createNamed("#112233");
    const fill = await createNamed("#445566");
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { container } = render(
      <Box.spec.Preview
        {...schematic.boxNodeConfigZ.parse({
          variant: "box",
          strokeColor: { type: "named", key: stroke.key },
          fillColor: { type: "named", key: fill.key },
        })}
      />,
      { wrapper },
    );
    await waitFor(() => expect(fillOf(container)).toBe(xcolor.cssString("#445566")));
    expect(strokeOf(container)).toBe(xcolor.rgbaString("#112233"));
  });

  it("should not render again when a named color of another box changes", async () => {
    const own = await createNamed("#112233");
    const other = await createNamed("#445566");
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { Counted, counts, reset } = createRenderCounter();
    const { container } = render(
      <>
        {[own, other].map(({ key }) => (
          <Counted key={key} id={key}>
            <Box.spec.Preview
              {...schematic.boxNodeConfigZ.parse({
                variant: "box",
                fillColor: { type: "named", key },
              })}
            />
          </Counted>
        ))}
      </>,
      { wrapper },
    );
    const fills = (): (string | null)[] =>
      [...container.querySelectorAll(`.${CSS.BE("box", "body")}`)].map((el) =>
        el.getAttribute("fill"),
      );
    await waitFor(() =>
      expect(fills()).toEqual(["#112233", "#445566"].map((c) => xcolor.cssString(c))),
    );
    reset();
    await client.colors.dispatch(
      other.key,
      color.set({ path: ["light"], value: xcolor.construct("#abcdef") }),
    );
    await waitFor(() => expect(fills()[1]).toBe(xcolor.cssString("#abcdef")));
    expect(counts.get(other.key)).toBeGreaterThan(0);
    expect(counts.get(own.key)).toBeUndefined();
  });
});
