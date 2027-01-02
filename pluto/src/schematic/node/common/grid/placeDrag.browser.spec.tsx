// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { box, type location, xy } from "@synnaxlabs/x";
import { act, fireEvent } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import {
  type ComponentProps,
  type CSSProperties,
  type ReactElement,
  useState,
} from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { Keepout } from "@/schematic/keepout";
import { Grid } from "@/schematic/node/common/grid";

const BODY = { width: 90, height: 60 };
const SIZES: Record<string, CSSProperties> = {
  label: { width: 40, height: 14 },
  readout: { width: 52, height: 18 },
  control: { width: 30, height: 16 },
};
const KEYS = Object.keys(SIZES);
const EMPTY = schematic.placesZ.parse({});

// Gives each item a part beside it, such as the badge of a name.
const [BadgeContext, useBadge] = context.create<boolean>({
  defaultValue: false,
  displayName: "BadgeContext",
});

interface HostProps extends Partial<Grid.GridProps> {
  initial?: schematic.Places;
  zoom?: number;
  locked?: boolean;
  /** floating is the key of the item that floats while nobody placed it. */
  floating?: string;
  /** badges is true to give each item a part beside it. */
  badges?: boolean;
  store?: Keepout.Store;
  onChange?: (places: schematic.Places) => void;
}

const FLOAT = xy.construct(120, 80);
const FLOAT_STYLE: CSSProperties = {
  position: "absolute",
  left: FLOAT.x,
  top: FLOAT.y,
  width: 20,
  height: 20,
};

// A floating item puts itself on its spot, as the control icon does.
const Drawn = ({ id, style, ...rest }: ComponentProps<"div">): ReactElement => (
  <div
    {...rest}
    data-testid={id}
    style={{
      position: "relative",
      ...(Grid.useSlot().floating ? FLOAT_STYLE : SIZES[id ?? ""]),
      ...style,
    }}
  >
    {useBadge() && (
      <Grid.Beside>
        <div data-testid={`${id}-badge`} style={{ width: 10, height: 10 }} />
      </Grid.Beside>
    )}
  </div>
);

const Host = ({
  initial = EMPTY,
  zoom = 1,
  locked = false,
  floating,
  badges = false,
  store = Keepout.createStore(() => {}),
  onChange,
  ...rest
}: HostProps): ReactElement => {
  const [places, setPlaces] = useState(initial);
  return (
    <ReactFlowProvider
      initialNodes={[{ id: "n", position: xy.ZERO, data: {}, draggable: !locked }]}
    >
      <Keepout.Context value={store}>
        <BadgeContext value={badges}>
          <div style={{ transformOrigin: "0 0", transform: `scale(${zoom})` }}>
            <div
              data-id="n"
              className="react-flow__node"
              style={{ position: "absolute", left: 200, top: 150 }}
            >
              <Grid.Grid
                nodeKey="n"
                editable
                allowRotate={false}
                places={places}
                onPlacesChange={(next) => {
                  onChange?.(next.places);
                  setPlaces(next.places);
                }}
                {...rest}
              >
                {KEYS.map((key) => (
                  <Grid.Item
                    key={key}
                    itemKey={key}
                    location={key === "label" ? "top" : "bottom"}
                    floating={key === floating}
                  >
                    <Drawn id={key} />
                  </Grid.Item>
                ))}
                <div data-testid="body" style={BODY} />
              </Grid.Grid>
            </div>
          </div>
        </BadgeContext>
      </Keepout.Context>
    </ReactFlowProvider>
  );
};

const elementOf = (key: string): HTMLElement => {
  const el = document.querySelector<HTMLElement>(`[data-testid="${key}"]`);
  if (el == null) throw new Error(`no ${key}`);
  return el;
};

const boxOf = (key: string): box.Box => box.construct(elementOf(key));

const frame = async (): Promise<void> =>
  await act(async () => await new Promise((r) => requestAnimationFrame(() => r())));

/** rest waits until no item moves for a few frames. */
const rest = async (): Promise<void> => {
  const read = (): string => JSON.stringify(KEYS.map((key) => boxOf(key)));
  let last = read();
  for (let still = 0; still < 4;) {
    await frame();
    const next = read();
    still = next === last ? still + 1 : 0;
    last = next;
  }
};

interface Drag {
  move: (by: xy.XY, init?: PointerEventInit) => Promise<void>;
  release: () => void;
  /** drop releases the item and waits until every item rests. */
  drop: () => Promise<void>;
}

const press = (key: string): Drag => {
  const el = elementOf(key);
  const from = box.center(box.construct(el));
  let last: PointerEventInit = {};
  const send = (type: "pointerMove" | "pointerUp"): void => {
    fireEvent[type](el, last);
  };
  // Synthetic events have no pointer for the browser to capture.
  el.setPointerCapture = vi.fn();
  fireEvent.pointerDown(el, {
    button: 0,
    isPrimary: true,
    pointerId: 1,
    clientX: from.x,
    clientY: from.y,
  });
  return {
    move: async (by, init) => {
      last = { pointerId: 1, clientX: from.x + by.x, clientY: from.y + by.y, ...init };
      send("pointerMove");
      await frame();
    },
    release: () => send("pointerUp"),
    drop: async () => {
      send("pointerUp");
      await rest();
    },
  };
};

const expectAt = (actual: box.Box, expected: xy.XY, by: number = 1): void => {
  const at = box.topLeft(actual);
  expect(Math.abs(at.x - expected.x)).toBeLessThanOrEqual(by);
  expect(Math.abs(at.y - expected.y)).toBeLessThanOrEqual(by);
};

const placesOf = (input: z.input<typeof schematic.placesZ>): schematic.Places =>
  schematic.placesZ.parse(input);

const hint = (selector: string): SVGElement | null =>
  document.querySelector<SVGElement>(`.pluto-grid__hints ${selector}`);

const landing = (): box.Box => {
  const shown = hint("rect");
  if (shown == null) throw new Error("no landing place");
  return box.construct(shown);
};

const itemOf = (places: schematic.Places, item: string) =>
  places.items.find((i) => i.item === item);

const lastOf = (onChange: ReturnType<typeof vi.fn>): schematic.Places =>
  onChange.mock.lastCall?.[0] as schematic.Places;

const LAYOUTS: Record<string, schematic.Places> = {
  untouched: EMPTY,
  "side by side on the right": placesOf({
    items: [
      { item: "readout", side: "right" },
      { item: "control", side: "right" },
    ],
  }),
  "a stack on the left at the end": placesOf({
    items: [
      { item: "readout", side: "left" },
      { item: "control", side: "left" },
    ],
    sides: [{ side: "left", direction: "y", align: "end" }],
  }),
  "every item on top at the start": placesOf({
    items: [
      { item: "control", side: "top" },
      { item: "label", side: "top" },
      { item: "readout", side: "top" },
    ],
    sides: [{ side: "top", direction: "x", align: "start" }],
  }),
};

const askForLessMotion = (): void => {
  const matchMedia = window.matchMedia.bind(window);
  vi.spyOn(window, "matchMedia").mockImplementation((query) =>
    query.includes("prefers-reduced-motion")
      ? Object.assign(new EventTarget() as MediaQueryList, { matches: true })
      : matchMedia(query),
  );
};

const TARGETS: [string, xy.XY][] = [
  ["far above", { x: 0, y: -90 }],
  ["above and to the left", { x: -70, y: -60 }],
  ["to the right", { x: 120, y: 0 }],
  ["to the left", { x: -130, y: 20 }],
  ["far below", { x: 0, y: 140 }],
  ["below and to the right", { x: 60, y: 120 }],
];

describe("Grid place drag", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  describe.each(Object.entries(LAYOUTS))("with %s", (_, initial) => {
    beforeEach(askForLessMotion);

    describe.each(KEYS)("the %s", (key) => {
      const others = KEYS.filter((k) => k !== key);
      const badgeOf = (k: string): box.Box => boxOf(`${k}-badge`);

      it.each(TARGETS)("should show how everything lands, %s", async (_, by) => {
        await renderThemed(<Host initial={initial} badges />);
        const drag = press(key);
        await drag.move(by);
        await rest();
        const middle = box.center(landing());
        const still = others.flatMap((k) => [boxOf(k), badgeOf(k)]);
        const beside = xy.sub(box.center(badgeOf(key)), box.center(boxOf(key)));
        // No dot covers what stays, or lies in the landing place.
        const dots = [...document.querySelectorAll(".pluto-grid__hints circle")].map(
          (dot) => box.center(box.construct(dot)),
        );
        expect(dots.length).toBeGreaterThan(3);
        for (const taken of [...still, landing()])
          expect(dots.filter((dot) => box.contains(taken, dot))).toEqual([]);

        await drag.drop();
        expect(xy.distance(box.center(boxOf(key)), middle)).toBeLessThan(2);
        // The others made room during the drag, so the drop moves none of them.
        for (const [i, b] of others.flatMap((k) => [boxOf(k), badgeOf(k)]).entries())
          expectAt(b, box.topLeft(still[i]));
        const landed = xy.sub(box.center(badgeOf(key)), box.center(boxOf(key)));
        expect(xy.distance(landed, beside)).toBeLessThan(1);
        // Nothing covers another item or the body.
        const all = ["body", ...KEYS].map(boxOf);
        for (const [i, a] of [...all, ...KEYS.map(badgeOf)].entries())
          for (const [k, b] of all.entries()) {
            if (i === k) continue;
            const over = box.intersection(a, b);
            expect(Math.min(box.width(over), box.height(over))).toBeLessThan(0.5);
          }
      });
    });
  });

  describe.each(["left", "right"] as const)("beside a scale on the %s", (side) => {
    const out = side === "left" ? -1 : 1;
    it.each<[string, xy.XY, schematic.SideLayout[]]>([
      ["past", { x: 123 * out, y: -50 }, []],
      ["over", { x: 76 * out, y: -98 }, [{ side, direction: "y", align: "start" }]],
      ["under", { x: 76 * out, y: -2 }, [{ side, direction: "y", align: "end" }]],
    ])("should drop an item %s it, where the hint shows", async (_, by, sides) => {
      const onChange = vi.fn();
      const scale = { side, gap: 5, width: 36 };
      await renderThemed(<Host scale={scale} onChange={onChange} />);
      const drag = press("readout");
      await drag.move(by);
      const middle = box.center(landing());
      await drag.drop();
      const landed = boxOf("readout");
      expect(xy.distance(box.center(landed), middle)).toBeLessThan(2);
      expect(itemOf(lastOf(onChange), "readout")?.side).toBe(side);
      expect(lastOf(onChange).sides).toEqual(sides);
      const room = document.querySelector(`.${Keepout.SCALE_CLASS}`);
      if (room == null) throw new Error("no room for the scale");
      for (const other of [boxOf("body"), box.construct(room)]) {
        const over = box.intersection(landed, other);
        expect(Math.min(box.width(over), box.height(over))).toBeLessThan(0.5);
      }
    });
  });

  it("should swap two items as the held one passes the other", async () => {
    const onChange = vi.fn();
    const initial = placesOf({
      items: [
        { item: "label", side: "right" },
        { item: "readout", side: "right" },
      ],
      sides: [{ side: "right", direction: "y", align: "center" }],
    });
    await renderThemed(<Host initial={initial} onChange={onChange} />);
    const over = (): boolean => box.top(boxOf("label")) < box.top(boxOf("readout"));
    const apart = box.top(boxOf("readout")) - box.top(boxOf("label"));
    const drag = press("label");
    const readout = box.topLeft(boxOf("readout"));
    await drag.move({ x: 0, y: 0.3 * apart });
    await rest();
    expectAt(boxOf("readout"), readout);
    await drag.move({ x: 0, y: apart });
    await rest();
    expect(over()).toBe(false);
    expect(box.top(boxOf("readout"))).toBeLessThan(readout.y - 5);
    await drag.drop();
    expect(over()).toBe(false);
    expect(lastOf(onChange).items.map(({ item }) => item)).toEqual([
      "readout",
      "label",
    ]);
  });

  it("should move the others at once for a person who asked for less motion", async () => {
    askForLessMotion();
    await renderThemed(<Host />);
    const drag = press("label");
    await drag.move({ x: 0, y: 140 });
    await frame();
    const readout = box.topLeft(boxOf("readout"));
    await rest();
    expectAt(boxOf("readout"), readout, 0);
    await drag.drop();
  });

  it("should measure the items for the lines only while they rest", async () => {
    const store = Keepout.createStore(() => {});
    const all = (): string => JSON.stringify(KEYS.map((key) => boxOf(key)));
    await renderThemed(<Host store={store} />);
    await rest();
    const start = all();
    const reads: string[] = [];
    vi.spyOn(store, "report").mockImplementation(() => {
      reads.push(all());
    });
    const drag = press("label");
    await drag.move({ x: 0, y: 140 });
    await rest();
    expect(reads).toEqual([]);
    await drag.drop();
    expect(all()).not.toEqual(start);
    expect(reads.length).toBeGreaterThan(0);
    expect(new Set(reads)).toEqual(new Set([all()]));
  });

  it("should take a new drag while the items of the last one still move", async () => {
    const onChange = vi.fn();
    await renderThemed(<Host onChange={onChange} />);
    const first = press("label");
    await first.move({ x: 0, y: 140 });
    first.release();
    const second = press("readout");
    await second.move({ x: 120, y: -40 });
    const middle = box.center(landing());
    await second.drop();
    expect(xy.distance(box.center(boxOf("readout")), middle)).toBeLessThan(2);
    expect(itemOf(lastOf(onChange), "label")?.side).toBe("bottom");
    expect(itemOf(lastOf(onChange), "readout")?.side).toBe("right");
    for (const key of KEYS) expect(elementOf(key).style.transform).toBe("");
  });

  it("should let a person select the text of an item only while they edit it", async () => {
    await renderThemed(<Host />);
    const label = elementOf("label");
    expect(getComputedStyle(label).userSelect).toBe("none");
    expect(getComputedStyle(label).cursor).toBe("grab");
    const text = label.appendChild(document.createElement("p"));
    expect(getComputedStyle(text).cursor).toBe("grab");
    text.setAttribute("contenteditable", "true");
    expect(getComputedStyle(text).userSelect).toBe("text");
    expect(getComputedStyle(text).cursor).toBe("text");
  });

  it("should follow the pointer and show each free place", async () => {
    await renderThemed(<Host />);
    const from = box.topLeft(boxOf("label"));
    const drag = press("label");
    await drag.move({ x: 33, y: -21 });
    expectAt(boxOf("label"), xy.translate(from, { x: 33, y: -21 }));
    expect(
      document.querySelectorAll(".pluto-grid__hints circle").length,
    ).toBeGreaterThan(5);
    await drag.drop();
    expect(document.querySelector(".pluto-grid__hints")).toBeNull();
  });

  it.each([0.5, 1, 2])(
    "should leave an item where the pointer drops it with Cmd held, at zoom %s",
    async (zoom) => {
      const onChange = vi.fn();
      await renderThemed(<Host zoom={zoom} onChange={onChange} />);
      const from = box.topLeft(boxOf("readout"));
      const drag = press("readout");
      const by = { x: 74, y: -31 };
      await drag.move(by, { metaKey: true });
      expect(document.querySelector(".pluto-grid__hints")).toBeNull();
      await drag.drop();
      expectAt(boxOf("readout"), xy.translate(from, by), Math.max(1, zoom));
      expect(onChange).toHaveBeenCalledOnce();
      expect(itemOf(lastOf(onChange), "readout")?.nudge).not.toEqual(xy.ZERO);
    },
  );

  it("should clear the nudge on a drag with no key held", async () => {
    const onChange = vi.fn();
    const initial = placesOf({
      items: [{ item: "label", side: "top", nudge: { x: 30, y: -20 } }],
    });
    await renderThemed(<Host initial={initial} onChange={onChange} />);
    const drag = press("label");
    await drag.move({ x: -28, y: 18 });
    await drag.drop();
    expect(itemOf(lastOf(onChange), "label")).toEqual({
      item: "label",
      side: "top",
      nudge: xy.ZERO,
    });
  });

  it("should store a stack or side by side by the side of the item that the drop is on", async () => {
    const onChange = vi.fn();
    const initial = placesOf({ items: [{ item: "readout", side: "right" }] });
    const { unmount } = await renderThemed(
      <Host initial={initial} onChange={onChange} />,
    );
    const to = (at: xy.XY): xy.XY => {
      const label = box.center(boxOf("label"));
      const readout = box.center(boxOf("readout"));
      return { x: readout.x + at.x - label.x, y: readout.y + at.y - label.y };
    };
    let drag = press("label");
    await drag.move(to({ x: 0, y: 20 }));
    await drag.drop();
    expect(lastOf(onChange)).toMatchObject({
      items: [{ item: "readout" }, { item: "label", side: "right" }],
      sides: [{ side: "right", direction: "y", align: "center" }],
    });
    await unmount();
    await renderThemed(<Host initial={initial} onChange={onChange} />);
    drag = press("label");
    await drag.move(to({ x: 50, y: 0 }));
    await drag.drop();
    // Side by side is the start layout of a side beside the body.
    expect(lastOf(onChange)).toMatchObject({
      items: [{ item: "readout" }, { item: "label", side: "right" }],
      sides: [],
    });
  });

  it("should put the item back on Escape, and store nothing", async () => {
    const onChange = vi.fn();
    await renderThemed(<Host onChange={onChange} />);
    const from = KEYS.map((key) => box.topLeft(boxOf(key)));
    const outside = vi.fn();
    window.addEventListener("keydown", outside);
    const drag = press("label");
    await drag.move({ x: 80, y: 40 });
    fireEvent.keyDown(elementOf("label"), { key: "Escape" });
    await rest();
    for (const [i, key] of KEYS.entries()) expectAt(boxOf(key), from[i]);
    await drag.move({ x: 90, y: 40 });
    await drag.drop();
    window.removeEventListener("keydown", outside);
    for (const [i, key] of KEYS.entries()) expectAt(boxOf(key), from[i]);
    expect(onChange).not.toHaveBeenCalled();
    expect(outside).not.toHaveBeenCalled();
  });

  it("should show and hide the places as Cmd goes up and down", async () => {
    await renderThemed(<Host />);
    const drag = press("label");
    await drag.move({ x: 60, y: 10 });
    expect(hint("circle")).not.toBeNull();
    fireEvent.keyDown(elementOf("label"), { key: "Meta", metaKey: true });
    await frame();
    expect(hint("circle")).toBeNull();
    fireEvent.keyUp(elementOf("label"), { key: "Meta", metaKey: false });
    await frame();
    expect(hint("circle")).not.toBeNull();
    await drag.drop();
  });

  it("should store nothing for a click or a drop on the same place", async () => {
    const onChange = vi.fn();
    const initial = placesOf({ items: [{ item: "label", side: "top" }] });
    await renderThemed(<Host initial={initial} onChange={onChange} />);
    await press("label").drop();
    const drag = press("label");
    await drag.move({ x: 1, y: 5 });
    await drag.drop();
    expect(onChange).not.toHaveBeenCalled();
  });

  it.each(["left", "top", "right", "bottom"] as location.Outer[])(
    "should land on the same screen place on a body turned to the %s",
    async (orientation) => {
      await renderThemed(<Host allowRotate mirrored orientation={orientation} />);
      const from = box.topLeft(boxOf("label"));
      const drag = press("label");
      await drag.move({ x: 90, y: 25 }, { metaKey: true });
      await drag.drop();
      expectAt(boxOf("label"), xy.translate(from, { x: 90, y: 25 }));
    },
  );

  describe("a floating item", () => {
    const start = async () => {
      const onChange = vi.fn();
      await renderThemed(<Host floating="control" onChange={onChange} />);
      return { onChange, at: box.topLeft(boxOf("control")), readout: boxOf("readout") };
    };

    it("should follow the pointer and take a side on the drop", async () => {
      const { onChange, at, readout } = await start();
      const drag = press("control");
      await drag.move({ x: -150, y: -60 });
      expectAt(boxOf("control"), { x: at.x - 150, y: at.y - 60 });
      expect(hint("rect")).not.toBeNull();
      await drag.drop();
      expect(itemOf(lastOf(onChange), "control")?.side).toBe("left");
      expectAt(boxOf("readout"), box.topLeft(readout));
    });

    it("should go back to its spot on Escape, and store nothing", async () => {
      const { onChange, at } = await start();
      const drag = press("control");
      await drag.move({ x: -150, y: -60 });
      fireEvent.keyDown(window, { key: "Escape", code: "Escape" });
      await rest();
      expectAt(boxOf("control"), at);
      await drag.drop();
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should hide while another item moves, and stay on its spot", async () => {
      const { onChange, at } = await start();
      const visibility = (): string =>
        getComputedStyle(elementOf("control")).visibility;
      const drag = press("readout");
      await drag.move({ x: 120, y: -40 });
      expect(visibility()).toBe("hidden");
      await drag.drop();
      expect(visibility()).toBe("visible");
      expect(itemOf(lastOf(onChange), "readout")?.side).toBe("right");
      expect(itemOf(lastOf(onChange), "control")).toBeUndefined();
      expectAt(boxOf("control"), at);
    });
  });

  it("should store nothing when the symbol goes during a drag", async () => {
    const onChange = vi.fn();
    const { unmount } = await renderThemed(<Host onChange={onChange} />);
    const drag = press("label");
    await drag.move({ x: 90, y: 40 }, { metaKey: true });
    await unmount();
    fireEvent.pointerUp(window, { pointerId: 1, clientX: 400, clientY: 300 });
    expect(onChange).not.toHaveBeenCalled();
  });

  it.each([
    ["the grid is not editable", { editable: false }],
    ["the symbol is locked", { locked: true }],
  ])("should not drag while %s", async (_, props) => {
    const onChange = vi.fn();
    await renderThemed(<Host {...props} onChange={onChange} />);
    const from = box.topLeft(boxOf("label"));
    const drag = press("label");
    await drag.move({ x: 60, y: 60 });
    expectAt(boxOf("label"), from);
    await drag.drop();
    expect(onChange).not.toHaveBeenCalled();
  });
});
