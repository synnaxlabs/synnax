// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Theming } from "@synnaxlabs/lyra/theming";
import { narrow, type xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { server } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Lines } from "@/schematic/edge/common/lines";
import { walls } from "@/schematic/edge/common/lines/walls";
import { GroupBox } from "@/schematic/node/groupBox";
import { createSynnaxWrapper } from "@/testutil";

const SynnaxWrapper = createSynnaxWrapper({ client: null });

const THEMES = [
  ["light", Theming.SYNNAX_LIGHT],
  ["dark", Theming.SYNNAX_DARK],
] as const;

const KINDS: schematic.WallKind[] = ["sealed", "shield", "enclosure", "scope"];
const PAINT = ["fill", "stroke", "stroke-width", "stroke-linecap"];

/** ORIGIN and DIMS place the container of each scene: its walls run near x 40 to 280
 * and y 40 to 200. */
const ORIGIN = { x: 40, y: 40 };
const DIMS = { width: 240, height: 160 };

const drawOf: Lines.DrawingProps["drawOf"] = (variant) =>
  variant === "pipe" ? "tube" : { dashed: true };

interface Path {
  key: string;
  points: xy.XY[];
  wire: boolean;
}

/**
 * PATHS pass through the walls of a scene: a straight pipe through both sides, a pipe
 * and a wire that bend to leave through the bottom, and two wires side by side that
 * leave through the top and share a mark.
 */
const PATHS: Path[] = [
  {
    key: "straight",
    wire: false,
    points: [
      { x: 0, y: 120 },
      { x: 320, y: 120 },
    ],
  },
  {
    key: "bent",
    wire: false,
    points: [
      { x: 80, y: 150 },
      { x: 110, y: 150 },
      { x: 110, y: 240 },
    ],
  },
  {
    key: "wire",
    wire: true,
    points: [
      { x: 180, y: 150 },
      { x: 200, y: 150 },
      { x: 200, y: 240 },
    ],
  },
  ...[150, 157.5].map((x, i) => ({
    key: `shared${i}`,
    wire: true,
    points: [
      { x, y: 100 },
      { x, y: 0 },
    ],
  })),
];

/** linesOf lays out PATHS through the wall of kind, with the outline it takes by
 * default. */
const linesOf = (kind: schematic.WallKind): Lines.Line[] => {
  const wall: schematic.Wall = {
    kind,
    outline: { type: "builtin", name: GroupBox.KIND_OUTLINES[kind] },
    dimensions: DIMS,
  };
  const through = walls.cross(PATHS, [
    { key: "c", kind, rings: GroupBox.boundaryOf(wall, ORIGIN) },
  ]);
  return PATHS.map(({ key, points, wire }) => ({
    key,
    points,
    bridges: [],
    gaps: [],
    variant: wire ? "electric" : "pipe",
    strokeWidth: 2,
    width: wire ? 1.5 : Lines.tubeWidth(2),
    tubular: !wire,
    labels: [],
    wallCrossings: through.get(key),
  }));
};

const Scene = ({ kind, zoom = 1 }: { kind: schematic.WallKind; zoom?: number }) => (
  <div
    className="scene"
    style={{ transform: `scale(${zoom})`, transformOrigin: "0 0", width: 360 }}
  >
    <svg width={360} height={280} overflow="visible">
      <Lines.Drawing lines={linesOf(kind)} drawOf={drawOf} />
    </svg>
  </div>
);

const renderIn = async (
  theme: (typeof THEMES)[number][1],
  element: ReactElement,
): Promise<{ container: HTMLElement; unmount: () => Promise<void> }> => {
  const { container, unmount } = await render(
    <SynnaxWrapper>
      <Theming.Provider theme={theme}>{element}</Theming.Provider>
    </SynnaxWrapper>,
  );
  return { container, unmount: async () => await unmount() };
};

const marksOf = (container: HTMLElement): SVGGElement[] =>
  Array.from(container.querySelectorAll<SVGGElement>(".pluto-lines__mark"));

const round = (value: number): number => Math.round(value * 100) / 100;

// A computed color has more digits than its math keeps the same on each platform.
const roundAll = (text: string): string =>
  text.replace(/\d+\.\d+/g, (n) => round(Number(n)).toString());

/** @returns the kind, the place, and each path with its computed paint of each mark. */
const fingerprint = (container: HTMLElement): string[][] =>
  marksOf(container).map((g) => [
    `${g.dataset.mark} ${g.getAttribute("transform")}`,
    ...Array.from(g.querySelectorAll("path"), (el) => {
      const style = getComputedStyle(el);
      return [
        el.getAttribute("d") ?? "",
        ...PAINT.map((p) => roundAll(style.getPropertyValue(p))),
      ].join(" | ");
    }),
  ]);

const sortKeys = (_: string, value: unknown): unknown =>
  narrow.isObject(value)
    ? Object.fromEntries(Object.entries(value).sort(([a], [b]) => (a < b ? -1 : 1)))
    : value;

describe("Wall crossings", () => {
  it("should draw the mark of each kind of wall as recorded", async () => {
    const record: Record<string, Record<string, string[][]>> = {};
    for (const [themeName, theme] of THEMES)
      for (const kind of KINDS) {
        const { container, unmount } = await renderIn(theme, <Scene kind={kind} />);
        await vi.waitFor(() =>
          expect(container.querySelector(".scene path")).not.toBeNull(),
        );
        record[kind] ??= {};
        record[kind][themeName] = fingerprint(container);
        await unmount();
      }
    expect(record.shield.dark).toEqual([]);
    expect(record.scope.dark).toEqual([]);
    await expect(`${JSON.stringify(record, sortKeys, 2)}\n`).toMatchFileSnapshot(
      `__snapshots__/marks.${server.browser}.json`,
    );
  });

  it.each([
    ["sealed", ["port", "port", "port", "feedthrough", "feedthrough"]],
    ["enclosure", ["port", "port", "port", "gland", "gland"]],
  ] as const)(
    "should mark a %s wall where its straight and bent lines leave",
    async (kind, marks) => {
      const { container } = await renderIn(Theming.SYNNAX_DARK, <Scene kind={kind} />);
      const found = marksOf(container).map((g) => g.dataset.mark);
      expect(found).toEqual(marks);
    },
  );

  it.each([0.5, 2, 3])(
    "should scale each mark with a zoom of %s and keep it on its crossing",
    async (zoom) => {
      const boxesOf = async (z: number): Promise<DOMRect[]> => {
        const { container, unmount } = await renderIn(
          Theming.SYNNAX_DARK,
          <Scene kind="sealed" zoom={z} />,
        );
        const origin = container.querySelector(".scene")!.getBoundingClientRect();
        const boxes = marksOf(container).map((g) => {
          const r = g.getBoundingClientRect();
          return new DOMRect(r.x - origin.x, r.y - origin.y, r.width, r.height);
        });
        await unmount();
        return boxes;
      };
      const base = await boxesOf(1);
      const zoomed = await boxesOf(zoom);
      expect(zoomed).toHaveLength(base.length);
      zoomed.forEach((r, i) => {
        const b = base[i];
        expect(r.x).toBeCloseTo(b.x * zoom, 0);
        expect(r.y).toBeCloseTo(b.y * zoom, 0);
        expect(r.width).toBeCloseTo(b.width * zoom, 0);
        expect(r.height).toBeCloseTo(b.height * zoom, 0);
      });
    },
  );

  it.each(
    GroupBox.OUTLINES.flatMap((outline) =>
      (["sealed", "scope"] as const).map((kind) => [outline, kind] as const),
    ),
  )(
    "should run the ring of the %s outline of a %s inside the wall it draws",
    (outline, kind) => {
      const dims = { width: 300, height: 180 };
      const { markup } = GroupBox.createOutlineSpec(outline, dims, kind).drawing;
      const host = document.createElement("div");
      host.innerHTML = markup;
      document.body.appendChild(host);
      try {
        const paths = Array.from(host.querySelectorAll<SVGPathElement>("path"));
        // A point in a gap of a scope's dashes still lies on its limit.
        paths.forEach((p) => p.removeAttribute("stroke-dasharray"));
        // The ground that a cabinet fills holds every point inside it, so it does not
        // count as wall.
        const filled = paths.filter((p) => {
          const fill = p.getAttribute("fill");
          return fill != null && fill !== "none" && fill !== "var(--pluto-gray-l0)";
        });
        const [ring] = GroupBox.boundaryOf({
          kind,
          outline: { type: "builtin", name: outline },
          dimensions: dims,
        });
        const missed = ring.points.filter((p) => {
          const at = new DOMPoint(p.x, p.y);
          return (
            !paths.some((el) => el.isPointInStroke(at)) &&
            !filled.some((el) => el.isPointInFill(at))
          );
        });
        expect(missed).toEqual([]);
      } finally {
        host.remove();
      }
    },
  );
});
