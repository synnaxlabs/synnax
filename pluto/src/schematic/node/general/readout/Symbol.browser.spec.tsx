// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DataType,
  enumeration,
  schematic,
  type text,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Component } from "@synnaxlabs/lyra/component";
import { computed, renderThemed, resolve, treatment } from "@synnaxlabs/lyra/styletest";
import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, id, type location, scale, uuid } from "@synnaxlabs/x";
import { ReactFlow } from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import type { aether } from "@/aether/aether";
import { Primitive } from "@/schematic/node/common/primitive";
import { Readout } from "@/schematic/node/general/readout";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { canvasTest } from "@/vis/render/testutil";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { value } from "@/vis/value/aether";

type Config = Omit<z.input<typeof schematic.readoutNodeConfigZ>, "variant">;

const client = createTestClient();

// The theme that the worker draws with.
const THEME = theme.themeZ.parse(theme.SYNNAX_LIGHT);

const DARK = color.construct("#1a1a1a");

const LAYOUT = {
  region: box.ZERO,
  canvases: ["upper2d" as const],
  pointer: null,
  viewportScale: scale.XY.IDENTITY,
};

const createChannel = async (
  dataType: DataType = DataType.FLOAT32,
): Promise<channel.Key> =>
  (
    await client.channels.create({
      name: `readout_${id.create()}`,
      dataType,
      virtual: true,
    })
  ).key;

type Entry = Partial<enumeration.Entry> & Pick<enumeration.Entry, "name" | "value">;

const createEnumeration = async (...entries: Entry[]): Promise<enumeration.Key> =>
  (
    await client.enumerations.create({
      name: `readout_${id.create()}`,
      entries: entries.map((e) => ({ key: uuid.create(), ...e })),
    })
  ).key;

interface Data {
  values?: Record<number, number>;
  texts?: Record<number, string>;
}

// setup renders a readout in a diagram. number and text return what the worker draws on
// the canvas, and name returns what the page shows.
const setup = async (initial: Config, { values, texts }: Data = {}) => {
  let number = (): string | undefined => undefined;
  let numberColor = (): color.Color | undefined => undefined;
  let fontHeight = (): number | undefined => undefined;
  let drawn = (): box.Box | undefined => undefined;
  let region = box.ZERO;
  let text = (): string | undefined => undefined;
  let textColor = (): color.Crude | undefined => undefined;
  let textWidth = (): number | undefined => undefined;
  class NumberProbe extends value.Value {
    override afterUpdate(ctx: aether.Context): void {
      super.afterUpdate(ctx);
      number = () => this.layout(LAYOUT)?.text;
      numberColor = () => this.layout(LAYOUT)?.color;
      fontHeight = () => this.layout(LAYOUT)?.fontHeight;
      drawn = () => this.layout(LAYOUT)?.box;
      region = this.state.box;
    }
    override afterDelete(): void {
      super.afterDelete();
      number = () => undefined;
    }
  }
  class TextProbe extends stringValue.StringValue {
    override afterUpdate(ctx: aether.Context): void {
      super.afterUpdate(ctx);
      text = () => this.layout(LAYOUT)?.text.text;
      textColor = () => this.layout(LAYOUT)?.text.color;
      textWidth = () => box.width(this.state.box);
    }
    override afterDelete(): void {
      super.afterDelete();
      text = () => undefined;
    }
  }
  const { factory, sources, textSources } = TelemTest.createChannels(values, texts);
  const Wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: {
      ...stateIndicator.REGISTRY,
      ...bandStrip.REGISTRY,
      [value.Value.TYPE]: NumberProbe,
      [stringValue.StringValue.TYPE]: TextProbe,
    },
    telemFactories: [factory],
    renderContext: canvasTest.record(),
  });
  const Node = ({ data }: { data: { config: Config } }): ReactElement => (
    <Readout.spec.Node
      nodeKey="r1"
      selected={false}
      name=""
      onNameChange={vi.fn()}
      onConfigChange={vi.fn()}
      config={schematic.readoutNodeConfigZ.parse({
        variant: "readout",
        ...data.config,
      })}
    />
  );
  const nodeTypes = { readout: Node };
  const Diagram = ({ config }: { config: Config }): ReactElement => (
    <Wrapper>
      <div style={{ width: 600, height: 400 }}>
        <ReactFlow
          nodes={[
            {
              id: "r1",
              type: "readout",
              position: { x: 100, y: 40 },
              // A schematic puts this border around each node.
              style: { border: "1px solid transparent" },
              data: { config },
            },
          ]}
          nodeTypes={nodeTypes}
        />
      </div>
    </Wrapper>
  );
  const { container, rerender } = await renderThemed(<Diagram config={initial} />);
  const find = (selector: string): HTMLElement => {
    const el = container.querySelector<HTMLElement>(selector);
    if (el == null) throw new Error(`expected ${selector}`);
    return el;
  };
  const content = (): HTMLElement => find(".pluto-readout__content");
  const reading = (): HTMLElement => find(".pluto-readout__reading");
  await vi.waitFor(content);
  const onPage = (b: box.Box): box.Box =>
    box.translate(b, box.topLeft(box.construct(find(".react-flow__node"))));
  return {
    find,
    content,
    reading,
    sources,
    textSources,
    update: async (config: Config) => await rerender(<Diagram config={config} />),
    number: () => number(),
    numberColor: () => numberColor(),
    fontHeight: () => fontHeight(),
    // drawn returns where the number draws on the page, and region the box that the
    // worker centers it in. The symbol gets no position, so the worker draws from the
    // corner of the node.
    drawn: () => onPage(drawn() ?? box.ZERO),
    region: () => onPage(region),
    text: () => text(),
    textColor: () => textColor(),
    textWidth: () => textWidth(),
    name: () => content().textContent,
    width: () => content().offsetWidth,
    units: () => container.querySelector(".pluto-readout__units")?.textContent,
    unknown: () => container.querySelector("[aria-label=Unknown]") != null,
  };
};

type Setup = Awaited<ReturnType<typeof setup>>;

interface Shown {
  number?: string;
  text?: string;
  name?: string;
  unknown?: boolean;
}

const expectShown = async (
  s: Setup,
  { number, text, name = "", unknown = false }: Shown,
): Promise<void> =>
  await expect
    .poll(() => ({
      number: s.number(),
      text: s.text(),
      name: s.name(),
      unknown: s.unknown(),
    }))
    .toEqual({ number, text, name, unknown });

describe("Readout", () => {
  describe("number", () => {
    it.each([DataType.FLOAT32, DataType.UINT8, DataType.INT64])(
      "should draw the number and the units of a %s channel",
      async (dataType) => {
        const channel = await createChannel(dataType);
        const s = await setup(
          { channel, units: "psi", precision: 1 },
          { values: { [channel]: 12.34 } },
        );
        await expectShown(s, { number: "12.3" });
        expect(s.units()).toBe("psi");
        s.sources.get(channel)?.setValue(7);
        await expectShown(s, { number: "7.0" });
      },
    );

    it("should show the units with no divider before them", async () => {
      const channel = await createChannel();
      const s = await setup({ channel, units: "psi" }, { values: { [channel]: 1 } });
      await expectShown(s, { number: "1.00" });
      const units = s.find(".pluto-readout__units");
      expect(getComputedStyle(units).borderLeftWidth).toBe("0px");
    });

    it("should fill the box behind the number and its units", async () => {
      const channel = await createChannel();
      const fillColor = { type: "fixed" as const, value: color.construct("#0000ff") };
      const s = await setup(
        { channel, fillColor, units: "psi" },
        { values: { [channel]: 1 } },
      );
      await expectShown(s, { number: "1.00" });
      expect(getComputedStyle(s.reading()).backgroundColor).toBe("rgb(0, 0, 255)");
      expect(s.reading().contains(s.find(".pluto-readout__units"))).toBe(true);
    });

    it("should draw the number in the middle of the box", async () => {
      const channel = await createChannel();
      const s = await setup({ channel }, { values: { [channel]: 1 } });
      await expectShown(s, { number: "1.00" });
      await vi.waitFor(() =>
        expect(box.center(s.drawn()).x).toBeCloseTo(
          box.center(box.construct(s.reading())).x,
          0,
        ),
      );
    });

    it("should show the units after the number", async () => {
      const channel = await createChannel();
      const s = await setup({ channel, units: "psi" }, { values: { [channel]: 1 } });
      await expectShown(s, { number: "1.00" });
      await vi.waitFor(() => {
        const units = box.construct(s.find(".pluto-readout__units .lyra-text"));
        const gap = box.left(units) - box.right(s.drawn());
        // The box of the drawn number can hold one more pixel than its glyphs.
        expect(gap).toBeGreaterThanOrEqual(THEME.sizes.base - 1);
        expect(gap).toBeLessThan(THEME.sizes.base + 2);
      });
    });

    it("should hold four digits and the units with no width set", async () => {
      const channel = await createChannel();
      const s = await setup({ channel, units: "psi" }, { values: { [channel]: 1 } });
      await expectShown(s, { number: "1.00" });
      const width = s.reading().offsetWidth;
      s.sources.get(channel)?.setValue(-99.99);
      await expectShown(s, { number: "99.99" });
      expect(s.reading().offsetWidth).toBe(width);
      s.sources.get(channel)?.setValue(1234567.89);
      await expectShown(s, { number: "1234567.89" });
      await expect.poll(() => s.reading().offsetWidth).toBeGreaterThan(width);
    });

    it("should hold 0 to 100 for a percent with no width set", async () => {
      const channel = await createChannel();
      const s = await setup({ channel, units: "%" }, { values: { [channel]: 1 } });
      await expectShown(s, { number: "1.00" });
      // The recording canvas measures the units narrower than the page draws them, so
      // this reads the width that the number asks for.
      const { minWidth } = s.reading().style;
      expect(parseFloat(minWidth)).toBeGreaterThan(0);
      s.sources.get(channel)?.setValue(100);
      await expectShown(s, { number: "100.00" });
      await new Promise(requestAnimationFrame);
      expect(s.reading().style.minWidth).toBe(minWidth);
    });

    it("should hold a width that is set and drop the decimals that do not fit", async () => {
      const channel = await createChannel();
      const s = await setup(
        { channel, units: "psi", inlineSize: 120 },
        { values: { [channel]: 1 } },
      );
      await expectShown(s, { number: "1.00" });
      expect(s.reading().offsetWidth).toBe(120);
      s.sources.get(channel)?.setValue(1234567.89);
      await expectShown(s, { number: "1234568" });
      expect(s.reading().offsetWidth).toBe(120);
    });

    it("should show its redlines in a strip as wide as the box", async () => {
      const channel = await createChannel();
      const s = await setup({ channel, units: "psi" }, { values: { [channel]: 1 } });
      await expectShown(s, { number: "1.00" });
      const readout = (): HTMLElement => s.find(".pluto-readout");
      const plain = readout().offsetHeight;
      const reading = s.reading().offsetHeight;
      expect(readout().querySelector(".pluto-readout__strip")).toBeNull();
      const red = color.construct("#ff0000");
      const bands = [{ key: "a", threshold: 5, color: red, flashing: false }];
      await s.update({ channel, units: "psi", redline: { bands, smooth: false } });
      await vi.waitFor(() => {
        const strip = s.find(".pluto-band-strip");
        expect(strip.offsetWidth).toBe(s.reading().offsetWidth);
        expect(readout().offsetHeight).toBe(plain + strip.offsetHeight + 1);
        expect(s.reading().offsetHeight).toBe(reading);
      });
    });

    it("should show the dashes under the unknown badge with no data", async () => {
      const s = await setup({ channel: await createChannel() });
      await expectShown(s, { number: "--", unknown: true });
    });

    it("should show the dashes and no badge with no channel", async () => {
      await expectShown(await setup({}), { number: "--" });
    });

    it("should keep a text color that reads on the fill", async () => {
      const channel = await createChannel();
      const { l0, l11 } = THEME.colors.gray;
      const s = await setup(
        {
          channel,
          textColor: { type: "fixed", value: l0 },
          fillColor: { type: "fixed", value: l11 },
        },
        { values: { [channel]: 4 } },
      );
      await expectShown(s, { number: "4.00" });
      expect(s.numberColor()).toEqual(l0);
    });

    it("should draw the dashes in gray l9 and a number in gray l11", async () => {
      const channel = await createChannel();
      const s = await setup({ channel });
      await expectShown(s, { number: "--", unknown: true });
      expect(s.numberColor()).toEqual(THEME.colors.gray.l9);
      s.sources.get(channel)?.setValue(4);
      await expectShown(s, { number: "4.00" });
      expect(s.numberColor()).toEqual(THEME.colors.gray.l11);
    });

    it.each<[string, text.Ref | undefined, number, Component.Size]>([
      ["a new readout", undefined, 16, "medium"],
      ["a readout of 14 px", { type: "fixed", size: 14, weight: 400 }, 14, "small"],
      ["a readout of 21 px", { type: "fixed", size: 21, weight: 400 }, 21, "large"],
    ])("should size the text and the box of %s", async (_, textStyle, px, size) => {
      const channel = await createChannel();
      const s = await setup({ channel, textStyle }, { values: { [channel]: 1 } });
      await expectShown(s, { number: "1.00" });
      expect(s.fontHeight()).toBe(px);
      expect(s.find(".pluto-readout").getBoundingClientRect().height).toBe(
        Component.HEIGHTS[size],
      );
    });
  });

  describe("text", () => {
    it.each([DataType.STRING, DataType.JSON, DataType.BYTES])(
      "should draw the text of a %s channel",
      async (dataType) => {
        const channel = await createChannel(dataType);
        const s = await setup({ channel }, { texts: { [channel]: "ready" } });
        await expectShown(s, { text: "ready" });
        s.textSources.get(channel)?.setValue("armed");
        await expectShown(s, { text: "armed" });
      },
    );

    it("should keep its width for text that is longer", async () => {
      const channel = await createChannel(DataType.STRING);
      const s = await setup(
        { channel, inlineSize: 90 },
        { texts: { [channel]: "a long message from the sequence" } },
      );
      await expectShown(s, { text: "a long message from the sequence" });
      expect(s.width()).toBe(90);
      // The text fades inside the padding, which is 9 px on each side.
      expect(s.textWidth()).toBe(72);
    });

    it("should draw its text in gray l11, and the dashes in gray l9", async () => {
      const channel = await createChannel(DataType.STRING);
      const s = await setup({ channel });
      await expectShown(s, { text: "--", unknown: true });
      expect(s.textColor()).toEqual(THEME.colors.gray.l9);
      s.textSources.get(channel)?.setValue("armed");
      await expectShown(s, { text: "armed" });
      expect(s.textColor()).toEqual(THEME.colors.gray.l11);
    });

    it("should draw the dashes in the quiet color of its fill", async () => {
      const channel = await createChannel(DataType.STRING);
      const s = await setup({ channel, fillColor: { type: "fixed", value: DARK } });
      await expectShown(s, { text: "--", unknown: true });
      expect(s.textColor()).toEqual(theme.mutedTextOn(THEME, DARK));
    });

    it("should draw its text in the text color that it sets", async () => {
      const channel = await createChannel(DataType.STRING);
      const textColor = { type: "fixed" as const, value: color.construct("#0000ff") };
      const s = await setup({ channel, textColor }, { texts: { [channel]: "armed" } });
      await expectShown(s, { text: "armed" });
      expect(color.hex(s.textColor())).toBe(color.hex(textColor.value));
    });

    it("should paint its fill behind the text", async () => {
      const channel = await createChannel(DataType.STRING);
      const fillColor = { type: "fixed" as const, value: color.construct("#0000ff") };
      const s = await setup({ channel, fillColor }, { texts: { [channel]: "ready" } });
      await expectShown(s, { text: "ready" });
      expect(getComputedStyle(s.reading()).backgroundColor).toBe("rgb(0, 0, 255)");
    });

    it("should leave an enumeration and the units that it stores out", async () => {
      const channel = await createChannel(DataType.STRING);
      const enumeration = await createEnumeration({ name: "Open", value: 1 });
      const s = await setup(
        { channel, enumeration, units: "psi" },
        { texts: { [channel]: "1" } },
      );
      await expectShown(s, { text: "1" });
      expect(s.units()).toBeUndefined();
    });
  });

  it("should follow its channel from a number to text and back", async () => {
    const number = await createChannel();
    const text = await createChannel(DataType.STRING);
    const s = await setup(
      { channel: number },
      { values: { [number]: 5 }, texts: { [text]: "ready" } },
    );
    await expectShown(s, { number: "5.00" });
    await s.update({ channel: text });
    await expectShown(s, { text: "ready" });
    await s.update({ channel: number });
    await expectShown(s, { number: "5.00" });
  });

  describe("name", () => {
    const named = async (reading: number | undefined, extra: Config = {}) => {
      const channel = await createChannel(DataType.UINT8);
      const enumeration = await createEnumeration(
        { name: "Closed", value: 0 },
        { name: "Open", value: 1, color: { type: "fixed", value: ORANGE } },
      );
      return await setup(
        { channel, enumeration, ...extra },
        reading == null ? {} : { values: { [channel]: reading } },
      );
    };

    const ORANGE = color.construct("#ff8800");
    const GREEN = color.construct("#00ff00");
    const BLUE = color.construct("#0000ff");

    const setReading = (s: Setup, reading: number): void => {
      for (const source of [...s.sources.values()]) source.setValue(reading);
    };

    it("should show the name of the entry that the channel matches", async () => {
      const s = await named(1);
      await expectShown(s, { name: "Open" });
      setReading(s, 0);
      await expectShown(s, { name: "Closed" });
    });

    it("should draw the name in the middle, with tabular digits", async () => {
      const s = await named(1, { inlineSize: 200 });
      await expectShown(s, { name: "Open" });
      const name = s.find(".pluto-readout__content .lyra-text");
      expect(treatment(name)).toBe("numeric");
      const inner = box.center(box.construct(name));
      const outer = box.center(box.construct(s.content()));
      expect(inner.x).toBeCloseTo(outer.x, 0);
      expect(inner.y).toBeCloseTo(outer.y, 0);
    });

    it("should show the dashes under the unknown badge with no data", async () => {
      await expectShown(await named(undefined), { name: "--", unknown: true });
    });

    it("should show the dashes with no badge when it has no channel", async () => {
      await expectShown(await named(undefined, { channel: 0 }), { name: "--" });
    });

    it("should show the dashes in gray l9 and a name in gray l11", async () => {
      const s = await named(undefined);
      await expectShown(s, { name: "--", unknown: true });
      const shown = (): Element => s.find(".pluto-readout__content .lyra-text");
      expect(computed(shown(), "color")).toBe(resolve("var(--pluto-gray-l9)"));
      setReading(s, 1);
      await expectShown(s, { name: "Open" });
      expect(computed(shown(), "color")).toBe(resolve("var(--pluto-gray-l11)"));
    });

    it("should show the dashes in the quiet color of its fill", async () => {
      const s = await named(undefined, { fillColor: { type: "fixed", value: DARK } });
      await expectShown(s, { name: "--", unknown: true });
      const dashes = s.find(".pluto-readout__content .lyra-text");
      expect(color.construct(computed(dashes, "color"))).toEqual(
        theme.mutedTextOn(THEME, DARK),
      );
    });

    it("should show a name in the text color that it sets", async () => {
      const s = await named(1, { textColor: { type: "fixed", value: BLUE } });
      await expectShown(s, { name: "Open" });
      const shown = s.find(".pluto-readout__content .lyra-text");
      expect(computed(shown, "color")).toBe("rgb(0, 0, 255)");
    });

    it("should show the number under the unknown badge when no entry matches", async () => {
      const s = await named(7, { units: "psi" });
      await expectShown(s, { number: "7.00", unknown: true });
      expect(s.units()).toBeUndefined();
      setReading(s, 1);
      await expectShown(s, { name: "Open" });
    });

    it("should keep the text color of a number that matches no entry", async () => {
      const { l0, l11 } = THEME.colors.gray;
      const s = await named(7, {
        textColor: { type: "fixed", value: l0 },
        fillColor: { type: "fixed", value: l11 },
      });
      await expectShown(s, { number: "7.00", unknown: true });
      expect(s.numberColor()).toEqual(l0);
    });

    it("should draw a number that matches no entry in the middle", async () => {
      const s = await named(7, { inlineSize: 200 });
      await expectShown(s, { number: "7.00", unknown: true });
      await vi.waitFor(() => {
        expect(box.center(s.drawn()).x).toBeCloseTo(
          box.center(box.construct(s.content())).x,
          0,
        );
        expect(box.center(s.region()).y).toBeCloseTo(
          box.center(box.construct(s.content())).y,
          0,
        );
      });
    });

    it("should show the number for an enumeration with no entries", async () => {
      const enumeration = await createEnumeration();
      await expectShown(await named(7, { enumeration }), {
        number: "7.00",
        unknown: true,
      });
    });

    it("should take the name of an entry that comes later", async () => {
      const key = await createEnumeration({ name: "Closed", value: 0 });
      const s = await named(2, { enumeration: key });
      await expectShown(s, { number: "2.00", unknown: true });
      const entry = { key: uuid.create(), name: "Venting", value: 2, abnormal: false };
      await client.enumerations.dispatch(
        key,
        enumeration.set({ path: ["entries"], value: [entry] }),
      );
      await expectShown(s, { name: "Venting" });
    });

    it.each([
      ["", "Option 2"],
      ["Open (manual)", "Open (manual)"],
      ["N/A", "N/A"],
      ["Décharge é_1", "Décharge é_1"],
    ])("should show an entry named %j as %s", async (name, shown) => {
      const enumeration = await createEnumeration({ name, value: 2 });
      await expectShown(await named(2, { enumeration }), { name: shown });
    });

    it("should match the last sample, not the average that it stores", async () => {
      const s = await named(0, { rollingAverage: 10 });
      await expectShown(s, { name: "Closed" });
      setReading(s, 1);
      await expectShown(s, { name: "Open" });
    });

    it("should fit its longest name at each width, and keep that width", async () => {
      const enumeration = await createEnumeration(
        { name: "Off", value: 0 },
        { name: "Open by hand at the panel", value: 1 },
      );
      const s = await named(0, { enumeration, inlineSize: 40 });
      await expectShown(s, { name: "Off" });
      const width = s.width();
      setReading(s, 1);
      await expectShown(s, { name: "Open by hand at the panel" });
      expect(s.width()).toBe(width);
      const name = s.find(".pluto-readout__content .lyra-text");
      expect(name.scrollWidth).toBeLessThanOrEqual(name.clientWidth);
      expect(name.offsetWidth).toBeLessThan(width);
      await s.update({
        channel: [...s.sources.keys()][0],
        enumeration,
        inlineSize: 400,
      });
      await expect.poll(() => s.width()).toBe(400);
    });

    it("should widen for a number that is longer than its names", async () => {
      const s = await named(1);
      await expectShown(s, { name: "Open" });
      const width = s.width();
      setReading(s, 1234567890);
      await expectShown(s, { number: "1234567890.00", unknown: true });
      await expect.poll(() => s.width()).toBeGreaterThan(width);
    });

    it("should show the color of the entry in a strip and keep its stroke and fill", async () => {
      const s = await named(1, {
        strokeColor: { type: "fixed", value: GREEN },
        fillColor: { type: "fixed", value: BLUE },
      });
      await expectShown(s, { name: "Open" });
      const stroke = (): string =>
        s.find(".pluto-readout").style.getPropertyValue(Primitive.SYMBOL_COLOR);
      const fill = (): string => getComputedStyle(s.reading()).backgroundColor;
      const strip = (): HTMLElement => s.find(".pluto-readout__strip");
      const state = (): HTMLElement => s.find(".pluto-symbol-strip__state");
      const stateColor = (): string => getComputedStyle(state()).backgroundColor;
      expect(color.construct(stateColor())).toEqual(ORANGE);
      expect(state().offsetWidth).toBe(strip().clientWidth);
      expect(state().offsetHeight).toBe(strip().clientHeight);
      expect(stroke()).toBe(color.rgbaString(GREEN));
      expect(fill()).toBe("rgb(0, 0, 255)");
      const height = s.find(".pluto-readout").offsetHeight;
      setReading(s, 0);
      await expectShown(s, { name: "Closed" });
      expect(stateColor()).toBe("rgba(0, 0, 0, 0)");
      expect(s.find(".pluto-readout").offsetHeight).toBe(height);
      expect(stroke()).toBe(color.rgbaString(GREEN));
      expect(fill()).toBe("rgb(0, 0, 255)");
    });
  });

  describe("connection points", () => {
    const side = (s: Setup, handle: string): location.Outer => {
      const { x, y } = box.center(
        box.construct(s.find(`.react-flow__handle[data-handleid="${handle}"]`)),
      );
      const b = box.construct(s.find(".pluto-readout"));
      const distance = {
        left: Math.abs(x - box.left(b)),
        right: Math.abs(x - box.right(b)),
        top: Math.abs(y - box.top(b)),
        bottom: Math.abs(y - box.bottom(b)),
      };
      return (Object.keys(distance) as location.Outer[]).reduce((a, c) =>
        distance[c] < distance[a] ? c : a,
      );
    };

    const BANDS = [
      { key: "a", threshold: 5, color: color.construct("#ff0000"), flashing: false },
    ];

    it.each(["left", "top"] as const)(
      "should keep the side points level when a strip shows, facing %s",
      async (orientation) => {
        const s = await setup({ orientation });
        const root = s.find(".pluto-readout");
        const level = (at: "left" | "right"): number =>
          box.center(box.construct(s.find(`.react-flow__handle-${at}`))).y -
          box.top(box.construct(root));
        const plain = root.offsetHeight;
        const before = [level("left"), level("right")];
        await s.update({ orientation, redline: { bands: BANDS, smooth: false } });
        await expect.poll(() => root.offsetHeight).toBeGreaterThan(plain);
        expect(level("left")).toBeCloseTo(before[0], 1);
        expect(level("right")).toBeCloseTo(before[1], 1);
        const bottom = box.center(box.construct(s.find(".react-flow__handle-bottom")));
        expect(
          Math.abs(bottom.y - box.bottom(box.construct(root))),
        ).toBeLessThanOrEqual(2);
      },
    );

    it("should sit on the four sides, and turn with the stored orientation", async () => {
      const s = await setup({ orientation: "left" });
      const at = (): location.Outer[] => ["1", "2", "3", "4"].map((h) => side(s, h));
      const before = at();
      expect([...before].sort()).toEqual(["bottom", "left", "right", "top"]);
      await s.update({ orientation: "top" });
      await vi.waitFor(() => expect(at()).not.toEqual(before));
      expect([...at()].sort()).toEqual(["bottom", "left", "right", "top"]);
    });
  });
});
