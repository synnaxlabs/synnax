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
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { box, type direction, type location } from "@synnaxlabs/x";
import { ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Grid } from "@/schematic/node/common/grid";
import { Shell } from "@/schematic/node/common/shell";

type PlacesInput = Parameters<typeof schematic.placesZ.parse>[0];

interface HostProps extends Partial<Omit<Shell.ShellProps, "config">> {
  direction?: direction.Direction;
  places?: PlacesInput;
  editable?: boolean;
  neighbor?: location.Outer;
}

const NEIGHBOR = { width: 30, height: 20 };

const Host = ({
  direction = "x",
  places = {},
  editable = true,
  neighbor,
  ...rest
}: HostProps): ReactElement => (
  <ReactFlowProvider>
    <Haul.Provider>
      <div className={`pluto-diagram ${editable ? "lyra--editable" : ""}`}>
        <div data-id="n" style={{ position: "absolute", left: 200, top: 200 }}>
          <Shell.Shell
            nodeKey="n"
            name="PT-101"
            onNameChange={() => {}}
            onConfigChange={() => {}}
            selected={false}
            config={schematic.labeledConfigZ.parse({ label: { direction }, places })}
            {...rest}
          >
            {neighbor != null && (
              <Grid.Item itemKey="control" location={neighbor}>
                <div data-testid="neighbor" style={NEIGHBOR} />
              </Grid.Item>
            )}
            <div data-testid="body" style={{ width: 120, height: 90 }} />
          </Shell.Shell>
        </div>
      </div>
    </Haul.Provider>
  </ReactFlowProvider>
);

const el = (selector: string): Element => {
  const found = document.querySelector(selector);
  if (found == null) throw new Error(`nothing matches ${selector}`);
  return found;
};

const rect = (selector: string): box.Box => box.construct(el(selector));

const INDICATOR = ".pluto-node-indicator";
const NAME = ".pluto-symbol__label";
const BODY = '[data-testid="body"]';
const OTHER = '[data-testid="neighbor"]';

const gap = (): number => parseFloat(resolve("calc(2rem / 3)", "width"));

// Where the indicator is from the target, with the gap between the two.
const from = (selector: string): [location.Outer, number] => {
  const a = rect(INDICATOR);
  const b = rect(selector);
  const gaps: Array<[location.Outer, number]> = [
    ["left", box.left(b) - box.right(a)],
    ["right", box.left(a) - box.right(b)],
    ["top", box.top(b) - box.bottom(a)],
    ["bottom", box.top(a) - box.bottom(b)],
  ];
  return gaps.reduce((best, next) => (next[1] > best[1] ? next : best));
};

const expectBeside = (selector: string, side: location.Outer): void => {
  const [found, distance] = from(selector);
  expect(found).toBe(side);
  expect(distance).toBeCloseTo(gap(), 0);
  const along = side === "left" || side === "right" ? "y" : "x";
  expect(box.center(rect(INDICATOR))[along]).toBeCloseTo(
    box.center(rect(selector))[along],
    0,
  );
};

const at = (
  side: location.Outer,
  sideDirection?: direction.Direction,
): PlacesInput => ({
  items: [{ item: "label", side }],
  ...(sideDirection != null && { sides: [{ side, direction: sideDirection }] }),
});

const SIDES: location.Outer[] = ["top", "right", "bottom", "left"];
const DIRECTIONS: direction.Direction[] = ["x", "y"];
const WHERE = ["before", "after", "on both sides of"] as const;

describe("Indicator", () => {
  describe("beside a name", () => {
    it.each<[direction.Direction, location.Outer, location.Outer]>([
      ["x", "top", "left"],
      ["x", "bottom", "left"],
      ["x", "left", "left"],
      ["x", "right", "right"],
      ["y", "top", "top"],
      ["y", "left", "top"],
      ["y", "right", "top"],
      ["y", "bottom", "bottom"],
    ])(
      "should put the badge of a name along %s on the %s at its %s",
      async (direction, side, expected) => {
        await renderThemed(
          <Host direction={direction} places={at(side)} stale={[1]} />,
        );
        expectBeside(NAME, expected);
        expect(box.area(box.intersection(rect(INDICATOR), rect(BODY)))).toBe(0);
      },
    );

    it.each<[string, HostProps, location.Outer]>([
      ["at the right of the body", {}, "right"],
      [
        "at the left of the body when an item is on the right",
        { neighbor: "right" },
        "left",
      ],
    ])("should go %s for a name inside it", async (_, props, expected) => {
      const inside: PlacesInput = { items: [{ item: "label", side: "center" }] };
      const ways: HostProps[] = [
        { places: inside, grid: { allowCenter: true } },
        { labelLocation: "center" },
      ];
      for (const given of ways) {
        const { unmount } = await renderThemed(
          <Host {...props} {...given} stale={[1]} />,
        );
        expect(document.querySelectorAll(INDICATOR)).toHaveLength(1);
        expectBeside(BODY, expected);
        await unmount();
      }
    });

    it("should show both badges beside the name", async () => {
      await renderThemed(<Host stale={[1]} missing={[2]} />);
      expect(document.querySelectorAll(`${INDICATOR} [role="img"]`)).toHaveLength(2);
      expectBeside(NAME, "left");
    });

    it.each(SIDES)("should move nothing on the %s when it comes", async (side) => {
      const props: HostProps = { places: at(side), neighbor: side };
      const { rerender } = await renderThemed(<Host {...props} />);
      const parts = [NAME, BODY, OTHER, ".pluto-grid__item"];
      const before = parts.map(rect);
      await rerender(<Host {...props} stale={[1]} missing={[2]} />);
      expect(parts.map(rect)).toEqual(before);
    });

    it("should follow a name that a person nudged", async () => {
      const nudged = (x: number, y: number): PlacesInput => ({
        items: [{ item: "label", side: "top", nudge: { x, y } }],
      });
      const { rerender } = await renderThemed(
        <Host places={nudged(0, 0)} stale={[1]} />,
      );
      const before = rect(INDICATOR);
      await rerender(<Host places={nudged(40, -25)} stale={[1]} />);
      expect(box.left(rect(INDICATOR)) - box.left(before)).toBeCloseTo(40, 0);
      expect(box.top(rect(INDICATOR)) - box.top(before)).toBeCloseTo(-25, 0);
      expectBeside(NAME, "left");
    });

    it.each(
      SIDES.flatMap((side) =>
        DIRECTIONS.flatMap((along) =>
          WHERE.map((where) => [where, side, along] as const),
        ),
      ),
    )(
      "should not cover an item %s the name on the %s along %s",
      async (where, side, along) => {
        const item = (key: string): ReactElement => (
          <Grid.Item itemKey={key} location={side}>
            <div data-testid="neighbor" style={NEIGHBOR} />
          </Grid.Item>
        );
        for (const direction of DIRECTIONS) {
          const { unmount } = await renderThemed(
            <Host
              direction={direction}
              places={at(side, along)}
              stale={[1]}
              leading={where !== "after" && item("readout")}
              neighbor={where !== "before" ? side : undefined}
            />,
          );
          const indicator = rect(INDICATOR);
          for (const other of document.querySelectorAll(`${OTHER}, ${BODY}, ${NAME}`))
            expect(
              box.area(box.intersection(indicator, box.construct(other))),
              `a name along ${direction}, over ${other.outerHTML}`,
            ).toBeLessThan(1);
          await unmount();
        }
      },
    );
  });

  describe("without a name", () => {
    it("should go at the right of the body", async () => {
      await renderThemed(<Host name="" stale={[1]} />);
      expectBeside(BODY, "right");
    });

    it("should go at the left of the body when an item is on the right", async () => {
      await renderThemed(<Host name="" stale={[1]} neighbor="right" />);
      expectBeside(BODY, "left");
    });

    it("should go above the body when an item is on each side", async () => {
      const readout = (
        <Grid.Item itemKey="readout" location="left">
          <div style={NEIGHBOR} />
        </Grid.Item>
      );
      await renderThemed(
        <Host name="" stale={[1]} leading={readout} neighbor="right" />,
      );
      expectBeside(BODY, "top");
    });

    it("should move nothing when it comes", async () => {
      const { rerender } = await renderThemed(<Host name="" />);
      const before = rect(BODY);
      await rerender(<Host name="" stale={[1]} />);
      expect(rect(BODY)).toEqual(before);
    });
  });

  describe("with no channel", () => {
    const BADGE = `${INDICATOR} [role="img"]`;

    it.each<[string, string, location.Outer]>([
      ["PT-101", NAME, "left"],
      ["", BODY, "right"],
    ])('should go where a stale badge goes for the name "%s"', async (...args) => {
      const [name, target, side] = args;
      const { rerender } = await renderThemed(<Host name={name} stale={[1]} />);
      const stale = rect(BADGE);
      await rerender(<Host name={name} unset />);
      expect(document.querySelectorAll(BADGE)).toHaveLength(1);
      expect(el(BADGE).getAttribute("aria-label")).toBe("No channel set");
      expect(rect(BADGE)).toEqual(stale);
      expectBeside(target, side);
    });

    it("should be gray, and not the color of lost data", async () => {
      const { rerender } = await renderThemed(<Host unset />);
      const color = (): string => computed(el(BADGE), "color");
      const [r, g, b] = (color().match(/[\d.]+/g) ?? []).map(Number);
      expect(Math.max(r, g, b) - Math.min(r, g, b)).toBeLessThan(16);
      const unset = color();
      await rerender(<Host stale={[1]} />);
      expect(color()).not.toBe(unset);
    });
  });

  it.each(["PT-101", ""])(
    'should cover what is under it with the canvas color, with the name "%s"',
    async (name) => {
      await renderThemed(<Host name={name} stale={[1]} />);
      expect(computed(el(INDICATOR), "background-color")).toBe(
        resolve("var(--pluto-gray-l0)", "background-color"),
      );
      expect(rect(INDICATOR)).toEqual(rect(`${INDICATOR} .lyra-badge`));
    },
  );

  it("should let a press through the name in view mode", async () => {
    await renderThemed(<Host editable={false} stale={[1]} />);
    const { x, y } = box.center(rect(NAME));
    const hit = document.elementFromPoint(x, y);
    expect(hit?.closest(".pluto-symbol__label-item")).toBeNull();
  });

  it.each<[string, boolean]>([
    ["PT-101", true],
    ["PT-101", false],
    ["", true],
    ["", false],
  ])(
    'should take a click for its symbol: "%s", editable %s',
    async (name, editable) => {
      await renderThemed(<Host name={name} editable={editable} stale={[1]} />);
      const { x, y } = box.center(rect(INDICATOR));
      const hit = document.elementFromPoint(x, y);
      expect(hit?.closest(INDICATOR)).not.toBeNull();
      expect(hit?.closest('[data-id="n"]')).not.toBeNull();
    },
  );
});
