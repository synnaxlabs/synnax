// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type enumeration, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color, id } from "@synnaxlabs/x";
import { renderHook, waitFor } from "@testing-library/react";
import { createElement, type FC, type PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { Custom } from "@/schematic/node/common/custom";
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

describe("Custom.applies", () => {
  const fault: schematic.symbol.State = {
    type: "enumeration",
    key: "fault",
    name: "Fault",
    match: { type: "exact" },
    default: 2,
  };
  const states = new Map([[fault.key, fault]]);
  const onFault = (value: number): schematic.symbol.Look => ({
    key: "look",
    when: { type: "equals", state: fault.key, values: [value] },
  });

  it("should apply a look with no condition at every value", () => {
    expect(Custom.applies({ key: "look" }, new Map(), 5)).toBe(true);
  });

  it("should apply a look on a state with no value at the default of the state", () => {
    const values = new Map([["active", 1]]);
    expect(Custom.applies(onFault(2), states, values)).toBe(true);
    expect(Custom.applies(onFault(1), states, values)).toBe(false);
  });

  it("should not apply a look on a state that the symbol lacks", () => {
    expect(Custom.applies(onFault(2), new Map(), 2)).toBe(false);
  });

  describe("driven valve", () => {
    const VALVE = "0fdb5bf9-8929-4839-84f4-5bc0cda63344";
    const NORMALLY_OPEN = "18dd0627-e014-4c38-9fc8-cd077bdf3888";
    const statesOf = (enumeration: string) =>
      new Map<string, schematic.symbol.State>([
        [
          "valve",
          {
            type: "enumeration",
            key: "valve",
            name: "Valve",
            enumeration,
            match: { type: "exact" },
            default: 0,
          },
        ],
      ]);
    const on = (value: number): schematic.symbol.Look => ({
      key: "look",
      when: { type: "equals", state: "valve", values: [value] },
    });
    const noData = new Map([["valve", NaN]]);

    it.each([
      ["a valve", VALVE, 0],
      ["a normally open valve", NORMALLY_OPEN, 1],
    ])(
      "should apply only the shut look of %s whose channel has no data",
      (_, enumeration, shut) => {
        const states = statesOf(enumeration);
        expect(Custom.applies(on(shut), states, noData)).toBe(true);
        expect(Custom.applies(on(1 - shut), states, noData)).toBe(false);
      },
    );

    it("should apply the default look of a valve state with no source", () => {
      const states = statesOf(NORMALLY_OPEN);
      expect(Custom.applies(on(0), states, new Map())).toBe(true);
      expect(Custom.applies(on(1), states, new Map())).toBe(false);
    });
  });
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
    value: Custom.StateValues,
    spec: schematic.symbol.Spec = createValueSpec(),
  ): Promise<Custom.Paint[]> => {
    const { result } = renderHook(() => Custom.usePaints(spec, value), {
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

  it("should read one number as the value of every state", async () => {
    expect(await renderValues(1)).toEqual([
      { selectors: [".body"], fill: RED },
      { selectors: [".body"], fill: BLUE },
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
    value: Custom.StateValues,
    options?: Custom.UsePaintsParams,
  ): Promise<Custom.Paint[]> => {
    const { result } = renderHook(() => Custom.usePaints(spec, value, options), {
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

    it("should draw the theme gray for an entry with no color on a built-in drawing", async () => {
      expect(await renderPaints(createNoColorSpec(), 0, { builtin: true })).toEqual([
        { selectors: [".body"], fill: theme.legible(LIGHT.colors.gray.l11, LIGHT) },
      ]);
    });

    it("should draw the node color for an entry with no color on a custom drawing", async () => {
      expect(await renderPaints(createNoColorSpec(), 0, { nodeColor: NODE })).toEqual([
        { selectors: [".body"], fill: color.construct(NODE) },
      ]);
    });

    it("should draw the theme gray for an entry with no color on a custom drawing", async () => {
      expect(await renderPaints(createNoColorSpec(), 0)).toEqual([
        { selectors: [".body"], fill: LIGHT.colors.gray.l11 },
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

  describe("useEntryNames", () => {
    const state = (
      extra: Partial<schematic.symbol.EnumerationState> = {},
    ): schematic.symbol.State => ({
      ...schematic.symbol.enumerationStateZ.parse({
        type: "enumeration",
        key: "active",
        name: "Active",
        enumeration: valve,
      }),
      ...extra,
    });

    it.each([
      ["the name of the entry", new Map([["active", 2]]), "Fault"],
      ["no name for a value that names no entry", new Map([["active", 5]]), null],
      ["a blank with no value", new Map<string, number>(), ""],
      ["a blank with no data", new Map([["active", NaN]]), ""],
    ] as const)("should read %s", async (_, value, name) => {
      const { result } = renderHook(
        () => ({
          entry: Custom.useEntryNames(state({ default: 2 }), value),
          loaded: Custom.useEntryNames(state(), new Map([["active", 2]])),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.loaded.name).toBe("Fault"));
      expect(result.current.entry.name).toBe(name);
      expect(result.current.entry.names).toContain("Fault");
    });

    it("should be blank with no state", () => {
      const { result } = renderHook(() => Custom.useEntryNames(undefined, 1), {
        wrapper,
      });
      expect(result.current).toEqual({ name: "", names: [] });
    });
  });

  describe("useMatch", () => {
    // The entry fill shows once the enumeration loads.
    const createStateSpec = () =>
      createSpec({
        states: [
          { type: "enumeration", key: "active", name: "Active", enumeration: valve },
        ],
        looks: [
          { key: "fill", part: "body", fill: { type: "entry", state: "active" } },
        ],
      });

    it.each([
      ["a value that names no entry", new Map([["active", 5]]), true, false],
      ["a value that names an entry", new Map([["active", 1]]), false, false],
      ["a value that names an abnormal entry", new Map([["active", 2]]), false, true],
      ["no value", new Map<string, number>(), false, false],
      ["one number for every state", 5, false, false],
    ] as const)("should read %s", async (_, value, unmatched, abnormal) => {
      const spec = createStateSpec();
      const { result } = renderHook(
        () => ({
          match: Custom.useMatch(spec, value),
          paints: Custom.usePaints(spec, value),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.paints).not.toHaveLength(0));
      expect(result.current.match).toEqual({ unmatched, abnormal });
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
          0,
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
