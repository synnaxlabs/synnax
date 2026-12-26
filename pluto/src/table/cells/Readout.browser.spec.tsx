// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/Table.css";

import { type channel, DataType, type enumeration, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, id, scale, type text, TimeSpan, xy } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { aether } from "@/aether/aether";
import { createEntry, createEnumeration } from "@/enumeration/testutil";
import { Cell } from "@/table/cells";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { canvasTest } from "@/vis/render/testutil";
import { staleness } from "@/vis/staleness/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { value } from "@/vis/value/aether";

// Stands in for the strip worker component, so the spec reads where the fill draws.
class CapturingBandStrip extends aether.Leaf<typeof bandStrip.stateZ> {
  static readonly TYPE = bandStrip.BandStrip.TYPE;
  static readonly states: Array<z.infer<typeof bandStrip.stateZ>> = [];
  override schema = bandStrip.stateZ;

  override afterUpdate(): void {
    CapturingBandStrip.states.push(this.state);
  }
}

const THEME = theme.themeZ.parse(theme.SYNNAX_LIGHT);

const REDLINE: color.Scale = {
  bands: [
    {
      key: "high",
      threshold: 5,
      color: color.construct("#ff0000"),
      flashing: false,
      normal: false,
    },
  ],
  smooth: false,
};

describe("Cell.Readout redline", () => {
  const renderBar = async (width: number, selected: boolean) => {
    CapturingBandStrip.states.length = 0;
    const Wrapper = createSynnaxWrapper({
      client: null,
      additionalRegistry: {
        ...value.REGISTRY,
        [CapturingBandStrip.TYPE]: CapturingBandStrip,
      },
      telemFactories: [],
      renderContext: canvasTest.record(),
    });
    const { container } = await renderThemed(
      <Wrapper>
        <table className="pluto-table">
          <tbody>
            <tr className="pluto-table__row">
              <Cell.Readout
                {...table.readoutCellConfigZ.parse({
                  variant: "readout",
                  redline: REDLINE,
                })}
                cellKey="c1"
                box={box.construct(xy.ZERO, width, 36)}
                selected={selected}
                editable={false}
                onSelect={vi.fn()}
                onChange={vi.fn()}
              />
            </tr>
          </tbody>
        </table>
      </Wrapper>,
    );
    const cell = container.querySelector("td");
    const bar = container.querySelector(".pluto-table__bar");
    if (cell == null || bar == null) throw new Error("expected a cell with a bar");
    await expect.poll(() => CapturingBandStrip.states.length).toBeGreaterThan(0);
    return {
      page: box.translate(box.construct(bar), xy.scale(box.topLeft(cell), -1)),
      canvas: CapturingBandStrip.states.at(-1)?.box,
      bar,
    };
  };

  it.each([
    [200, false],
    [200, true],
    [32, false],
    [32, true],
  ])(
    "should draw the fill over the zones in a cell %d px wide, selected %s",
    async (width, selected) => {
      const { page, canvas } = await renderBar(width, selected);
      expect(page).toEqual(canvas);
      expect(box.width(page)).toBeGreaterThan(0);
      expect(box.bottom(page)).toBeLessThan(36);
    },
  );

  it("should show a gray track under the zones", async () => {
    const { bar } = await renderBar(200, false);
    expect(getComputedStyle(bar).backgroundColor).toBe(
      resolve("var(--pluto-gray-l3)", "background-color"),
    );
  });
});

describe("Cell.Readout kinds", () => {
  const client = createTestClient();

  const CELL = box.construct(xy.ZERO, 200, 36);
  const LAYOUT = {
    region: CELL,
    canvases: ["upper2d" as const],
    pointer: null,
    viewportScale: scale.XY.IDENTITY,
  };
  const RED = color.construct("#ff0000");

  const createChannel = async (dataType = DataType.FLOAT32): Promise<channel.Key> =>
    (
      await client.channels.create({
        name: `readout_${id.create()}`,
        dataType,
        virtual: true,
      })
    ).key;

  const createNames = async (...entries: enumeration.Entry[]): Promise<string> =>
    (await createEnumeration(client, entries)).key;

  // setup renders a readout cell. number and text return what the worker draws on the
  // canvas, and name returns what the page shows.
  const setup = async (
    config: Partial<table.ReadoutCellConfig>,
    {
      cell = CELL,
      fill,
      borderRadius,
    }: { cell?: box.Box; fill?: color.Color; borderRadius?: number } = {},
  ) => {
    let number = (): string | undefined => undefined;
    let numberColor = (): color.Color | undefined => undefined;
    let drawn = (): box.Box | undefined => undefined;
    let text = (): string | undefined => undefined;
    let textColor = (): color.Crude | undefined => undefined;
    class NumberProbe extends value.Value {
      override afterUpdate(ctx: aether.Context): void {
        super.afterUpdate(ctx);
        number = () => this.layout(LAYOUT)?.text;
        numberColor = () => this.layout(LAYOUT)?.color;
        drawn = () => this.layout(LAYOUT)?.box;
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
      }
    }
    const { factory, sources, textSources } = TelemTest.createChannels();
    const { Counted, counts, reset } = createRenderCounter();
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: {
        ...bandStrip.REGISTRY,
        ...stateIndicator.REGISTRY,
        [value.Value.TYPE]: NumberProbe,
        [stringValue.StringValue.TYPE]: TextProbe,
      },
      telemFactories: [factory],
      renderContext: canvasTest.record(),
    });
    const { container } = await renderThemed(
      <Wrapper>
        <table className="pluto-table">
          <tbody>
            <tr className="pluto-table__row">
              <Counted id="c1">
                <Cell.Readout
                  {...table.readoutCellConfigZ.parse({ variant: "readout", ...config })}
                  cellKey="c1"
                  box={cell}
                  fill={fill}
                  borderRadius={borderRadius}
                  selected={false}
                  editable={false}
                  onSelect={vi.fn()}
                  onChange={vi.fn()}
                />
              </Counted>
            </tr>
          </tbody>
        </table>
      </Wrapper>,
    );
    const channel = config.channel ?? 0;
    const find = (selector: string): HTMLElement => {
      const el = container.querySelector<HTMLElement>(selector);
      if (el == null) throw new Error(`expected ${selector}`);
      return el;
    };
    return {
      find,
      has: (selector: string) => container.querySelector(selector) != null,
      send: async (sample: number) => {
        await expect.poll(() => sources.has(channel)).toBe(true);
        sources.get(channel)?.setValue(sample);
      },
      sendText: async (sample: string) => {
        await expect.poll(() => textSources.has(channel)).toBe(true);
        textSources.get(channel)?.setValue(sample);
      },
      number: () => number(),
      numberColor: () => numberColor(),
      drawn: () => box.translate(drawn() ?? box.ZERO, box.topLeft(find("td"))),
      text: () => text(),
      textColor: () => textColor(),
      page: () => find("td").textContent,
      state: () => getComputedStyle(find(".pluto-table__state")),
      renders: () => counts.get("c1") ?? 0,
      resetRenders: reset,
    };
  };

  type Setup = Awaited<ReturnType<typeof setup>>;

  interface Shown {
    number?: string;
    text?: string;
    page?: string;
  }

  const expectShown = async (s: Setup, { number, text, page = "" }: Shown) =>
    await expect
      .poll(() => ({ number: s.number(), text: s.text(), page: s.page() }))
      .toEqual({ number, text, page });

  describe("number", () => {
    it("should show the units after the number", async () => {
      const channel = await createChannel();
      const s = await setup({ channel, units: "psi", precision: 1 });
      await s.send(12.34);
      await expectShown(s, { number: "12.3", page: "psi" });
      await vi.waitFor(() => {
        const units = box.construct(s.find(".pluto-table__units"));
        const gap = box.left(units) - box.right(s.drawn());
        expect(Math.abs(gap)).toBeLessThan(2);
      });
    });

    it("should show dashes and the units until a number arrives", async () => {
      const channel = await createChannel();
      const s = await setup({ channel, units: "psi" });
      await expectShown(s, { number: "--", page: "psi" });
      await s.send(12);
      await expectShown(s, { number: "12.00", page: "psi" });
    });

    it("should show dashes with no channel", async () => {
      await expectShown(await setup({}), { number: "--" });
    });

    it("should not render the page for a new sample of the same width", async () => {
      const channel = await createChannel();
      const s = await setup({ channel, units: "psi", redline: REDLINE });
      await s.send(12);
      await expectShown(s, { number: "12.00", page: "psi" });
      const units = s.find(".pluto-table__units");
      await expect.poll(() => units.style.left).not.toBe("");
      s.resetRenders();
      await s.send(13);
      await expectShown(s, { number: "13.00", page: "psi" });
      expect(s.renders()).toBe(0);
    });

    it("should turn light on a dark fill with no text color", async () => {
      const channel = await createChannel();
      const fill = color.construct("#1a1a1a");
      const s = await setup({ channel, units: "psi" }, { fill });
      await s.send(12);
      await expectShown(s, { number: "12.00", page: "psi" });
      expect(s.numberColor()).toEqual(THEME.colors.gray.l0);
      const units = color.construct(
        getComputedStyle(s.find(".pluto-table__units")).color,
      );
      expect(color.contrast(units, fill)).toBeGreaterThan(4.5);
    });

    it("should stay gray on a light fill with no text color", async () => {
      const fill = color.construct("#f5deb3");
      const s = await setup({ channel: await createChannel() }, { fill });
      await s.send(12);
      await expectShown(s, { number: "12.00" });
      expect(s.numberColor()).toEqual(THEME.colors.gray.l11);
    });

    it("should hide the dashes and the units of a deleted channel", async () => {
      const channel = await createChannel();
      await client.channels.delete(channel);
      const s = await setup({ channel, units: "psi" });
      await expectShown(s, { number: "", page: "Deleted channel" });
    });
  });

  describe("text", () => {
    it("should show the text of a string channel", async () => {
      const channel = await createChannel(DataType.STRING);
      const s = await setup({ channel, units: "psi" });
      await s.sendText("Pressurize");
      await expectShown(s, { text: "Pressurize" });
    });

    it("should show dashes until text arrives", async () => {
      const s = await setup({ channel: await createChannel(DataType.STRING) });
      await expectShown(s, { text: "--" });
    });

    it("should draw the dashes in the quiet color of its fill", async () => {
      const fill = color.construct("#1a1a1a");
      const channel = await createChannel(DataType.STRING);
      const s = await setup({ channel }, { fill });
      await expectShown(s, { text: "--" });
      expect(s.textColor()).toEqual(theme.mutedTextOn(THEME, fill));
    });

    it("should show dashes until text arrives", async () => {
      const s = await setup({ channel: await createChannel(DataType.STRING) });
      await expectShown(s, { text: "--" });
    });

    it("should draw the dashes in the quiet color of its fill", async () => {
      const fill = color.construct("#1a1a1a");
      const channel = await createChannel(DataType.STRING);
      const s = await setup({ channel }, { fill });
      await expectShown(s, { text: "--" });
      expect(s.textColor()).toEqual(theme.mutedTextOn(THEME, fill));
    });

    it("should show text when the cell has an enumeration", async () => {
      const channel = await createChannel(DataType.STRING);
      const names = await createNames(createEntry("Open", 1));
      const s = await setup({ channel, enumeration: names });
      await s.sendText("Pressurize");
      await expectShown(s, { text: "Pressurize" });
    });
  });

  describe("name", () => {
    const OPEN = { type: "fixed" as const, value: color.construct("#00ff00") };

    it("should show the name and the color of the entry that matches", async () => {
      const channel = await createChannel(DataType.UINT8);
      const names = await createNames(
        createEntry("Closed", 0),
        createEntry("Open", 1, { color: OPEN }),
      );
      const s = await setup({ channel, enumeration: names });
      await s.send(1);
      await expectShown(s, { page: "Open" });
      expect(s.state().backgroundColor).toBe("rgb(0, 255, 0)");
      await s.send(0);
      await expectShown(s, { page: "Closed" });
      expect(s.state().backgroundColor).toBe("rgba(0, 0, 0, 0)");
    });

    it("should show dashes until a sample arrives", async () => {
      const s = await setup({
        channel: await createChannel(DataType.UINT8),
        enumeration: await createNames(createEntry("Open", 1)),
        units: "psi",
      });
      await expectShown(s, { page: "--" });
    });

    it("should turn the dashes light on a dark fill", async () => {
      const fill = color.construct("#1a1a1a");
      const channel = await createChannel(DataType.UINT8);
      const enumeration = await createNames(createEntry("Open", 1));
      const s = await setup({ channel, enumeration }, { fill });
      await expectShown(s, { page: "--" });
      const dashes = getComputedStyle(s.find("td .lyra-text")).color;
      expect(color.contrast(color.construct(dashes), fill)).toBeGreaterThan(4.5);
    });

    it("should show the number of a sample that has no name", async () => {
      const channel = await createChannel(DataType.UINT8);
      const names = await createNames(createEntry("Open", 1, { color: OPEN }));
      const s = await setup({ channel, enumeration: names });
      await s.send(7);
      await expectShown(s, { number: "7.00" });
      expect(s.state().backgroundColor).toBe("rgba(0, 0, 0, 0)");
      await s.send(1);
      await expectShown(s, { page: "Open" });
    });

    it("should keep the text color of a number that has no name", async () => {
      const white = color.construct("#ffffff");
      const s = await setup(
        {
          channel: await createChannel(DataType.UINT8),
          enumeration: await createNames(createEntry("Open", 1)),
          textColor: { type: "fixed", value: white },
        },
        { fill: color.construct("#003366") },
      );
      await s.send(7);
      await expectShown(s, { number: "7.00" });
      expect(s.numberColor()).toEqual(white);
    });

    it("should turn a number that has no name light on a dark fill", async () => {
      const s = await setup(
        {
          channel: await createChannel(DataType.UINT8),
          enumeration: await createNames(createEntry("Open", 1)),
        },
        { fill: color.construct("#1a1a1a") },
      );
      await s.send(7);
      await expectShown(s, { number: "7.00" });
      expect(s.numberColor()).toEqual(THEME.colors.gray.l0);
    });

    it("should show no units, redline, or sparkline", async () => {
      const channel = await createChannel(DataType.UINT8);
      const names = await createNames(createEntry("Open", 1));
      const s = await setup({
        channel,
        enumeration: names,
        units: "psi",
        redline: REDLINE,
        sparkline: table.sparklineZ.parse({ visible: true }),
      });
      await s.send(1);
      await expectShown(s, { page: "Open" });
      expect(() => s.find(".pluto-table__bar")).toThrow();
    });

    it("should fade the bar once samples stop", async () => {
      const channel = await createChannel(DataType.UINT8);
      const names = await createNames(createEntry("Open", 1, { color: OPEN }));
      const s = await setup({
        channel,
        enumeration: names,
        stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
      });
      await s.send(1);
      await expect.poll(() => s.state().opacity).toBe(String(staleness.OPACITY));
    });
  });

  describe("a stale value", () => {
    const BADGE = ".pluto-stale-badge";
    const STALE = { stalenessTimeout: TimeSpan.seconds(1).nanoseconds };

    const waitForBadge = async (s: Setup): Promise<HTMLElement> => {
      await expect.poll(() => s.has(BADGE), { timeout: 5000 }).toBe(true);
      return s.find(BADGE);
    };

    it("should keep the color and the place of a number", async () => {
      const channel = await createChannel();
      const s = await setup({ channel, units: "psi", ...STALE });
      await s.send(12.34);
      await expectShown(s, { number: "12.34", page: "psi" });
      const look = () => ({ color: s.numberColor(), place: s.drawn() });
      const live = look();
      expect(s.has(BADGE)).toBe(false);
      await waitForBadge(s);
      expect(look()).toEqual(live);
    });

    it("should keep the color of a text", async () => {
      const channel = await createChannel(DataType.STRING);
      const s = await setup({ channel, ...STALE });
      await s.sendText("Pressurize");
      await expectShown(s, { text: "Pressurize" });
      const live = s.textColor();
      await waitForBadge(s);
      expect(s.textColor()).toEqual(live);
    });

    it("should keep the color and the place of a name", async () => {
      const channel = await createChannel(DataType.UINT8);
      const names = await createNames(createEntry("Open", 1));
      const s = await setup({ channel, enumeration: names, ...STALE });
      await s.send(1);
      await expectShown(s, { page: "Open" });
      const look = () => {
        const el = s.find("td .lyra-text");
        const { color, opacity } = getComputedStyle(el);
        return { color, opacity, place: box.construct(el) };
      };
      const live = look();
      await waitForBadge(s);
      expect(look()).toEqual(live);
    });

    it("should show the badge in the corner, above the text of a small cell", async () => {
      const cell = box.construct(xy.ZERO, 72, 36);
      const channel = await createChannel();
      const s = await setup({ channel, ...STALE }, { cell, borderRadius: 4 });
      await s.send(1);
      const badge = box.construct(await waitForBadge(s));
      const clock = box.construct(s.find(".pluto-stale-badge__icon"));
      const { borderTopLeftRadius } = getComputedStyle(s.find(".pluto-table__stale"));
      expect(box.topLeft(badge)).toEqual(box.topLeft(s.find("td")));
      expect(borderTopLeftRadius).toBe("4px");
      expect(box.height(clock)).toBeLessThan(box.height(badge));
      const digits = THEME.typography.h5.size * THEME.sizes.base * 0.73;
      expect(box.height(badge)).toBeLessThan((box.height(cell) - digits) / 2);
    });

    it("should let no fill through the badge", async () => {
      const channel = await createChannel();
      const s = await setup({ channel, ...STALE }, { fill: RED });
      await s.send(1);
      const { backgroundColor } = getComputedStyle(await waitForBadge(s));
      expect(backgroundColor).toBe(resolve("var(--pluto-gray-l0)", "background-color"));
    });
  });

  // The recording canvas does not measure real glyphs, so these compare the text on the
  // page with the cell and its bar.
  describe("over a bar", () => {
    const SHORT = box.construct(xy.ZERO, 200, 24);

    interface Args {
      cell: box.Box;
      level?: text.Level;
    }

    const showUnits = async ({ cell, level = "h5" }: Args) => {
      const channel = await createChannel();
      const s = await setup(
        { channel, units: "psi", redline: REDLINE, level },
        { cell },
      );
      await s.send(12);
      await expectShown(s, { number: "12.00", page: "psi" });
      return { s, content: s.find(".pluto-table__units"), level };
    };

    const showName = async ({ cell, level = "h5" }: Args) => {
      const channel = await createChannel(DataType.UINT8);
      const names = await createNames(
        createEntry("Open", 1, { color: { type: "fixed", value: RED } }),
      );
      const s = await setup({ channel, enumeration: names, level }, { cell });
      await s.send(1);
      await expectShown(s, { page: "Open" });
      return { s, content: s.find("td .lyra-text"), level };
    };

    describe.each([
      ["units", showUnits],
      ["a name", showName],
    ])("%s", (_, show) => {
      it("should sit in the middle of a cell with room for both", async () => {
        const { s, content } = await show({ cell: CELL });
        const { y } = box.center(box.construct(content));
        expect(Math.abs(y - box.center(box.construct(s.find("td"))).y)).toBeLessThan(1);
      });

      it.each([
        ["a short cell", { cell: SHORT }],
        ["a cell of large text", { cell: CELL, level: "h1" as const }],
      ])("should clear the bar in %s", async (_, args) => {
        const { s, content, level } = await show(args);
        const digits = THEME.typography[level].size * THEME.sizes.base * 0.73;
        const { y } = box.center(box.construct(content));
        const bar = box.construct(s.find(".pluto-table__bar"));
        expect(y + digits / 2).toBeLessThan(box.top(bar));
      });
    });
  });
});
