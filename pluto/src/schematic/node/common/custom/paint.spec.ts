// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color as colorClient, type enumeration, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color, id } from "@synnaxlabs/x";
import { renderHook, waitFor } from "@testing-library/react";
import { createElement, type FC, type PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { Custom } from "@/schematic/node/common/custom";
import { createReadings } from "@/schematic/node/common/custom/testutil";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";

const fixed = (hex: string) => ({
  type: "fixed" as const,
  value: color.construct(hex),
});

const createSpec = (
  spec: Partial<schematic.symbol.New["data"]>,
): schematic.symbol.Spec =>
  schematic.symbol.specZ.parse({
    drawing: { type: "svg", markup: "<svg/>" },
    parts: [{ key: "body", name: "Body", selectors: [".body"] }],
    ...spec,
  });

describe("Custom.usePaints state values", () => {
  const RED = color.construct("#ff0000");
  const BLUE = color.construct("#0000ff");

  const createValueSpec = () =>
    createSpec({
      states: [
        { type: "enumeration", key: "a", name: "A", default: 1 },
        { type: "enumeration", key: "b", name: "B" },
        {
          type: "number",
          key: "level",
          name: "Level",
          bounds: { lower: 5, upper: 10 },
        },
      ],
      looks: [
        {
          key: "a",
          part: "body",
          when: { type: "equals", state: "a", values: [1] },
          fill: { type: "color", value: fixed("#ff0000") },
        },
        {
          key: "b",
          part: "body",
          when: { type: "equals", state: "b", values: [1] },
          fill: { type: "color", value: fixed("#0000ff") },
        },
        {
          key: "level",
          part: "body",
          when: { type: "equals", state: "level", values: [5] },
          hidden: true,
        },
      ],
    });

  const renderValues = async (
    value: number | ReadonlyMap<string, number>,
    spec: schematic.symbol.Spec = createValueSpec(),
  ): Promise<Custom.Paint[]> => {
    const readings = createReadings(spec, value);
    const { result } = renderHook(() => Custom.usePaints(spec, readings), {
      wrapper: createSynnaxWrapper({ client: null }),
    });
    await waitFor(() => expect(result.current).not.toHaveLength(0));
    return result.current;
  };

  it("should read each state by its key", async () => {
    const values = new Map([
      ["a", 0],
      ["b", 1],
      ["level", 7],
    ]);
    expect(await renderValues(values)).toEqual([{ selectors: [".body"], fill: BLUE }]);
  });

  it("should read a state with no value at its default", async () => {
    expect(await renderValues(new Map([["level", 7]]))).toEqual([
      { selectors: [".body"], fill: RED },
    ]);
  });

  it("should read a NaN value as no value", async () => {
    const values = new Map([
      ["a", NaN],
      ["b", NaN],
      ["level", NaN],
    ]);
    expect(await renderValues(values)).toEqual([
      { selectors: [".body"], fill: RED },
      { selectors: [".body"], hidden: true },
    ]);
  });

  it.each([
    ["no value", new Map<string, number>()],
    ["a NaN value", new Map([["a", NaN]])],
  ])(
    "should read a within state with %s at its default, with no match",
    async (_, values) => {
      const spec = createSpec({
        states: [
          {
            type: "enumeration",
            key: "a",
            name: "A",
            match: { type: "within", bounds: { lower: 50, upper: 100 } },
            default: 1,
          },
        ],
        looks: [
          {
            key: "a",
            part: "body",
            when: { type: "equals", state: "a", values: [1] },
            fill: { type: "color", value: fixed("#ff0000") },
          },
        ],
      });
      expect(await renderValues(values, spec)).toEqual([
        { selectors: [".body"], fill: RED },
      ]);
    },
  );

  it("should read a number state with no value at its lower bound", async () => {
    expect(await renderValues(new Map([["a", 0]]))).toEqual([
      { selectors: [".body"], hidden: true },
    ]);
  });
});
const LIGHT = theme.themeZ.parse(theme.SYNNAX_LIGHT);
const NODE = "#abcdef";
const BANDED_NODE = theme.legible(NODE, LIGHT);

describe("Custom.usePaints", () => {
  const client = createTestClient();
  let wrapper: FC<PropsWithChildren>;
  const Light: FC<PropsWithChildren> = ({ children }) =>
    createElement(
      wrapper,
      null,
      createElement(Theming.Provider, { theme: theme.SYNNAX_LIGHT }, children),
    );
  let valve: enumeration.Key;

  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    const created = await client.enumerations.create({
      name: `Paint valve ${id.create()}`,
      entries: [
        { key: "closed", value: 0, name: "Closed", color: fixed("#ff0000") },
        { key: "open", value: 1, name: "Open", color: fixed("#00ff00") },
        {
          key: "fault",
          value: 2,
          name: "Fault",
          abnormal: true,
          color: fixed("#000080"),
        },
        { key: "stop", value: 3, name: "Stop", color: fixed("#d6453d") },
      ],
    });
    valve = created.key;
  });

  const renderPaints = async (
    spec: schematic.symbol.Spec,
    value: number | ReadonlyMap<string, number>,
    options?: Custom.UsePaintsParams,
  ): Promise<Custom.Paint[]> => {
    const readings = createReadings(spec, value);
    const { result } = renderHook(() => Custom.usePaints(spec, readings, options), {
      wrapper: Light,
    });
    await waitFor(() => expect(result.current).not.toHaveLength(0));
    return result.current;
  };

  describe("entry paint", () => {
    const createEntrySpec = (match: schematic.symbol.Matcher = { type: "exact" }) =>
      createSpec({
        states: [
          {
            type: "enumeration",
            key: "active",
            name: "Active",
            enumeration: valve,
            match,
          },
        ],
        looks: [
          { key: "fill", part: "body", fill: { type: "entry", state: "active" } },
        ],
      });

    it("should draw the color of the entry that the value selects", async () => {
      expect(await renderPaints(createEntrySpec(), 1)).toEqual([
        { selectors: [".body"], fill: color.construct("#00ff00") },
      ]);
    });

    it("should draw the default entry for a value that no entry has", async () => {
      expect(await renderPaints(createEntrySpec(), 7)).toEqual([
        { selectors: [".body"], fill: color.construct("#ff0000") },
      ]);
    });

    it("should draw the entry of each state at its own value, or at its default", async () => {
      const spec = createSpec({
        states: [
          { type: "enumeration", key: "a", name: "A", enumeration: valve },
          { type: "enumeration", key: "b", name: "B", enumeration: valve, default: 2 },
        ],
        looks: [
          { key: "a", part: "body", fill: { type: "entry", state: "a" } },
          { key: "b", part: "body", fill: { type: "entry", state: "b" } },
        ],
      });
      expect(await renderPaints(spec, new Map([["a", 1]]))).toEqual([
        { selectors: [".body"], fill: color.construct("#00ff00") },
        { selectors: [".body"], fill: color.construct("#000080") },
      ]);
    });

    it.each([
      [1.05, "#00ff00"],
      [0.5, "#ff0000"],
      [1.1, "#ff0000"],
    ])("should read %d through a within match", async (value, hex) => {
      const spec = createEntrySpec({
        type: "within",
        bounds: { lower: 0.9, upper: 1.1 },
      });
      expect(await renderPaints(spec, value)).toEqual([
        { selectors: [".body"], fill: color.construct(hex) },
      ]);
    });
  });

  describe("contrast paint", () => {
    const createContrastSpec = () =>
      createSpec({
        states: [
          { type: "enumeration", key: "active", name: "Active", enumeration: valve },
        ],
        looks: [
          {
            key: "detail",
            part: "body",
            stroke: { type: "contrast", state: "active" },
          },
        ],
      });

    it.each([
      [1, "#000000e6"],
      [2, "#ffffffe6"],
      [3, "#ffffffe6"],
    ])(
      "should draw on entry %d the black or white that reads on it",
      async (v, hex) => {
        expect(await renderPaints(createContrastSpec(), v)).toEqual([
          { selectors: [".body"], stroke: color.construct(hex) },
        ]);
      },
    );
  });

  describe("looks", () => {
    const STROKE = {
      key: "stroke",
      part: "body",
      stroke: { type: "color" as const, value: fixed("#0000ff") },
    };

    it("should apply a look only while its condition holds", async () => {
      const spec = createSpec({
        states: [{ type: "enumeration", key: "active", name: "Active" }],
        looks: [
          STROKE,
          {
            key: "open",
            part: "body",
            when: { type: "equals", state: "active", values: [1] },
            fill: { type: "color", value: fixed("#00ff00") },
          },
        ],
      });
      const stroke = { selectors: [".body"], stroke: color.construct("#0000ff") };
      expect(await renderPaints(spec, 0)).toEqual([stroke]);
      expect(await renderPaints(spec, 1)).toEqual([
        stroke,
        { selectors: [".body"], fill: color.construct("#00ff00") },
      ]);
    });

    it("should draw a look with no part on the whole drawing", async () => {
      const spec = createSpec({ looks: [{ ...STROKE, part: undefined }] });
      expect(await renderPaints(spec, 0)).toEqual([
        { selectors: undefined, stroke: color.construct("#0000ff") },
      ]);
    });

    it("should draw node paint in the theme band of the node color", async () => {
      const spec = createSpec({
        looks: [{ key: "stroke", part: "body", stroke: { type: "node" } }],
      });
      expect(await renderPaints(spec, 0, { nodeColor: NODE })).toEqual([
        { selectors: [".body"], stroke: BANDED_NODE },
      ]);
    });
  });

  describe("named colors", () => {
    it("should follow the named colors of a look and of an entry", async () => {
      const [look, entry] = await client.colors.create([
        { name: `paint_${id.create()}`, light: "#112233" },
        { name: `paint_${id.create()}`, light: "#445566" },
      ]);
      const { key } = await client.enumerations.create({
        name: `Paint named ${id.create()}`,
        entries: [
          { key: "on", value: 1, name: "On", color: { type: "named", key: entry.key } },
        ],
      });
      const spec = createSpec({
        states: [{ type: "enumeration", key: "a", name: "A", enumeration: key }],
        looks: [
          {
            key: "look",
            part: "body",
            fill: { type: "color", value: { type: "named", key: look.key } },
          },
          { key: "entry", part: "body", fill: { type: "entry", state: "a" } },
        ],
      });
      const readings = createReadings(spec, 1);
      const { result } = renderHook(() => Custom.usePaints(spec, readings), {
        wrapper: Light,
      });
      const fills = () => result.current.map(({ fill }) => fill);
      await waitFor(() =>
        expect(fills()).toEqual([
          color.construct("#112233"),
          color.construct("#445566"),
        ]),
      );
      for (const named of [look, entry])
        await client.colors.dispatch(
          named.key,
          colorClient.set({ path: ["light"], value: color.construct("#778899") }),
        );
      await waitFor(() =>
        expect(fills()).toEqual([
          color.construct("#778899"),
          color.construct("#778899"),
        ]),
      );
    });
  });

  describe("theme band", () => {
    const WHITE = color.construct("#ffffff");
    const BANDED_WHITE = theme.legible(WHITE, LIGHT);
    const GREEN = color.construct("#00ff00");

    const createEntryFillSpec = () =>
      createSpec({
        states: [
          { type: "enumeration", key: "active", name: "Active", enumeration: valve },
        ],
        looks: [
          {
            key: "body",
            part: "body",
            stroke: { type: "color", value: fixed("#ffffff") },
            fill: { type: "entry", state: "active" },
          },
        ],
      });

    it("should band an entry fill on a built-in drawing", async () => {
      expect(await renderPaints(createEntryFillSpec(), 1, { builtin: true })).toEqual([
        {
          selectors: [".body"],
          stroke: BANDED_WHITE,
          fill: theme.legible(GREEN, LIGHT),
        },
      ]);
    });

    it("should keep an entry fill as stored on a custom drawing", async () => {
      expect(await renderPaints(createEntryFillSpec(), 1)).toEqual([
        { selectors: [".body"], stroke: BANDED_WHITE, fill: GREEN },
      ]);
    });

    it("should draw a color stroke in the band and a color fill as stored", async () => {
      const spec = createSpec({
        looks: [
          {
            key: "white",
            part: "body",
            stroke: { type: "color", value: fixed("#ffffff") },
            fill: { type: "color", value: fixed("#ffffff") },
          },
        ],
      });
      expect(await renderPaints(spec, 0)).toEqual([
        { selectors: [".body"], stroke: BANDED_WHITE, fill: WHITE },
      ]);
    });

    it("should draw a color fill in the band on a built-in drawing", async () => {
      const spec = createSpec({
        looks: [
          {
            key: "white",
            part: "body",
            fill: { type: "color", value: fixed("#ffffff") },
          },
        ],
      });
      expect(await renderPaints(spec, 0, { builtin: true })).toEqual([
        { selectors: [".body"], fill: BANDED_WHITE },
      ]);
    });

    const createNoColorSpec = () =>
      createSpec({
        states: [{ type: "enumeration", key: "active", name: "Active" }],
        looks: [
          { key: "fill", part: "body", fill: { type: "entry", state: "active" } },
        ],
      });

    it("should draw the node color for an entry with no color on a built-in drawing", async () => {
      const options = { builtin: true, nodeColor: NODE };
      expect(await renderPaints(createNoColorSpec(), 0, options)).toEqual([
        { selectors: [".body"], fill: BANDED_NODE },
      ]);
    });

    it("should draw the default color for an entry with no color on a built-in drawing", async () => {
      expect(await renderPaints(createNoColorSpec(), 0, { builtin: true })).toEqual([
        { selectors: [".body"], fill: theme.symbolColor(LIGHT) },
      ]);
    });

    it("should band a picked gray that equals the default color on a built-in drawing", async () => {
      const nodeColor = color.hex(theme.symbolColor(LIGHT));
      const fill = theme.legible(nodeColor, LIGHT);
      expect(fill).not.toEqual(theme.symbolColor(LIGHT));
      const options = { builtin: true, nodeColor };
      expect(await renderPaints(createNoColorSpec(), 0, options)).toEqual([
        { selectors: [".body"], fill },
      ]);
    });

    it("should draw the node color for an entry with no color on a custom drawing", async () => {
      expect(await renderPaints(createNoColorSpec(), 0, { nodeColor: NODE })).toEqual([
        { selectors: [".body"], fill: color.construct(NODE) },
      ]);
    });

    it("should draw the default color for an entry with no color on a custom drawing", async () => {
      expect(await renderPaints(createNoColorSpec(), 0)).toEqual([
        { selectors: [".body"], fill: theme.symbolColor(LIGHT) },
      ]);
    });

    it.each([
      [true, BANDED_NODE],
      [false, color.construct(NODE)],
    ])(
      "should band a node fill only on a built-in drawing: %s",
      async (builtin, fill) => {
        const spec = createSpec({
          looks: [{ key: "fill", part: "body", fill: { type: "node" } }],
        });
        expect(await renderPaints(spec, 0, { builtin, nodeColor: NODE })).toEqual([
          { selectors: [".body"], fill },
        ]);
      },
    );

    it("should draw contrast on the entry color as a built-in drawing shows it", async () => {
      const spec = createSpec({
        states: [{ type: "enumeration", key: "active", name: "Active" }],
        looks: [
          {
            key: "detail",
            part: "body",
            stroke: { type: "contrast", state: "active" },
          },
        ],
      });
      const options = { builtin: true, nodeColor: "#ffffff" };
      expect(await renderPaints(spec, 0, options)).toEqual([
        { selectors: [".body"], stroke: color.construct("#ffffffe6") },
      ]);
    });
  });

  describe("useEntries", () => {
    // The fill shows once the enumeration loads.
    const createStateSpec = () =>
      createSpec({
        states: [
          { type: "enumeration", key: "active", name: "Active", enumeration: valve },
          { type: "enumeration", key: "plain", name: "Plain" },
          { type: "number", key: "level", name: "Level" },
        ],
        looks: [
          { key: "fill", part: "body", fill: { type: "entry", state: "active" } },
        ],
      });

    const renderEntries = async (values: ReadonlyMap<string, number>) => {
      const spec = createStateSpec();
      const readings = createReadings(spec, values);
      const { result } = renderHook(
        () => ({
          entries: Custom.useEntries(spec, readings),
          paints: Custom.usePaints(spec, readings),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.paints).not.toHaveLength(0));
      return result.current.entries;
    };

    it.each([
      ["the entry that a value names", new Map([["active", 2]]), "Fault"],
      ["no entry for a value that names none", new Map([["active", 5]]), null],
      ["nothing with no source", new Map<string, number>(), undefined],
      ["nothing with no data", new Map([["active", NaN]]), undefined],
    ] as const)("should find %s", async (_, values, name) => {
      const found = (await renderEntries(values)).get("active");
      expect(found?.entry == null ? found?.entry : found.entry.name).toBe(name);
      expect(found?.enumeration?.entries.map((e) => e.name)).toContain("Fault");
    });

    it("should find no enumeration for a state that has none, and skip numbers", async () => {
      const entries = await renderEntries(
        new Map([
          ["plain", 1],
          ["level", 1],
        ]),
      );
      expect(entries.get("plain")).toEqual({ enumeration: undefined, entry: null });
      expect(entries.has("level")).toBe(false);
    });

    it("should find nothing with no spec", () => {
      const { result } = renderHook(
        () => Custom.useEntries(undefined, Custom.NO_READINGS),
        { wrapper },
      );
      expect(result.current).toEqual(new Map());
    });
  });
});

describe("Custom.usePaints theme paint", () => {
  const DARK = theme.themeZ.parse(theme.SYNNAX_DARK);
  const STEPS: Array<[schematic.symbol.GrayRole, keyof theme.Theme["colors"]["gray"]]> =
    [
      ["ground", "l0"],
      ["box", "l1"],
      ["wall", "l6"],
      ["quiet", "l7"],
      ["line", "l8"],
      ["rest", "l9"],
      ["text", "l10"],
      ["key", "l11"],
    ];

  const renderIn = async (
    spec: theme.ThemeSpec,
    role: schematic.symbol.GrayRole,
    builtin: boolean,
  ): Promise<Custom.Paint[]> => {
    const paint: schematic.symbol.Paint = { type: "theme", role };
    const wrapper = createSynnaxWrapper({ client: null });
    const Themed: FC<PropsWithChildren> = ({ children }) =>
      createElement(
        wrapper,
        null,
        createElement(Theming.Provider, { theme: spec }, children),
      );
    const { result } = renderHook(
      () =>
        Custom.usePaints(
          createSpec({
            looks: [{ key: "wall", part: "body", stroke: paint, fill: paint }],
          }),
          Custom.NO_READINGS,
          { builtin, nodeColor: NODE },
        ),
      { wrapper: Themed },
    );
    await waitFor(() => expect(result.current).not.toHaveLength(0));
    return result.current;
  };

  it.each(STEPS)(
    "should draw the %s role in the %s gray of each theme",
    async (role, step) => {
      for (const [spec, parsed] of [
        [theme.SYNNAX_LIGHT, LIGHT],
        [theme.SYNNAX_DARK, DARK],
      ] as const)
        expect(await renderIn(spec, role, false)).toEqual([
          {
            selectors: [".body"],
            stroke: parsed.colors.gray[step],
            fill: parsed.colors.gray[step],
          },
        ]);
    },
  );

  it("should draw a theme gray on a built-in drawing without banding it", async () => {
    expect(await renderIn(theme.SYNNAX_DARK, "wall", true)).toEqual([
      { selectors: [".body"], stroke: DARK.colors.gray.l6, fill: DARK.colors.gray.l6 },
    ]);
  });
});
