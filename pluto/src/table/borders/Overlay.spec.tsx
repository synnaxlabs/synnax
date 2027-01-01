// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { box, color as xcolor, id, xy } from "@synnaxlabs/x";
import { render, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Borders } from "@/table/borders";
import { createAsyncSynnaxWrapper } from "@/testutil";

const SQUARE: Borders.Corners = {
  topLeft: 0,
  topRight: 0,
  bottomLeft: 0,
  bottomRight: 0,
};

const ROW_HEIGHT = 40;

/** ruled returns the props of one column of cells with a line under each. */
const ruled = (colors: (color.Ref | undefined)[]): Borders.OverlayProps => {
  const under = colors.map((c) => ({
    ...table.lineZ.parse({}),
    color: c,
    grid: false,
  }));
  return {
    strokes: {
      count: { x: 1, y: colors.length },
      at: (direction, index) => (direction === "x" ? under[index - 1] : undefined),
    },
    sizes: { x: [100], y: colors.map(() => ROW_HEIGHT) },
    corners: SQUARE,
    frozen: xy.ZERO,
  };
};

const named = ({ key }: color.Named): color.Ref => ({ type: "named", key });

const css = (hex: string): string => xcolor.cssString(xcolor.construct(hex));

/** colorsOf returns the color of each line and curve, in the order they draw. */
const colorsOf = (container: HTMLElement): string[] =>
  [...container.querySelectorAll<SVGElement>("line, path")].map((el) =>
    el.style.getPropertyValue("--pluto-table-line"),
  );

describe("Overlay", () => {
  const client = createTestClient();

  const createNamed = async (light: string): Promise<color.Named> =>
    await client.colors.create({ name: `border-${id.create()}`, light });

  it("should draw each line in its own color", async () => {
    const first = await createNamed("#112233");
    const second = await createNamed("#445566");
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const fixed: color.Ref = { type: "fixed", value: xcolor.construct("#778899") };
    const { container } = render(
      <Borders.Overlay
        {...ruled([named(second), undefined, fixed, named(first), named(second)])}
      />,
      { wrapper },
    );
    await waitFor(() =>
      expect(colorsOf(container)).toEqual([
        css("#445566"),
        "",
        css("#778899"),
        css("#112233"),
        css("#445566"),
      ]),
    );
  });

  it("should draw a round corner in the color of its lines", async () => {
    const own = await createNamed("#112233");
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const stroke = { ...table.lineZ.parse({}), color: named(own), grid: false };
    const { container } = render(
      <Borders.Overlay
        strokes={{ count: { x: 1, y: 1 }, at: () => stroke }}
        sizes={{ x: [100], y: [ROW_HEIGHT] }}
        corners={{ ...SQUARE, topLeft: 5 }}
        frozen={xy.ZERO}
      />,
      { wrapper },
    );
    const curve = (): string | undefined =>
      container
        .querySelector<SVGElement>("path")
        ?.style.getPropertyValue("--pluto-table-line");
    await waitFor(() => expect(curve()).toBe(css("#112233")));
  });

  it("should draw a line in its color in the render that brings it into view", async () => {
    const first = await createNamed("#112233");
    const last = await createNamed("#445566");
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const props = ruled([named(first), ...Array<undefined>(20), named(last)]);
    const zoneAt = (y: number): box.Box =>
      box.construct({ x: 0, y }, { width: 100, height: ROW_HEIGHT * 1.5 });
    const { container, rerender } = render(
      <Borders.Overlay {...props} zone={zoneAt(0)} />,
      { wrapper },
    );
    await waitFor(() => expect(colorsOf(container)).toEqual([css("#112233")]));
    rerender(<Borders.Overlay {...props} zone={zoneAt(ROW_HEIGHT * 21)} />);
    expect(colorsOf(container)).toContain(css("#445566"));
  });

  it("should not render again when a named color of no line changes", async () => {
    const own = await createNamed("#112233");
    const other = await createNamed("#445566");
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { Counted, counts, reset } = createRenderCounter();
    const overlays = [own, other].map((c) => ({
      key: c.key,
      props: ruled([named(c)]),
    }));
    const { container } = render(
      <>
        {overlays.map(({ key, props }) => (
          <Counted key={key} id={key}>
            <Borders.Overlay {...props} />
          </Counted>
        ))}
      </>,
      { wrapper },
    );
    await waitFor(() =>
      expect(colorsOf(container)).toEqual([css("#112233"), css("#445566")]),
    );
    reset();
    await client.colors.dispatch(
      other.key,
      color.set({ path: ["light"], value: xcolor.construct("#abcdef") }),
    );
    await waitFor(() => expect(colorsOf(container)[1]).toBe(css("#abcdef")));
    expect(counts.get(other.key)).toBeGreaterThan(0);
    expect(counts.get(own.key)).toBeUndefined();
  });
});
