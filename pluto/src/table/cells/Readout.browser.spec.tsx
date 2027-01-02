// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/Table.css";

import {
  type channel,
  color as clientColor,
  DataType,
  type enumeration,
  table,
  type text,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, id, location, scale, TimeSpan, xy } from "@synnaxlabs/x";
import { act } from "@testing-library/react";
import type { ComponentProps, ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import type { z } from "zod";

import { aether } from "@/aether/aether";
import { createEntry, createEnumeration } from "@/enumeration/testutil";
import { Cell } from "@/table/cells";
import { TestCell } from "@/table/cells/testutil";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";
import { stateIndicator } from "@/vis/stateIndicator/aether";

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
        ...readout.REGISTRY,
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
              <TestCell
                config={{ variant: "readout", redline: REDLINE }}
                box={box.construct(xy.ZERO, width, 36)}
                selected={selected}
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

const DELETED = ".pluto-deleted-channel";

/** @returns whether an element shows all of its text. */
const isWhole = (el: HTMLElement): boolean =>
  el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight;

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

  const styleOf = (size: number): text.Ref => ({ type: "fixed", size, weight: 400 });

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
      ...rest
    }: { cell?: box.Box } & Pick<
      ComponentProps<typeof TestCell>,
      "fill" | "borderRadius" | "align"
    > = {},
  ) => {
    let number = (): string | undefined => undefined;
    let numberColor = (): color.Color | undefined => undefined;
    let drawn = (): box.Box | undefined => undefined;
    let text = (): string | undefined => undefined;
    let textColor = (): color.Crude | undefined => undefined;
    let textDrawn = (): box.Box | undefined => undefined;
    let copied: string | null | undefined;
    const publish: Cell.PublishText = (_, text) => {
      copied = text;
      return () => (copied = undefined);
    };
    class NumberProbe extends readout.Numeric {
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
    class TextProbe extends readout.Text {
      override afterUpdate(ctx: aether.Context): void {
        super.afterUpdate(ctx);
        text = () => this.layout(LAYOUT)?.text.text;
        textColor = () => this.layout(LAYOUT)?.text.color;
        textDrawn = () => this.layout(LAYOUT)?.box;
      }
    }
    const { factory, sources, textSources } = TelemTest.createChannels();
    const { Counted, counts, reset } = createRenderCounter();
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: {
        ...bandStrip.REGISTRY,
        ...stateIndicator.REGISTRY,
        [readout.Numeric.TYPE]: NumberProbe,
        [readout.Text.TYPE]: TextProbe,
      },
      telemFactories: [factory],
      renderContext: canvasTest.record(),
    });
    const element = (): ReactElement => (
      <Wrapper>
        <table className="pluto-table">
          <tbody>
            <tr className="pluto-table__row">
              <Cell.ShownText value={publish}>
                <Counted id="c1">
                  <TestCell
                    config={{ variant: "readout", ...config }}
                    box={cell}
                    {...rest}
                  />
                </Counted>
              </Cell.ShownText>
            </tr>
          </tbody>
        </table>
      </Wrapper>
    );
    const { container, rerender } = await renderThemed(element());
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
      textDrawn: () => box.translate(textDrawn() ?? box.ZERO, box.topLeft(find("td"))),
      text: () => text(),
      textColor: () => textColor(),
      page: () => find("td").textContent,
      /** What the page gives a copy of the cell. */
      copied: () => copied,
      state: () => getComputedStyle(find(".pluto-table__state")),
      rerender: () => rerender(element()),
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

  it.each([
    ["number", DataType.FLOAT32, [], { number: "--" }],
    ["text", DataType.STRING, [], { text: "--" }],
    ["name", DataType.UINT8, [createEntry("Open", 1)], { page: "--" }],
  ])(
    "should render a %s for a change to its own color, not to another",
    async (_, dataType, entries, shown) => {
      const channel = await createChannel(dataType);
      const enumeration =
        entries.length === 0 ? undefined : await createNames(...entries);
      const createNamed = async () =>
        await client.colors.create({ name: id.create(), light: RED });
      const [own, other] = await Promise.all([createNamed(), createNamed()]);
      const colors = client.colors.watch({});
      onTestFinished(colors.onChange(() => {}));
      await colors.retrieve();
      const textColor = { type: "named", key: own.key } as const;
      const s = await setup({ channel, enumeration, textColor });
      await expectShown(s, shown);
      // Flushes a render that waits for the state of the cell, so a color alone causes
      // the renders below.
      await s.rerender();
      const sent: Promise<boolean>[] = [];
      const rendersFor = ({ key }: clientColor.Named): number => {
        const value = color.construct("#654321");
        s.resetRenders();
        act(() => {
          sent.push(
            client.colors.dispatch(key, clientColor.set({ path: ["light"], value })),
          );
        });
        return s.renders();
      };
      expect(rendersFor(other)).toBe(0);
      expect(rendersFor(own)).toBeGreaterThan(0);
      await Promise.all(sent);
    },
  );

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

    it("should show a space that a person types before the units", async () => {
      const channel = await createChannel();
      const widthOf = async (units: string) => {
        const s = await setup({ channel, units });
        await s.send(1);
        await expectShown(s, { number: "1.00", page: units });
        return s.find(".pluto-table__units").offsetWidth;
      };
      expect(await widthOf(" psi")).toBeGreaterThan(await widthOf("psi"));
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

  describe("deleted channel", () => {
    const DEFAULT_CELL = box.construct(xy.ZERO, 72, 36);

    it.each<[string, Partial<table.ReadoutCellConfig>, location.XY | undefined]>([
      ["in the middle", {}, undefined],
      ["over a redline", { redline: REDLINE }, undefined],
      ["at the top", {}, location.TOP_LEFT],
      ["at the bottom", {}, location.BOTTOM_RIGHT],
    ])(
      "should show both words whole in a cell of the default size, %s",
      async (_, config, align) => {
        const channel = await createChannel();
        await client.channels.delete(channel);
        const s = await setup({ channel, ...config }, { cell: DEFAULT_CELL, align });
        await expectShown(s, { number: "", page: "Deleted channel" });
        const text = s.find(DELETED);
        expect(isWhole(text)).toBe(true);
        expect(box.contains(box.construct(s.find("td")), box.construct(text))).toBe(
          true,
        );
        expect(s.has(".pluto-table__bar")).toBe(false);
      },
    );

    it("should show one whole line in a cell with no room for two", async () => {
      const channel = await createChannel();
      await client.channels.delete(channel);
      const s = await setup({ channel }, { cell: box.construct(xy.ZERO, 72, 24) });
      await expectShown(s, { number: "", page: "Deleted channel" });
      const text = s.find(DELETED);
      const line = parseFloat(getComputedStyle(text).lineHeight);
      expect(box.height(box.construct(text))).toBeCloseTo(line, 1);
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

    it("should give a copy the name while the page shows it", async () => {
      const channel = await createChannel(DataType.UINT8);
      const enumeration = await createNames(createEntry("Open", 1));
      const s = await setup({ channel, enumeration });
      await s.send(1);
      await expectShown(s, { page: "Open" });
      expect(s.copied()).toBe("Open");
      // The worker gives a number that has no name.
      await s.send(7);
      await expectShown(s, { number: "7.00" });
      expect(s.copied()).toBeUndefined();
      await s.send(1);
      await expect.poll(s.copied).toBe("Open");
      await client.channels.delete(channel);
      await expectShown(s, { page: "Deleted channel" });
      expect(s.copied()).toBeUndefined();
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

    it("should keep the color of the bar once samples stop", async () => {
      const channel = await createChannel(DataType.UINT8);
      const names = await createNames(createEntry("Open", 1, { color: OPEN }));
      const s = await setup({
        channel,
        enumeration: names,
        stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
      });
      await s.send(1);
      await expect
        .poll(() => s.has(".pluto-stale-badge"), { timeout: 5000 })
        .toBe(true);
      expect(s.state()).toMatchObject({
        backgroundColor: "rgb(0, 255, 0)",
        opacity: "1",
      });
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

    it("should show the badge in the rounded corner of the cell", async () => {
      const channel = await createChannel();
      const s = await setup({ channel, ...STALE }, { borderRadius: 4 });
      await s.send(1);
      const badge = box.construct(await waitForBadge(s));
      const clock = box.construct(s.find(".pluto-stale-badge__icon"));
      const { borderTopLeftRadius } = getComputedStyle(s.find(".pluto-table__stale"));
      expect(box.topLeft(badge)).toEqual(box.topLeft(s.find("td")));
      expect(borderTopLeftRadius).toBe("4px");
      expect(box.dims(badge)).toEqual({ width: 14, height: 14 });
      expect(box.dims(clock)).toEqual({ width: 12, height: 12 });
    });

    it("should cover no part of a number that fills its cell", async () => {
      const cell = box.construct(xy.ZERO, 110, 36);
      const channel = await createChannel();
      const s = await setup(
        { channel, units: "°C", precision: 1, textStyle: styleOf(14), ...STALE },
        { cell },
      );
      await s.send(-183);
      await expectShown(s, { number: "183.0", page: "°C" });
      const badge = box.construct(await waitForBadge(s));
      // The box of the number holds its sign. The recording canvas measures it wider
      // than its real glyphs, so the real number keeps more room.
      expect(box.right(badge)).toBeLessThanOrEqual(box.left(s.drawn()));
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
      /** The size of the reading in px. */
      size?: number;
    }

    const showUnits = async ({ cell, size = 14 }: Args) => {
      const channel = await createChannel();
      const s = await setup(
        { channel, units: "psi", redline: REDLINE, textStyle: styleOf(size) },
        { cell },
      );
      await s.send(12);
      await expectShown(s, { number: "12.00", page: "psi" });
      return { s, content: s.find(".pluto-table__units"), size };
    };

    const showName = async ({ cell, size = 14 }: Args) => {
      const channel = await createChannel(DataType.UINT8);
      const names = await createNames(
        createEntry("Open", 1, { color: { type: "fixed", value: RED } }),
      );
      const s = await setup(
        { channel, enumeration: names, textStyle: styleOf(size) },
        { cell },
      );
      await s.send(1);
      await expectShown(s, { page: "Open" });
      return { s, content: s.find("td .lyra-text"), size };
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
        ["a cell of large text", { cell: CELL, size: 33 }],
      ])("should clear the bar in %s", async (_, args) => {
        const { s, content, size } = await show(args);
        const digits = size * 0.73;
        const { y } = box.center(box.construct(content));
        const bar = box.construct(s.find(".pluto-table__bar"));
        expect(y + digits / 2).toBeLessThan(box.top(bar));
      });
    });
  });

  describe("alignment", () => {
    const TALL = box.construct(xy.ZERO, 240, 72);
    // The space between the content of a cell and its side.
    const SIDE = 1.5 * THEME.sizes.base;
    // One size for all kinds, so their text stands on lines of one height.
    const textStyle = styleOf(14);

    // What a reader sees of an element: its text, without its padding.
    const inkOf = (el: Element): box.Box => {
      const range = document.createRange();
      range.selectNodeContents(el);
      return box.construct(range.getBoundingClientRect());
    };

    // Each kind returns its cell, and the box of the content in it.
    const showNumber = async (place: location.XY) => {
      const s = await setup(
        { channel: await createChannel(), textStyle },
        { cell: TALL, align: place },
      );
      await s.send(12.34);
      await expectShown(s, { number: "12.34" });
      return { cell: box.construct(s.find("td")), content: s.drawn() };
    };
    const showUnits = async (place: location.XY) => {
      const channel = await createChannel();
      const s = await setup(
        { channel, units: "psi", textStyle },
        { cell: TALL, align: place },
      );
      await s.send(12.34);
      await expectShown(s, { number: "12.34", page: "psi" });
      const units = s.find(".pluto-table__units");
      await expect.poll(() => units.style.left).not.toBe("");
      const ink = inkOf(units);
      // The recording canvas measures the units wider than the page shows them.
      const right = box.left(ink) + 3 * canvasTest.GLYPH_WIDTH;
      const content = box.construct(
        { x: box.left(s.drawn()), y: box.top(ink) },
        { x: right, y: box.bottom(ink) },
      );
      return { cell: box.construct(s.find("td")), content };
    };
    const showName = async (place: location.XY) => {
      const channel = await createChannel(DataType.UINT8);
      const enumeration = await createNames(createEntry("Open", 1));
      const s = await setup(
        { channel, enumeration, textStyle },
        { cell: TALL, align: place },
      );
      await s.send(1);
      await expectShown(s, { page: "Open" });
      const content = inkOf(s.find("td .lyra-text"));
      return { cell: box.construct(s.find("td")), content };
    };
    const showChannelText = async (place: location.XY) => {
      const channel = await createChannel(DataType.STRING);
      const s = await setup({ channel, textStyle }, { cell: TALL, align: place });
      await s.sendText("Ready");
      await expectShown(s, { text: "Ready" });
      return { cell: box.construct(s.find("td")), content: s.textDrawn() };
    };
    const showText = async (place: location.XY) => {
      const { container } = await renderThemed(
        <table className="pluto-table">
          <tbody>
            <tr className="pluto-table__row">
              <TestCell
                config={{ variant: "text", value: "Heading", textStyle }}
                box={TALL}
                align={place}
              />
            </tr>
          </tbody>
        </table>,
      );
      const [cell, el] = [
        container.querySelector("td"),
        container.querySelector(".lyra-text"),
      ];
      if (cell == null || el == null) throw new Error("expected a text cell");
      return { cell: box.construct(cell), content: inkOf(el) };
    };
    const KINDS = [
      ["a number", showNumber],
      ["a number with units", showUnits],
      ["a name", showName],
      ["the text of a channel", showChannelText],
      ["text", showText],
    ] as const;

    // How far the content is above the place it has at the center.
    const climbOf = async (show: (typeof KINDS)[number][1], y: location.Y) => {
      const { content: centered } = await show({ x: "right", y: "center" });
      const { content } = await show({ x: "right", y });
      return box.center(centered).y - box.center(content).y;
    };

    describe.each(KINDS)("%s", (_, show) => {
      it("should end at the side of its cell at the right", async () => {
        const { cell, content } = await show(location.CENTER_RIGHT);
        const gap = box.right(cell) - box.right(content);
        expect(Math.abs(gap - SIDE)).toBeLessThan(1.5);
      });

      it("should start at the left", async () => {
        const { cell, content } = await show(location.CENTER_LEFT);
        const gap = box.left(content) - box.left(cell);
        expect(gap).toBeGreaterThan(SIDE - 1);
        expect(gap).toBeLessThan(2 * SIDE);
      });

      it.each(["top", "bottom"] as const)(
        "should be level with a text at the %s",
        async (y) => {
          expect(await climbOf(show, y)).toBeCloseTo(await climbOf(showText, y), 1);
        },
      );

      it("should sit in the middle at the center", async () => {
        const { cell, content } = await show(location.CENTER);
        expect(box.center(content).x).toBeCloseTo(box.center(cell).x, -1);
      });
    });

    it("should keep the units and the digits of a column in line at the right", async () => {
      const place = location.CENTER_RIGHT;
      const lefts = async (sample: number, shown: string) => {
        const channel = await createChannel();
        const s = await setup({ channel, units: "psi" }, { cell: TALL, align: place });
        await s.send(sample);
        await expectShown(s, { number: shown, page: "psi" });
        const units = s.find(".pluto-table__units");
        await expect.poll(() => units.style.left).not.toBe("");
        return { units: units.style.left, digits: box.right(s.drawn()) };
      };
      expect(await lefts(8.5, "8.50")).toEqual(await lefts(-1234.5, "1234.50"));
    });

    const expectClock = async (side: "left" | "right", s: Setup) => {
      await expect
        .poll(() => s.has(".pluto-stale-badge"), { timeout: 5000 })
        .toBe(true);
      const badge = box.construct(s.find(".pluto-stale-badge"));
      expect(box[side](badge)).toBe(box[side](box.construct(s.find("td"))));
    };
    const stalenessTimeout = TimeSpan.seconds(1).nanoseconds;
    const sparkline = table.sparklineZ.parse({ visible: true });

    it.each([
      ["right", location.CENTER_LEFT],
      ["right", location.TOP_LEFT],
      ["left", location.CENTER_RIGHT],
      ["left", location.CENTER],
    ] as const)(
      "should show the clock at the %s of a cell at %o",
      async (side, place) => {
        const channel = await createChannel();
        const s = await setup(
          { channel, stalenessTimeout },
          { cell: TALL, align: place },
        );
        await s.send(1);
        await expectClock(side, s);
      },
    );

    it.each([
      ["left", location.CENTER_LEFT],
      ["right", location.TOP_LEFT],
    ] as const)(
      "should show the clock at the %s beside a sparkline and a number at %o",
      async (side, place) => {
        const channel = await createChannel();
        const config = { channel, stalenessTimeout, sparkline };
        const s = await setup(config, { cell: TALL, align: place });
        await s.send(1);
        await expectClock(side, s);
      },
    );

    it("should keep text that hides a sparkline in the middle", async () => {
      const channel = await createChannel(DataType.STRING);
      const s = await setup({ channel, stalenessTimeout, sparkline }, { cell: TALL });
      await s.sendText("Ready");
      await expectShown(s, { text: "Ready" });
      const middle = box.center(box.construct(s.find("td"))).x;
      expect(box.center(s.textDrawn()).x).toBeCloseTo(middle, -1);
      await expectClock("left", s);
    });

    it("should show the clock clear of a name that hides its sparkline", async () => {
      const channel = await createChannel(DataType.UINT8);
      const enumeration = await createNames(createEntry("Open", 1));
      const s = await setup(
        { channel, enumeration, stalenessTimeout, sparkline },
        { cell: TALL, align: location.CENTER_LEFT },
      );
      await s.send(1);
      await expectClock("right", s);
    });
  });
});
