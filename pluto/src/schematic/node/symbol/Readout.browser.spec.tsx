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

import { schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { box, type location, scale } from "@synnaxlabs/x";
import { fireEvent } from "@testing-library/react";
import { ReactFlow } from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import type { aether } from "@/aether/aether";
import { Node } from "@/schematic/node";
import { createChannelTelem } from "@/schematic/node/testutil";
import { controlTest } from "@/telem/control/aether/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";
import { value } from "@/vis/value/aether";

// The Core holds the names of the states of a built-in valve.
const client = createTestClient();

const LAYOUT: Parameters<value.Value["layout"]>[0] = {
  region: box.ZERO,
  canvases: ["upper2d"],
  pointer: null,
  viewportScale: scale.XY.IDENTITY,
};

type Config = Omit<z.input<typeof schematic.symbolNodeConfigZ>, "variant">;

const READING = 5;
const COMMAND = 7;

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
// readout, and slot returns the box that the text must sit in, both in diagram units.
const setup = async (initial: SymbolProps, readings: Record<number, number> = {}) => {
  let drawn = (): ReturnType<value.Value["layout"]> => null;
  let updates = 0;
  class Probe extends value.Value {
    override afterUpdate(ctx: aether.Context): void {
      super.afterUpdate(ctx);
      if (!this.key.endsWith("-readout")) return;
      drawn = () => this.layout(LAYOUT);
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
    readout: () => find(".pluto-symbol-readout"),
    units: () => find(".pluto-value__units")?.textContent,
    side: () =>
      ["top", "right", "bottom", "left"].find(
        (loc) =>
          find(".pluto-symbol-readout")?.closest(
            `.pluto-grid__item.lyra--location-${loc}`,
          ) != null,
      ),
    slot: (): box.Box => {
      const origin = box.topLeft(box.construct(find(".react-flow__viewport")!));
      const b = box.construct(find(".pluto-symbol-readout")!);
      return box.translate(b, { x: -origin.x, y: -origin.y });
    },
  };
};

type Setup = Awaited<ReturnType<typeof setup>>;

// dragTo drags the readout of a selected symbol over a side of its body.
const dragTo = async (s: Setup, to: location.Location): Promise<void> => {
  const item = await vi.waitFor(() => {
    const el = s.readout()?.closest<HTMLElement>("[draggable=true]");
    if (el == null) throw new Error("the readout cannot be dragged yet");
    return el;
  });
  fireEvent.dragStart(item, { dataTransfer: new DataTransfer() });
  const side = s.find(`.pluto-grid__item.lyra--location-${to}`);
  if (side == null) throw new Error(`no ${to} side`);
  fireEvent.dragOver(side, { screenX: 1, screenY: 1 });
};

const expectWord = async ({ drawn }: Setup, word: string): Promise<void> =>
  await expect.poll(() => drawn()?.text).toBe(word);

// The text of a readout sits in its box.
const expectInside = async ({ drawn, slot }: Setup): Promise<void> =>
  await vi.waitFor(() => {
    const at = drawn()?.position;
    expect(at).toBeDefined();
    expect(box.contains(slot(), at!)).toBe(true);
  });

const valve = (name = "valve", config: Partial<Config> = {}): SymbolProps => ({
  config: { spec: { type: "builtin", name }, states: [active()], ...config },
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

    it("should follow the channel", async () => {
      const s = await setup(valve(), { [READING]: 0 });
      await expectWord(s, "Closed");
      s.sources.get(READING)?.setValue(1);
      await expectWord(s, "Open");
    });

    it("should keep its width as the word changes", async () => {
      const s = await setup(valve(), { [READING]: 1 });
      await expectWord(s, "Open");
      const { width } = s.readout()!.getBoundingClientRect();
      s.sources.get(READING)?.setValue(0);
      await expectWord(s, "Closed");
      expect(s.readout()!.getBoundingClientRect().width).toBe(width);
    });

    it("should be blank with no data, never the state at rest", async () => {
      const s = await setup(valve());
      await vi.waitFor(() => expect(s.drawn()).not.toBeNull());
      expect(s.drawn()?.text).toBe("");
      expect(s.readout()).not.toBeNull();
    });

    it("should show the number when an exact match names no state", async () => {
      const s = await setup(
        valve("valve", {
          states: [active({ match: { type: "exact" }, precision: 1 })],
        }),
        { [READING]: 3 },
      );
      await expectWord(s, "3.0");
    });

    it("should not draw again for a reading with the same name", async () => {
      const s = await setup(valve(), { [READING]: 0 });
      await expectWord(s, "Closed");
      await expectInside(s);
      const before = s.updates();
      for (const v of [0.1, 0.2, 0.3]) s.sources.get(READING)?.setValue(v);
      s.sources.get(READING)?.setValue(1);
      await expectWord(s, "Open");
      expect(s.updates()).toBe(before + 1);
    });
  });

  describe("rate", () => {
    const pump = (extra: Parameters<typeof rate>[0] = {}): SymbolProps => ({
      config: { spec: { type: "builtin", name: "pump" }, states: [rate(extra)] },
    });

    it("should show a pump's rate as a percent by default", async () => {
      const s = await setup(pump(), { [READING]: 62.5 });
      await expectWord(s, "62.50");
      expect(s.units()).toBe("%");
    });

    it("should show no unit for a range that is not a percent", async () => {
      const s = await setup(pump({ bounds: { lower: 0, upper: 3600 } }), {
        [READING]: 1800,
      });
      await expectWord(s, "1800.00");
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
      await expectWord(s, "1800");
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

    it("should leave the missing data badge to the symbol", async () => {
      const s = await setup(valve());
      await vi.waitFor(() => expect(s.find("[aria-label=Unknown]")).not.toBeNull());
      expect(s.readout()?.parentElement?.querySelector("[role=img]")).toBeNull();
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
          const s = await setup(valve("solenoid_valve", { orientation, mirrored }), {
            [READING]: 1,
          });
          await vi.waitFor(() => expect(s.side()).toBe(side));
          await expectInside(s);
        }
      },
    );

    it("should turn with a valve until a person moves it", async () => {
      const s = await setup(valve(), { [READING]: 1 });
      await vi.waitFor(() => expect(s.side()).toBe("bottom"));
      await s.update(valve("valve", { orientation: "top" }));
      await vi.waitFor(() => expect(s.side()).toBe("right"));
      await expectInside(s);
    });

    it("should keep a stored side as the valve turns", async () => {
      const readout = { orientation: "left" } as const;
      const s = await setup(valve("valve", { readout }), { [READING]: 1 });
      await vi.waitFor(() => expect(s.side()).toBe("left"));
      await s.update(valve("valve", { readout, orientation: "top" }));
      await expectInside(s);
      expect(s.side()).toBe("left");
    });

    it.each(["left", "top", "right", "bottom"] as const)(
      "should leave the label and the word clear of the rotate button on a valve that faces %s",
      async (orientation) => {
        const s = await setup({
          ...valve("solenoid_valve", {
            orientation,
            label: { label: "Main oxidizer valve", orientation: "top" },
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

    it("should store the side that a person drags it to, and keep the rest", async () => {
      const readout = { orientation: "left", hidden: false } as const;
      const s = await setup({ ...valve("valve", { readout }), selected: true });
      await dragTo(s, "right");
      expect(s.onConfigChange).toHaveBeenCalledExactlyOnceWith({
        readout: { hidden: false, orientation: "right" },
      });
    });

    it("should turn with the valve again after a drag back to its start side", async () => {
      const readout = { orientation: "left" } as const;
      const s = await setup({
        ...valve("valve", { readout, orientation: "top" }),
        selected: true,
      });
      await dragTo(s, "right");
      expect(s.onConfigChange).toHaveBeenCalledExactlyOnceWith({
        readout: { hidden: false, orientation: undefined },
      });
    });

    it("should keep its text in its box as the node moves and scales", async () => {
      const s = await setup(valve(), { [READING]: 1 });
      await expectInside(s);
      await s.update({ ...valve(), position: { x: 260, y: 150 } });
      await expectInside(s);
      await s.update({
        ...valve("valve", { scale: 3 }),
        position: { x: 260, y: 150 },
      });
      await expectInside(s);
    });
  });
});
