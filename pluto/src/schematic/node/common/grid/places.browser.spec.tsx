// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { box, type direction, type location } from "@synnaxlabs/x";
import { ReactFlowProvider } from "@xyflow/react";
import type { CSSProperties, ReactElement } from "react";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { Grid } from "@/schematic/node/common/grid";
import { Indicator } from "@/schematic/node/common/indicator";
import { Label } from "@/schematic/node/common/label";

type PlacesInput = z.input<typeof schematic.placesZ>;

const BODY = { width: 90, height: 60 };

const SIZES: Record<string, CSSProperties> = {
  label: { width: 40, height: 12 },
  readout: { width: 52, height: 18 },
  control: { width: 30, height: 14 },
};

const KEYS = Object.keys(SIZES);

interface HostProps extends Partial<Grid.GridProps> {
  sizes?: Record<string, CSSProperties>;
  stale?: boolean;
}

const Host = ({ sizes = SIZES, stale = false, ...rest }: HostProps): ReactElement => (
  <ReactFlowProvider>
    <Haul.Provider>
      <div data-id="n" style={{ position: "absolute", left: 200, top: 200 }}>
        <Grid.Grid nodeKey="n" editable={false} {...rest}>
          {KEYS.map((key) => (
            <Grid.Item
              key={key}
              itemKey={key}
              location={key === "label" ? "top" : "bottom"}
            >
              <div data-testid={key} style={sizes[key]} />
            </Grid.Item>
          ))}
          <Indicator.Corner stale={stale} />
          <div data-testid="body" style={BODY} />
        </Grid.Grid>
      </div>
    </Haul.Provider>
  </ReactFlowProvider>
);

const rectOf = (selector: string): box.Box => {
  const el = document.querySelector(selector);
  if (el == null) throw new Error(`nothing matches ${selector}`);
  return box.construct(el);
};

const boxOf = (key: string): box.Box => rectOf(`[data-testid="${key}"]`);

const placesOf = (input: PlacesInput): schematic.Places =>
  schematic.placesZ.parse(input);

const allOn = (
  side: location.Outer,
  direction: direction.Direction,
  align?: schematic.SideAlign,
): schematic.Places =>
  placesOf({
    items: KEYS.map((item) => ({ item: item as schematic.ItemKind, side })),
    sides: [{ side, direction, align }],
  });

const SIDES = ["top", "right", "bottom", "left"] as const;
const DIRECTIONS = ["x", "y"] as const;
const CASES = SIDES.flatMap((s) => DIRECTIONS.map((d) => [d, s] as const));

describe("Grid places", () => {
  it.each(CASES)(
    "should draw the items in order along %s on the %s, off the body",
    async (direction, side) => {
      await renderThemed(<Host places={allOn(side, direction)} />);
      const boxes = KEYS.map(boxOf);
      const body = boxOf("body");
      boxes.slice(1).forEach((b, i) => {
        const prev = boxes[i];
        if (direction === "x") expect(box.left(b)).toBeGreaterThan(box.right(prev));
        else expect(box.top(b)).toBeGreaterThan(box.bottom(prev));
      });
      boxes.forEach((b) => {
        if (side === "top") expect(box.bottom(b)).toBeLessThan(box.top(body));
        if (side === "bottom") expect(box.top(b)).toBeGreaterThan(box.bottom(body));
        if (side === "left") expect(box.right(b)).toBeLessThan(box.left(body));
        if (side === "right") expect(box.left(b)).toBeGreaterThan(box.right(body));
      });
    },
  );

  it.each(CASES)(
    "should line items along %s on the %s up with the ends of the body",
    async (direction, side) => {
      const { rerender } = await renderThemed(
        <Host places={allOn(side, direction, "start")} />,
      );
      const along = side === "top" || side === "bottom" ? "x" : "y";
      const start = along === "x" ? box.left : box.top;
      const end = along === "x" ? box.right : box.bottom;
      const body = boxOf("body");
      const first = Math.min(...KEYS.map((k) => start(boxOf(k))));
      expect(first).toBeCloseTo(start(body), 0);
      // Items that stack across the body's edge each line up.
      if (direction !== along)
        KEYS.forEach((k) => expect(start(boxOf(k))).toBeCloseTo(start(body), 0));
      await rerender(<Host places={allOn(side, direction, "end")} />);
      const last = Math.max(...KEYS.map((k) => end(boxOf(k))));
      expect(last).toBeCloseTo(end(body), 0);
      if (direction !== along)
        KEYS.forEach((k) => expect(end(boxOf(k))).toBeCloseTo(end(body), 0));
    },
  );

  it.each([
    ["left", box.right],
    ["right", box.left],
  ] as const)(
    "should line a stack on the %s up on the edge that faces the body",
    async (side, edge) => {
      await renderThemed(<Host places={allOn(side, "y")} />);
      const [first, ...rest] = KEYS.map((k) => edge(boxOf(k)));
      rest.forEach((at) => expect(at).toBeCloseTo(first, 0));
    },
  );

  it.each([
    ["top", box.bottom],
    ["right", box.left],
    ["bottom", box.top],
    ["left", box.right],
  ] as const)(
    "should grow an item on the %s away from the body",
    async (side, edge) => {
      const places = placesOf({ items: [{ item: "label", side }] });
      const { rerender } = await renderThemed(<Host places={places} />);
      const before = edge(boxOf("label"));
      const sizes = { ...SIZES, label: { width: 140, height: 80 } };
      await rerender(<Host places={places} sizes={sizes} />);
      expect(edge(boxOf("label"))).toBeCloseTo(before, 0);
    },
  );

  it.each([true, false])(
    "should move only the nudged item, by its nudge, with editable %s",
    async (editable) => {
      const { rerender } = await renderThemed(
        <Host places={allOn("bottom", "y")} editable={editable} />,
      );
      const before = KEYS.map(boxOf);
      const places = allOn("bottom", "y");
      places.items[1].nudge = { x: 17, y: -6 };
      await rerender(<Host places={places} editable={editable} />);
      KEYS.map(boxOf).forEach((b, i) => {
        expect(box.left(b) - box.left(before[i])).toBeCloseTo(i === 1 ? 17 : 0);
        expect(box.top(b) - box.top(before[i])).toBeCloseTo(i === 1 ? -6 : 0);
      });
    },
  );

  it("should not draw a nudged item again when only the body changes", async () => {
    const { Counted, counts } = createRenderCounter();
    const Item = ({ style }: { style?: CSSProperties }): ReactElement => (
      <Counted id="label">
        <div data-testid="label" style={{ ...SIZES.label, ...style }} />
      </Counted>
    );
    const item = (
      <Grid.Item key="label" itemKey="label" location="top">
        <Item />
      </Grid.Item>
    );
    const places = placesOf({
      items: [{ item: "label", side: "top", nudge: { x: 17, y: 0 } }],
    });
    const createGrid = (value: number): ReactElement => (
      <ReactFlowProvider>
        <Haul.Provider>
          <div data-id="n">
            <Grid.Grid nodeKey="n" editable={false} places={places}>
              {item}
              <div data-testid="body">{value}</div>
            </Grid.Grid>
          </div>
        </Haul.Provider>
      </ReactFlowProvider>
    );
    const { rerender } = await renderThemed(createGrid(1));
    await rerender(createGrid(2));
    expect(document.querySelector('[data-testid="body"]')?.textContent).toBe("2");
    expect(counts.get("label") ?? 0).toBe(0);
  });

  it("should draw the same with editing on and off", async () => {
    const places = allOn("right", "y", "end");
    const { rerender } = await renderThemed(<Host places={places} />);
    const before = KEYS.map(boxOf);
    await rerender(<Host places={places} editable allowRotate={false} />);
    KEYS.map(boxOf).forEach((b, i) => {
      expect(box.left(b)).toBeCloseTo(box.left(before[i]), 0);
      expect(box.top(b)).toBeCloseTo(box.top(before[i]), 0);
    });
  });

  it("should center a badge on the corner of the body, and move nothing", async () => {
    const { rerender } = await renderThemed(<Host />);
    const before = KEYS.map(boxOf);
    await rerender(<Host stale />);
    const badge = box.center(rectOf(".pluto-badge-corner"));
    const body = boxOf("body");
    expect(badge.x).toBeCloseTo(box.right(body), 0);
    expect(badge.y).toBeCloseTo(box.top(body), 0);
    expect(KEYS.map(boxOf)).toEqual(before);
  });

  it("should pass a click on a badge to the body under it", async () => {
    await renderThemed(<Host stale />);
    const body = boxOf("body");
    const hit = document.elementFromPoint(box.right(body) - 3, box.top(body) + 3);
    expect(hit?.getAttribute("data-testid")).toBe("body");
  });

  describe("label", () => {
    const Labeled = (props: Partial<Grid.GridProps> & { config?: object }) => {
      const { config, ...rest } = props;
      return (
        <ReactFlowProvider>
          <Haul.Provider>
            <div data-id="n" style={{ position: "absolute", left: 200, top: 200 }}>
              <Grid.Grid nodeKey="n" editable={false} {...rest}>
                <Label.Label
                  config={schematic.labelConfigZ.parse({
                    text: "Main valve",
                    ...config,
                  })}
                  name=""
                  onChange={() => {}}
                  onNameChange={() => {}}
                />
                <div data-testid="body" style={BODY} />
              </Grid.Grid>
            </div>
          </Haul.Provider>
        </ReactFlowProvider>
      );
    };

    // WebKit can keep the old layout of vertical text whose container changes.
    it.each(CASES)(
      "should draw a vertical label along %s on the %s as a new one draws",
      async (direction, side) => {
        const config = { direction: "y" };
        const places = placesOf({
          items: [{ item: "label", side }],
          sides: [{ side, direction, align: "end" }],
        });
        const from = placesOf({ items: [{ item: "label", side }] });
        const { rerender, unmount } = await renderThemed(
          <Labeled config={config} places={from} editable />,
        );
        await rerender(<Labeled config={config} places={places} editable />);
        const changed = rectOf(".pluto-symbol__label");
        await unmount();
        await renderThemed(<Labeled config={config} places={places} editable />);
        const fresh = rectOf(".pluto-symbol__label");
        expect(box.left(changed)).toBeCloseTo(box.left(fresh), 0);
        expect(box.top(changed)).toBeCloseTo(box.top(fresh), 0);
        expect(box.width(changed)).toBeCloseTo(box.width(fresh), 0);
        expect(box.height(changed)).toBeCloseTo(box.height(fresh), 0);
      },
    );

    it("should align itself on a side that nobody laid out", async () => {
      await renderThemed(<Labeled config={{ align: "start" }} />);
      expect(box.left(rectOf(".pluto-symbol__label"))).toBeLessThan(
        box.left(boxOf("body")) + 15,
      );
    });

    it("should follow its side once a person lays the side out", async () => {
      const places = placesOf({
        sides: [{ side: "top", direction: "y", align: "end" }],
      });
      await renderThemed(<Labeled config={{ align: "start" }} places={places} />);
      expect(box.right(rectOf(".pluto-symbol__label"))).toBeCloseTo(
        box.right(boxOf("body")),
        0,
      );
    });
  });
});
