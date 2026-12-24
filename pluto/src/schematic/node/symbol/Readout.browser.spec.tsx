// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";
import "@xyflow/react/dist/base.css";

import { type channel, DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Component } from "@synnaxlabs/lyra/component";
import { Haul } from "@synnaxlabs/lyra/haul";
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { box, id, location, scale, uuid, xy } from "@synnaxlabs/x";
import { act, fireEvent } from "@testing-library/react";
import { ReactFlow } from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import type { aether } from "@/aether/aether";
import { Node } from "@/schematic/node";
import { Places } from "@/schematic/node/common/places";
import { createChannelTelem } from "@/schematic/node/testutil";
import { controlTest } from "@/telem/control/aether/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";
import { Value } from "@/vis/value";
import { value } from "@/vis/value/aether";

// The readout calls the real hook once in each of its renders, so its calls count them.
vi.mock("@/vis/value/use", { spy: true });

const renders = (): number => vi.mocked(Value.use).mock.calls.length;

// The Core holds the names of the states of a built-in valve.
const client = createTestClient();

const createChannel = async (): Promise<channel.Key> =>
  (
    await client.channels.create({
      name: `readout_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    })
  ).key;

// A symbol shows a deleted badge once the Core answers that it does not hold a channel,
// which moves the readout in the middle of a spec. So these channels exist.
const READING = await createChannel();
const COMMAND = await createChannel();

const LAYOUT: Parameters<value.Value["layout"]>[0] = {
  region: box.ZERO,
  canvases: ["upper2d"],
  pointer: null,
  viewportScale: scale.XY.IDENTITY,
};

type Config = Omit<z.input<typeof schematic.symbolNodeConfigZ>, "variant">;

const active = (extra: Partial<z.input<typeof schematic.stateBindingZ>> = {}) => ({
  key: "active",
  source: { type: "channel" as const, key: READING },
  ...extra,
});

const rate = (extra: Partial<z.input<typeof schematic.stateBindingZ>> = {}) => ({
  key: "rate",
  source: { type: "channel" as const, key: READING },
  ...extra,
});

interface SymbolProps {
  config: Config;
  position?: { x: number; y: number };
  selected?: boolean;
}

// setup renders a symbol in a diagram. drawn returns what the worker draws in its
// readout, region the box that it draws in, and slot the box that the text must sit in,
// all in diagram units.
const setup = async (initial: SymbolProps, readings: Record<number, number> = {}) => {
  let drawn = (): ReturnType<value.Value["layout"]> => null;
  let region = (): box.Box => box.ZERO;
  let updates = 0;
  class Probe extends value.Value {
    override afterUpdate(ctx: aether.Context): void {
      super.afterUpdate(ctx);
      if (!this.key.endsWith("-readout")) return;
      drawn = () => this.layout(LAYOUT);
      region = () => this.box;
      updates++;
    }
  }
  const { factory, sources } = createChannelTelem(readings);
  const Wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: {
      ...symbolNode.REGISTRY,
      ...controlTest.createRegistry(),
      [value.Value.TYPE]: Probe,
    },
    telemFactories: [factory],
    renderContext: canvasTest.record(),
  });
  const onConfigChange = vi.fn();
  const Symbol = ({
    id,
    data,
    selected,
  }: {
    id: string;
    data: { config: Config };
    selected: boolean;
  }) => (
    <Node.REGISTRY.symbol.Node
      nodeKey={id}
      selected={selected}
      name=""
      onNameChange={() => {}}
      onConfigChange={onConfigChange}
      config={schematic.symbolNodeConfigZ.parse({ variant: "symbol", ...data.config })}
    />
  );
  const nodeTypes = { symbol: Symbol };
  const Diagram = ({
    config,
    position = { x: 100, y: 40 },
    selected = false,
  }: SymbolProps) => (
    <Wrapper>
      <Haul.Provider>
        <Node.Custom.MotionProvider>
          <div style={{ width: 600, height: 400 }}>
            <ReactFlow
              nodes={[
                { id: "s1", type: "symbol", position, selected, data: { config } },
              ]}
              nodeTypes={nodeTypes}
            />
          </div>
        </Node.Custom.MotionProvider>
      </Haul.Provider>
    </Wrapper>
  );
  const el: ReactElement = <Diagram {...initial} />;
  const { container, rerender } = await renderThemed(el);
  const find = (selector: string) => container.querySelector<HTMLElement>(selector);
  return {
    find,
    onConfigChange,
    sources,
    updates: () => updates,
    update: async (props: SymbolProps) => await rerender(<Diagram {...props} />),
    drawn: () => drawn(),
    region: () => region(),
    readout: () => find(".pluto-symbol__readout"),
    units: () => find(".pluto-readout__units")?.textContent,
    // The recording canvas measures the units narrower than the page draws them, so
    // this reads the width that the number asks for.
    asked: () => parseFloat(find(".pluto-readout__reading")?.style.minWidth ?? ""),
    side: () =>
      ["top", "right", "bottom", "left"].find(
        (loc) =>
          find(".pluto-symbol__readout")?.closest(
            `.pluto-grid__item.lyra--location-${loc}`,
          ) != null,
      ),
    slot: (): box.Box => {
      const origin = box.topLeft(box.construct(find(".react-flow__viewport")!));
      const b = box.construct(find(".pluto-symbol__readout")!);
      return box.translate(b, { x: -origin.x, y: -origin.y });
    },
  };
};

type Setup = Awaited<ReturnType<typeof setup>>;

type PlacesInput = z.input<typeof schematic.placesZ>;

const placed = (side: location.Outer): schematic.Places =>
  schematic.placesZ.parse({ items: [{ item: "readout", side }] });

// dragTo drags the readout of a selected symbol to the middle of a side of its body.
const dragTo = async (s: Setup, to: location.Outer): Promise<void> => {
  const item = await vi.waitFor(() => {
    const el = s.find("[data-grid-item=readout]");
    if (el == null) throw new Error("the readout cannot be dragged yet");
    return el;
  });
  const body = box.construct(s.find(".pluto-drag-handle") ?? box.ZERO);
  const from = box.center(box.construct(item));
  const reach = { x: box.width(body) / 2 + 20, y: box.height(body) / 2 + 20 };
  const way = {
    left: { x: -1, y: 0 },
    right: { x: 1, y: 0 },
    top: { x: 0, y: -1 },
    bottom: { x: 0, y: 1 },
  }[to];
  const target = xy.translate(box.center(body), {
    x: way.x * reach.x,
    y: way.y * reach.y,
  });
  // Synthetic events have no pointer for the browser to capture.
  item.setPointerCapture = vi.fn();
  const at = ({ x, y }: xy.XY) => ({ pointerId: 1, clientX: x, clientY: y });
  fireEvent.pointerDown(item, { button: 0, isPrimary: true, ...at(from) });
  fireEvent.pointerMove(item, at(target));
  await act(
    async () =>
      await new Promise<void>((resolve) => requestAnimationFrame(() => resolve())),
  );
  fireEvent.pointerUp(item, at(target));
};

// A name shows on the page, and the canvas draws nothing for it.
const expectWord = async ({ readout }: Setup, word: string): Promise<void> =>
  await expect.poll(() => readout()?.textContent).toBe(word);

const expectNumber = async ({ drawn }: Setup, number: string): Promise<void> =>
  await expect.poll(() => drawn()?.text).toBe(number);

// The number of a readout sits in its box.
const expectInside = async ({ drawn, region, slot }: Setup): Promise<void> =>
  await vi.waitFor(() => {
    const at = drawn()?.position;
    expect(at).toBeDefined();
    expect(box.contains(slot(), at!)).toBe(true);
    // The worker centers the text on the height of its region.
    expect(box.center(region()).y).toBeCloseTo(box.center(slot()).y, 0);
  });

const valve = (name = "valve", config: Partial<Config> = {}): SymbolProps => ({
  config: { spec: { type: "builtin", name }, states: [active()], ...config },
});

// A valve shows the number of an exact match that names no state.
const NO_STATE = 3;
const unmatched = (name = "valve", config: Partial<Config> = {}): SymbolProps =>
  valve(name, {
    states: [active({ match: { type: "exact" }, precision: 1 })],
    ...config,
  });

describe("Readout", () => {
  describe("word", () => {
    it.each([
      ["valve", 1, "Open"],
      ["valve", 0, "Closed"],
      ["normally_open_solenoid_valve", 1, "Closed"],
      ["normally_open_solenoid_valve", 0, "Open"],
    ])("should show %s at %d as %s", async (name, reading, word) => {
      await expectWord(await setup(valve(name), { [READING]: reading }), word);
    });

    it("should name a state from an enumeration that the node picks", async () => {
      const { key: enumeration } = await client.enumerations.create({
        name: `Vent ${id.create()}`,
        entries: [
          { key: uuid.create(), name: "Isolated", value: 0 },
          { key: uuid.create(), name: "Venting", value: 1 },
        ],
      });
      const s = await setup(valve("valve", { states: [active({ enumeration })] }), {
        [READING]: 1,
      });
      await expectWord(s, "Venting");
    });

    it("should name each entry of a four entry enumeration that reads exact values", async () => {
      const { key: enumeration } = await client.enumerations.create({
        name: `Position ${id.create()}`,
        entries: [0, 1, 2, 3].map((value) => ({
          key: uuid.create(),
          name: `Position ${value}`,
          value,
        })),
      });
      const props = valve("valve", {
        states: [active({ enumeration, match: { type: "exact" } })],
      });
      const s = await setup(props, { [READING]: 3 });
      await expectWord(s, "Position 3");
      s.sources.get(READING)?.setValue(2);
      await expectWord(s, "Position 2");
    });

    it("should follow the channel", async () => {
      const s = await setup(valve(), { [READING]: 0 });
      await expectWord(s, "Closed");
      s.sources.get(READING)?.setValue(1);
      await expectWord(s, "Open");
    });

    it("should fit the longest name, and keep that width as the word changes", async () => {
      const { key: enumeration } = await client.enumerations.create({
        name: `Vent ${id.create()}`,
        entries: [
          { key: uuid.create(), name: "Off", value: 0 },
          { key: uuid.create(), name: "Open (manual) / é_1", value: 1 },
        ],
      });
      const s = await setup(valve("valve", { states: [active({ enumeration })] }), {
        [READING]: 0,
      });
      await expectWord(s, "Off");
      const { width } = s.readout()!.getBoundingClientRect();
      s.sources.get(READING)?.setValue(1);
      await expectWord(s, "Open (manual) / é_1");
      expect(s.readout()!.getBoundingClientRect().width).toBe(width);
      expect(s.find(".pluto-readout__content .lyra-text")!.clientWidth).toBeLessThan(
        width,
      );
      const other = await setup(valve(), { [READING]: 0 });
      await expectWord(other, "Closed");
      expect(other.readout()!.getBoundingClientRect().width).toBeLessThan(width);
    });

    it("should name an entry that has no name by its value", async () => {
      const { key: enumeration } = await client.enumerations.create({
        name: `Vent ${id.create()}`,
        entries: [{ key: uuid.create(), name: "", value: 1 }],
      });
      const s = await setup(valve("valve", { states: [active({ enumeration })] }), {
        [READING]: 1,
      });
      await expectWord(s, "Option 1");
    });

    it("should show the dashes with no data, never the state at rest", async () => {
      const s = await setup(valve());
      await vi.waitFor(() =>
        expect(s.find(".pluto-readout__names")?.dataset.names).toContain("Closed"),
      );
      expect(s.readout()?.textContent).toBe("--");
      expect(s.drawn()).toBeNull();
    });

    it("should show the dashes in gray l9 and the word in gray l11", async () => {
      const s = await setup(valve());
      await expectWord(s, "--");
      const word = (): Element => s.find(".pluto-readout__content .lyra-text")!;
      expect(computed(word(), "color")).toBe(resolve("var(--pluto-gray-l9)"));
      s.sources.get(READING)?.setValue(1);
      await expectWord(s, "Open");
      expect(computed(word(), "color")).toBe(resolve("var(--pluto-gray-l11)"));
    });

    it("should sit in the box of a new readout, with the word at its level", async () => {
      const s = await setup(valve(), { [READING]: 1 });
      await expectWord(s, "Open");
      expect(s.readout()!.getBoundingClientRect().height).toBe(
        Component.HEIGHTS.medium,
      );
      const word = s.find(".pluto-readout__content .lyra-text")!;
      expect(computed(word, "font-size")).toBe(
        resolve("var(--pluto-h4-size)", "font-size"),
      );
      expect(computed(word, "font-weight")).toBe(
        resolve("var(--pluto-h4-weight)", "font-weight"),
      );
    });

    it("should show the number when an exact match names no state", async () => {
      const s = await setup(unmatched(), { [READING]: NO_STATE });
      await expectNumber(s, "3.0");
      expect(s.readout()?.textContent).toBe("");
    });

    it("should draw a number that names no state in the middle", async () => {
      const s = await setup(unmatched(), { [READING]: NO_STATE });
      await expectNumber(s, "3.0");
      await vi.waitFor(() => {
        const inner = box.center(s.drawn()!.box);
        expect(inner.x).toBeCloseTo(box.center(s.slot()).x, 0);
      });
    });

    it("should widen for the number, never narrower than its names", async () => {
      const s = await setup(unmatched(), { [READING]: 1 });
      await expectWord(s, "Open");
      const { width } = s.readout()!.getBoundingClientRect();
      s.sources.get(READING)?.setValue(NO_STATE);
      await expectNumber(s, "3.0");
      expect(s.readout()!.getBoundingClientRect().width).toBe(width);
      s.sources.get(READING)?.setValue(1234567890);
      await expect
        .poll(() => s.readout()!.getBoundingClientRect().width)
        .toBeGreaterThan(width);
    });

    it("should mount nothing on the canvas for a word", async () => {
      const s = await setup(valve(), { [READING]: 0 });
      await expectWord(s, "Closed");
      const before = renders();
      for (const v of [0.1, 0.2, 0.3]) s.sources.get(READING)?.setValue(v);
      s.sources.get(READING)?.setValue(1);
      await expectWord(s, "Open");
      expect(renders()).toBe(before);
      expect(s.updates()).toBe(0);
    });
  });

  describe("rate", () => {
    const pump = (extra: Parameters<typeof rate>[0] = {}): SymbolProps => ({
      config: { spec: { type: "builtin", name: "pump" }, states: [rate(extra)] },
    });

    it("should show a pump's rate as a percent by default", async () => {
      const s = await setup(pump(), { [READING]: 62.5 });
      await expectNumber(s, "62.50");
      expect(s.units()).toBe("%");
    });

    it("should show the dashes with no data", async () => {
      await expectNumber(await setup(pump()), "--");
    });

    it("should draw a new rate with no render", async () => {
      const s = await setup(pump(), { [READING]: 10 });
      await expectNumber(s, "10.00");
      await expectInside(s);
      // The box takes the width that the number asks for a frame later, with a render.
      await vi.waitFor(() => expect(box.width(s.region())).toBeCloseTo(s.asked()));
      // The first sample renders the symbol once, as it then has data.
      s.sources.get(READING)?.setValue(15);
      await expectNumber(s, "15.00");
      const before = renders();
      for (const v of [20, 30, 40]) {
        s.sources.get(READING)?.setValue(v);
        await expectNumber(s, `${v}.00`);
      }
      expect(renders()).toBe(before);
    });

    it("should keep its width over the range of a percent", async () => {
      const s = await setup(pump(), { [READING]: 1 });
      await expectNumber(s, "1.00");
      await expectInside(s);
      const width = s.asked();
      expect(width).toBeGreaterThan(0);
      // The box takes a new width a frame after the number that needs it.
      for (const v of [100, 99.99, 100]) {
        s.sources.get(READING)?.setValue(v);
        await expectNumber(s, v.toFixed(2));
        await new Promise(requestAnimationFrame);
      }
      expect(s.asked()).toBe(width);
    });

    it("should show no unit for a range that is not a percent", async () => {
      const s = await setup(pump({ bounds: { lower: 0, upper: 3600 } }), {
        [READING]: 1800,
      });
      await expectNumber(s, "1800.00");
      expect(s.units()).toBeUndefined();
    });

    it("should show the stored units, precision, and notation", async () => {
      const s = await setup(
        pump({
          bounds: { lower: 0, upper: 3600 },
          units: "rpm",
          precision: 0,
          notation: "standard",
        }),
        { [READING]: 1800 },
      );
      await expectNumber(s, "1800");
      expect(s.units()).toBe("rpm");
    });
  });

  describe("shown", () => {
    it("should hide when the node hides it", async () => {
      const s = await setup(valve("valve", { readout: { hidden: true } }));
      await vi.waitFor(() => expect(s.find("svg")).not.toBeNull());
      expect(s.readout()).toBeNull();
    });

    it.each([
      ["a valve with no binding", valve("valve", { states: [] })],
      [
        "a valve with only a command",
        valve("valve", {
          states: [active({ source: { type: "channel", command: COMMAND } })],
        }),
      ],
      [
        "a valve with a local state",
        valve("valve", { states: [active({ source: { type: "local", value: 1 } })] }),
      ],
      ["a regulator", valve("regulator")],
      [
        "a pump with only an active state",
        { config: { spec: { type: "builtin", name: "pump" }, states: [active()] } },
      ],
    ] as [string, SymbolProps][])("should hide on %s", async (_, props) => {
      const s = await setup(props, { [READING]: 1 });
      await vi.waitFor(() => expect(s.find("svg")).not.toBeNull());
      expect(s.readout()).toBeNull();
    });

    it.each([
      ["an on/off pump", "pump", "Running"],
      ["a switch", "switch", "On"],
      ["a contact", "process_switch", "On"],
      ["a light", "light", "On"],
    ])("should hide the state of %s until the node shows it", async (_, name, word) => {
      const props = (readout: Config["readout"]): SymbolProps => ({
        config: { spec: { type: "builtin", name }, states: [active()], readout },
      });
      const s = await setup(props({}), { [READING]: 1 });
      await vi.waitFor(() => expect(s.find("svg")).not.toBeNull());
      expect(s.readout()).toBeNull();
      await s.update(props({ hidden: false }));
      await expectWord(s, word);
    });

    it("should show the rate of a pump that reads its state and its rate", async () => {
      const s = await setup(
        {
          config: {
            spec: { type: "builtin", name: "pump" },
            states: [active(), rate()],
          },
        },
        { [READING]: 1 },
      );
      await expectNumber(s, "1.00");
      expect(s.units()).toBe("%");
    });

    it("should hide the state of a custom symbol unless the node shows it", async () => {
      const { key: enumeration } = await client.enumerations.create({
        name: `Mode ${id.create()}`,
        entries: [
          { key: uuid.create(), name: "Idle", value: 0 },
          { key: uuid.create(), name: "Purge", value: 1 },
        ],
      });
      const { key } = await client.schematics.symbols.create({
        name: `Mode ${id.create()}`,
        data: schematic.symbol.specZ.parse({
          drawing: { type: "svg", markup: "<svg viewBox='0 0 10 10'/>" },
          states: [
            {
              type: "enumeration",
              key: "active",
              name: "Mode",
              enumeration,
              match: { type: "exact" },
            },
          ],
        }),
      });
      const props = (readout: Config["readout"]): SymbolProps => ({
        config: { spec: { type: "custom", key }, states: [active()], readout },
      });
      // The symbol loads from the Core, so the readout shows first, then hides.
      const s = await setup(props({ hidden: false }), { [READING]: 1 });
      await expectWord(s, "Purge");
      await s.update(props({}));
      await expect.poll(() => s.readout()).toBeNull();
    });

    it("should leave the missing data badge to the symbol", async () => {
      const s = await setup(valve());
      await vi.waitFor(() => expect(s.find("[aria-label=Unknown]")).not.toBeNull());
      expect(s.readout()?.querySelector("[role=img]")).toBeNull();
    });
  });

  describe("place", () => {
    it.each([
      ["left", "bottom"],
      ["top", "right"],
      ["right", "top"],
      ["bottom", "left"],
    ] as const)(
      "should start away from the actuator of a valve that faces %s",
      async (orientation, side) => {
        for (const mirrored of [false, true]) {
          const s = await setup(
            unmatched("solenoid_valve", { orientation, mirrored }),
            {
              [READING]: NO_STATE,
            },
          );
          await vi.waitFor(() => expect(s.side()).toBe(side));
          await expectInside(s);
        }
      },
    );

    it("should turn with a valve until a person moves it", async () => {
      const s = await setup(unmatched(), { [READING]: NO_STATE });
      await vi.waitFor(() => expect(s.side()).toBe("bottom"));
      await s.update(unmatched("valve", { orientation: "top" }));
      await vi.waitFor(() => expect(s.side()).toBe("right"));
      await expectInside(s);
    });

    it("should turn a stored side, and its number in its box, with the valve", async () => {
      const turn = (orientation: location.Outer) =>
        unmatched("solenoid_valve", { places: placed("right"), orientation });
      const s = await setup(turn("left"), { [READING]: NO_STATE });
      await expectInside(s);
      // A half turn moves the body in a node that keeps its size.
      for (const [orientation, side] of [
        ["right", "left"],
        ["top", "top"],
        ["bottom", "bottom"],
      ] as const) {
        await s.update(turn(orientation));
        await vi.waitFor(() => expect(s.side()).toBe(side));
        await expectInside(s);
      }
    });

    it.each<[string, PlacesInput, PlacesInput]>([
      [
        "order",
        {
          items: [
            { item: "readout", side: "bottom" },
            { item: "label", side: "bottom" },
          ],
        },
        {
          items: [
            { item: "label", side: "bottom" },
            { item: "readout", side: "bottom" },
          ],
        },
      ],
      [
        "direction",
        { items: [{ item: "label", side: "bottom" }] },
        {
          items: [{ item: "label", side: "bottom" }],
          sides: [{ side: "bottom", direction: "x" }],
        },
      ],
      [
        "alignment",
        { sides: [{ side: "bottom", direction: "y" }] },
        { sides: [{ side: "bottom", direction: "y", align: "end" }] },
      ],
      [
        "nudge",
        { items: [{ item: "readout", side: "bottom" }] },
        { items: [{ item: "readout", side: "bottom", nudge: { x: 30, y: 12 } }] },
      ],
    ])("should keep its number in its box on a change of %s", async (_, from, to) => {
      const at = (places: PlacesInput) =>
        unmatched("valve", {
          label: schematic.labelConfigZ.parse({ text: "Main oxidizer valve" }),
          places: schematic.placesZ.parse(places),
        });
      const s = await setup(at(from), { [READING]: NO_STATE });
      await expectInside(s);
      const before = s.slot();
      await s.update(at(to));
      await vi.waitFor(() => expect(box.equals(s.slot(), before)).toBe(false));
      await expectInside(s);
    });

    it.each(
      location.OUTER_LOCATIONS.flatMap((side) =>
        location.OUTER_LOCATIONS.map((orientation) => [side, orientation] as const),
      ),
    )(
      "should keep the rotate button off a label at the %s and the word of a valve that faces %s",
      async (side, orientation) => {
        const s = await setup({
          ...valve("solenoid_valve", {
            orientation,
            label: {
              text: "Main oxidizer valve",
              direction: location.direction(side) === "x" ? "y" : "x",
            },
            places: Places.move(
              schematic.placesZ.parse({}),
              { orientation, mirrored: false },
              "label",
              side,
              "top",
            ),
          }),
          selected: true,
        });
        const rect = (selector: string): box.Box =>
          box.construct(s.find(selector) ?? box.ZERO);
        await vi.waitFor(() =>
          expect(box.areaIsZero(rect(".pluto-grid__rotate"))).toBe(false),
        );
        for (const part of [".pluto-symbol__label", ".pluto-symbol__readout"]) {
          expect(box.areaIsZero(rect(part))).toBe(false);
          const shared = box.intersection(rect(".pluto-grid__rotate"), rect(part));
          expect(box.areaIsZero(shared)).toBe(true);
        }
      },
    );

    it("should store the side that a person drags it to in the frame of the valve", async () => {
      const s = await setup({
        ...valve("valve", { orientation: "top" }),
        selected: true,
      });
      await dragTo(s, "left");
      expect(s.onConfigChange).toHaveBeenCalledExactlyOnceWith({
        places: placed("top"),
      });
    });

    it("should store its start side after a drag back to it", async () => {
      const s = await setup({
        ...valve("valve", { places: placed("right") }),
        selected: true,
      });
      await dragTo(s, "bottom");
      expect(s.onConfigChange).toHaveBeenCalledExactlyOnceWith({
        places: placed("bottom"),
      });
    });

    it("should keep its number in its box as the node moves and scales", async () => {
      const s = await setup(unmatched(), { [READING]: NO_STATE });
      await expectInside(s);
      await s.update({ ...unmatched(), position: { x: 260, y: 150 } });
      await expectInside(s);
      await s.update({
        ...unmatched("valve", { scale: 3 }),
        position: { x: 260, y: 150 },
      });
      await expectInside(s);
    });
  });
});
