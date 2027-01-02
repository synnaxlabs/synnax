// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, schematic } from "@synnaxlabs/client";
import { deep, location, TimeSpan, uuid } from "@synnaxlabs/x";
import { fireEvent } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CreatePromptStub } from "@/enumeration/testutil";
import { Node } from "@/schematic/node";
import { GroupBox } from "@/schematic/node/groupBox";
import { createSynnaxWrapper, renderForm } from "@/testutil";

const createSetpoint = (input: object = {}): Node.Config =>
  schematic.nodeConfigZ.parse({ variant: "setpoint", ...input });

describe("Schematic.Node.resolveSpec", () => {
  it("should return the registered spec for a variant", () => {
    expect(Node.resolveSpec("tank")).toBe(Node.REGISTRY.tank);
  });

  it("should throw NotFoundError for an unknown variant", () => {
    expect(() => Node.resolveSpec("not-a-symbol")).toThrow(NotFoundError);
  });
});

describe("Schematic.Node.REGISTRY", () => {
  it("groupBox should exist in the registry", () => {
    expect(Node.REGISTRY).toHaveProperty(GroupBox.VARIANT);
  });
});

describe("Schematic.Node.isConfig", () => {
  it("should accept a node config", () => {
    expect(Node.isConfig(Node.createConfig({ variant: "tank" }))).toBe(true);
  });

  it("should accept a group box config", () => {
    expect(Node.isConfig(Node.createConfig({ variant: GroupBox.VARIANT }))).toBe(true);
  });

  it("should reject an edge config", () => {
    expect(Node.isConfig(schematic.pipeEdgeConfigZ.parse({ variant: "pipe" }))).toBe(
      false,
    );
  });
});

const createBuiltin = (
  name: string,
  ends?: schematic.Ends,
): schematic.SymbolNodeConfig =>
  schematic.symbolNodeConfigZ.parse({
    variant: "symbol",
    spec: { type: "builtin", name },
    ends,
  });

describe("Schematic.Node.teeLookOf", () => {
  it.each([
    ["olet_tee", "olet"],
    ["block_tee", "block"],
  ])("should draw the body of %s over its own ends", (name, body) => {
    expect(Node.teeLookOf(createBuiltin(name, "flanged"), "welded")).toBe(body);
  });

  it("should draw the ends look of the tee", () => {
    expect(Node.teeLookOf(createBuiltin("t_junction", "flanged"), "welded")).toBe(
      "flanged",
    );
  });

  it("should draw the schematic's ends look at a tee with none", () => {
    expect(Node.teeLookOf(createBuiltin("cross_junction"), "welded")).toBe("welded");
  });
});

describe("Schematic.Node.isInline", () => {
  const INLINE = [...Node.BUILTINS.keys()].filter((name) =>
    Node.isInline(createBuiltin(name)),
  );

  const symbolsOf = (group: string): string[] =>
    Object.values(Node.SET_GROUPS)
      .flat()
      .filter(({ name }) => name === group)
      .flatMap(({ symbols }) => symbols)
      .filter((name) => Node.BUILTINS.has(name));

  it.each([
    ...symbolsOf("Flowmeters"),
    "check_valve",
    "regulator",
    "mass_flow_controller",
    "iso_check_valve",
    "iso_filter",
  ])("should be true for %s, which has one stream", (name) => {
    expect(INLINE).toContain(name);
  });

  it("should be true for no symbol that takes a command", () => {
    const commanded = INLINE.filter(
      (name) => Node.BUILTINS.get(name)?.commands.length !== 0,
    );
    expect(commanded).toEqual([]);
  });

  it.each([
    ["Vessels", symbolsOf("Vessels")],
    ["Heat exchangers", ["heat_exchanger_general", "heat_exchanger_jacketed"]],
    ["Cryogenics", ["dewar", "phase_separator", "cold_trap"]],
    ["Propulsion", ["injector"]],
    ["Sensors", ["differential_pressure_transmitter"]],
    ["Power", symbolsOf("Power")],
    ["Control hardware", symbolsOf("Control hardware")],
  ])("should be false for symbols of %s with more than one stream", (_, names) => {
    expect(names.every((name) => Node.BUILTINS.has(name))).toBe(true);
    expect(names.filter((name) => INLINE.includes(name))).toEqual([]);
  });

  it("should be false for a custom symbol", () => {
    const spec = { type: "custom", key: uuid.create() };
    const config = schematic.symbolNodeConfigZ.parse({ variant: "symbol", spec });
    expect(Node.isInline(config)).toBe(false);
  });

  it("should be false for a tank", () => {
    expect(Node.isInline(Node.createConfig({ variant: "tank" }))).toBe(false);
  });
});

describe("Schematic.Node.takesReadout", () => {
  const VALVE = uuid.create();
  const PUMP = uuid.create();
  const SPECS = new Map([
    [VALVE, Node.BUILTINS.get("valve")],
    [PUMP, Node.BUILTINS.get("pump")],
  ]);
  const specOf: Node.SpecOf = (key) => SPECS.get(key);
  const createCustom = (key: string) =>
    schematic.nodeConfigZ.parse({ variant: "symbol", spec: { type: "custom", key } });

  it.each([
    "valve",
    "solenoid_valve",
    "normally_open_solenoid_valve",
    "four_way_valve",
    "relief_valve",
    "breather_valve",
    "iso_gate_valve",
    "pump",
    "compressor",
    "iso_pump",
    "switch",
    "process_switch",
    "light",
    "agitator",
  ])("should take a readout on %s", (name) => {
    expect(Node.takesReadout(createBuiltin(name), specOf)).toBe(true);
  });

  it.each([
    "check_valve",
    "regulator",
    "mass_flow_controller",
    "flange",
    "instrument_bubble",
  ])("should take no readout on %s, which has no state to name", (name) => {
    expect(Node.takesReadout(createBuiltin(name), specOf)).toBe(false);
  });

  it("should take a readout on a custom symbol with the state of a valve", () => {
    expect(Node.takesReadout(createCustom(VALVE), specOf)).toBe(true);
  });

  it("should take a readout on a custom symbol with the states of a pump", () => {
    expect(Node.takesReadout(createCustom(PUMP), specOf)).toBe(true);
  });

  it("should take no readout on a custom symbol that is not loaded", () => {
    expect(Node.takesReadout(createCustom(uuid.create()), specOf)).toBe(false);
  });

  it("should take no readout on a symbol that was deleted", () => {
    const config = schematic.nodeConfigZ.parse({
      variant: "symbol",
      spec: { type: "missing", key: uuid.create() },
    });
    expect(Node.takesReadout(config, specOf)).toBe(false);
  });

  it("should take no readout on another variant", () => {
    expect(Node.takesReadout(Node.createConfig({ variant: "tank" }), specOf)).toBe(
      false,
    );
  });
});

describe("Schematic.Node.showsReadout", () => {
  const specOf: Node.SpecOf = () => undefined;
  const rate = schematic.stateBindingZ.parse({
    key: "rate",
    source: { type: "channel", key: 7 },
  });

  it.each([
    ["a valve", createBuiltin("valve")],
    [
      "a pump with a rate",
      schematic.symbolNodeConfigZ.parse({
        variant: "symbol",
        spec: { type: "builtin", name: "pump" },
        states: [rate],
      }),
    ],
  ] as [string, schematic.SymbolNodeConfig][])(
    "should show the readout of %s by default",
    (_, config) => {
      expect(Node.showsReadout(config, specOf)).toBe(true);
    },
  );

  it.each([
    ["an on/off pump", "pump"],
    ["a switch", "switch"],
    ["a contact", "process_switch"],
    ["a light", "light"],
    ["a symbol with no readout", "regulator"],
  ])("should hide the readout of %s by default", (_, name) => {
    expect(Node.showsReadout(createBuiltin(name), specOf)).toBe(false);
  });

  it("should follow the choice that the config stores", () => {
    const valve = createBuiltin("valve");
    expect(Node.showsReadout({ ...valve, readout: { hidden: true } }, specOf)).toBe(
      false,
    );
    const pump = createBuiltin("pump");
    expect(Node.showsReadout({ ...pump, readout: { hidden: false } }, specOf)).toBe(
      true,
    );
  });
});

describe("Schematic.Node.itemsOf", () => {
  const context = (overrides: Partial<Node.ItemsContext> = {}): Node.ItemsContext => ({
    specOf: () => undefined,
    name: "Vent",
    deleted: new Set(),
    ...overrides,
  });
  const itemsOf = (input: object): string[] =>
    Node.itemsOf(
      schematic.symbolNodeConfigZ.parse({
        variant: "symbol",
        spec: { type: "builtin", name: "valve" },
        ...input,
      }),
      context(),
    ).map(({ itemKey, location }) => `${itemKey} ${location}`);
  const states = [{ key: "active", source: { type: "channel", key: 7 } }];

  it("should give the label and a readout that has a channel", () => {
    expect(itemsOf({ states })).toEqual(["label top", "readout bottom"]);
  });

  it("should start the readout away from the actuator", () => {
    expect(itemsOf({ states, orientation: "top" })).toEqual([
      "label top",
      "readout right",
    ]);
  });

  it.each([
    ["a readout with no channel", {}, ["label top"]],
    ["a hidden readout", { states, readout: { hidden: true } }, ["label top"]],
    ["a hidden label", { states, label: { hidden: true } }, ["readout bottom"]],
  ])("should leave out %s", (_, input, expected) => {
    expect(itemsOf(input)).toEqual(expected);
  });

  describe("a tank", () => {
    const createTank = (input: object): schematic.TankNodeConfig =>
      schematic.tankNodeConfigZ.parse({ variant: "tank", ...input });
    const placed = (input: object): string[] =>
      Node.itemsOf(createTank(input), context()).map(
        ({ itemKey, location }) => `${itemKey} ${location}`,
      );
    const shown = { channel: 7, readoutVisible: true };

    it.each([
      ["in the center of a wide tank", 125, "readout center"],
      ["in the center of a tank of 100 px", 100, "readout center"],
      ["above a narrow tank", 99, "readout top"],
    ])("should start the readout %s", (_, width, expected) => {
      const dimensions = { width, height: 200 };
      expect(placed({ ...shown, dimensions })).toEqual(["label top", expected]);
    });

    it.each([
      ["that is off", { channel: 7 }],
      ["with no channel", { readoutVisible: true }],
      ["of a jacket", { ...shown, jacketCoverage: 60 }],
    ])("should leave out a readout %s", (_, input) => {
      expect(placed(input)).toEqual(["label top"]);
    });

    it.each([
      [{ channel: 7, scaleVisible: true }, "right"],
      [{ channel: 7, scaleVisible: true, scaleSide: "left" }, "left"],
      [{ channel: 7, scaleSide: "left" }, undefined],
      [{ scaleVisible: true }, undefined],
      [{ channel: 7, scaleVisible: true, jacketCoverage: 60 }, undefined],
    ])("should show the scale of %o on the side %s", (input, expected) => {
      expect(Node.scaleSideOf(createTank(input))).toBe(expected);
    });

    it("should show no scale beside another symbol", () => {
      expect(Node.scaleSideOf(Node.createConfig({ variant: "scale" }))).toBeUndefined();
    });

    it("should hold its name and its readout inside", () => {
      expect(Node.insideOf(createTank({}))).toEqual({
        starts: false,
        holds: ["label", "readout"],
      });
    });
  });

  it("should give the control icon once a command has a channel", () => {
    const keysOf = (input: object, overrides?: Partial<Node.ItemsContext>) => {
      const config = createSetpoint(input);
      if (!Node.isLabeled(config)) throw new Error("the setpoint has no label");
      return Node.itemsOf(config, context(overrides)).map((i) => i.itemKey);
    };
    const commandChannel = 9;
    expect(keysOf({})).toEqual(["label"]);
    expect(keysOf({ commandChannel })).toEqual(["control", "label"]);
    expect(keysOf({ commandChannel, control: { hidden: true } })).toEqual(["label"]);
    expect(keysOf({ commandChannel, disabled: true })).toEqual(["label"]);
    expect(keysOf({ commandChannel }, { deleted: new Set([9]) })).toEqual(["label"]);
    expect(keysOf({ commandChannel }, { name: "" })).toEqual(["control"]);
  });

  it.each([
    ["button", "state", ["control"]],
    ["button", "command", []],
    ["setpoint", "state", []],
  ] as const)(
    "should give the control icon of a %s whose %s was deleted only if it works",
    (variant, slot, expected) => {
      const channels = { state: 4, command: 5 };
      const config = Node.bind(Node.createConfig({ variant }), channels);
      if (!Node.isLabeled(config)) throw new Error(`the ${variant} has no label`);
      const deleted = new Set([channels[slot]]);
      const items = Node.itemsOf(config, context({ name: "", deleted }));
      expect(items.map((i) => i.itemKey)).toEqual(expected);
    },
  );

  it.each(["button", "off_page_reference", "text_box"] as const)(
    "should leave out the label of a %s, which is its face",
    (variant) => {
      const config = schematic.nodeConfigZ.parse({ variant });
      if (!Node.isLabeled(config)) throw new Error(`the ${variant} has no label`);
      expect(Node.itemsOf(config, context()).map((i) => i.itemKey)).not.toContain(
        "label",
      );
    },
  );
});

describe("Schematic.Node.iconRoomOf", () => {
  const commandChannel = 9;

  it.each([
    ["a command", { commandChannel }, true],
    ["no command", {}, false],
    ["a hidden control icon", { commandChannel, control: { hidden: true } }, false],
    ["no use of its command", { commandChannel, disabled: true }, false],
  ])("should keep room for an icon that a node with %s draws", (_, input, draws) => {
    const config = createSetpoint(input);
    if (!Node.isLabeled(config)) throw new Error("the setpoint has no label");
    const context = { specOf: () => undefined, name: "", deleted: new Set<number>() };
    const items = Node.itemsOf(config, context).map((i) => i.itemKey);
    expect(items.includes("control")).toBe(draws);
    expect(Node.iconRoomOf(config)).toBe(draws ? "bottom" : undefined);
  });

  it("should keep the room above a node with its label below", () => {
    const config = createSetpoint({ commandChannel });
    if (!Node.isLabeled(config)) throw new Error("the setpoint has no label");
    const places = Node.moveLabel(config, "bottom");
    expect(Node.iconRoomOf({ ...config, places })).toBe("top");
  });

  it("should keep no room beside a readout", () => {
    const states = [{ key: "active", source: { type: "channel", key: 7 } }];
    const config = schematic.symbolNodeConfigZ.parse({
      variant: "symbol",
      spec: { type: "builtin", name: "valve" },
      commands: [{ key: "active", channel: commandChannel }],
      states,
    });
    expect(Node.iconRoomOf(config)).toBeUndefined();
    expect(Node.iconRoomOf({ ...config, states: [] })).toBe("bottom");
  });
});

describe("Schematic.Node.withReadoutShown", () => {
  const specOf: Node.SpecOf = () => undefined;

  it("should store a choice that differs from the default of the symbol", () => {
    expect(Node.withReadoutShown(createBuiltin("light"), specOf, true).readout).toEqual(
      { hidden: false },
    );
    expect(
      Node.withReadoutShown(createBuiltin("valve"), specOf, false).readout,
    ).toEqual({ hidden: true });
  });

  it("should clear a choice that is the default of the symbol", () => {
    const valve = { ...createBuiltin("valve"), readout: { hidden: true } };
    const next = Node.withReadoutShown(valve, specOf, true);
    expect(next.readout.hidden).toBeUndefined();
    expect(Node.showsReadout(next, specOf)).toBe(true);
  });

  it("should leave a config that takes no readout as it is", () => {
    const regulator = createBuiltin("regulator");
    expect(Node.withReadoutShown(regulator, specOf, true)).toBe(regulator);
  });
});

describe("Schematic.Node.takesEnds", () => {
  it.each(["t_junction", "valve", "rotary_mixer"])("should take ends on %s", (name) => {
    expect(Node.takesEnds(createBuiltin(name))).toBe(true);
  });

  it.each([
    "olet_tee",
    "block_tee",
    "union",
    "agitator",
    "side_entry_agitator",
    "heat_exchanger_plate",
    "vacuum_chamber",
    "ion_pump",
    "vacuum_gauge",
    "residual_gas_analyzer",
    "leak_detector",
  ])("should take no ends on %s, which draws its own", (name) =>
    expect(Node.takesEnds(createBuiltin(name))).toBe(false),
  );

  it.each([
    ["cryopump", ["1"], ["2", "3"]],
    ["cold_trap", ["1", "2"], ["3"]],
  ] as const)(
    "should take ends only on the unflanged ports of %s",
    (name, fixed, open) => {
      const config = createBuiltin(name);
      expect(Node.takesEnds(config)).toBe(true);
      for (const port of fixed) expect(Node.takesEnds(config, port)).toBe(false);
      for (const port of open) expect(Node.takesEnds(config, port)).toBe(true);
    },
  );

  it("should take ends on a tank", () => {
    expect(Node.takesEnds(Node.createConfig({ variant: "tank" }))).toBe(true);
  });

  it("should take no ends on a variant that pipes do not join", () => {
    expect(Node.takesEnds(createSetpoint())).toBe(false);
  });
});

describe("Schematic.Node.createConfig", () => {
  it("should fill the schema defaults for the variant", () => {
    const config = Node.createConfig({ variant: "readout" });
    expect(config.variant).toBe("readout");
    expect(config.inlineSize).toBeUndefined();
    expect(config.stalenessTimeout).toBe(TimeSpan.seconds(30).nanoseconds);
  });

  it("should give a label no text of its own, so that it draws the name", () => {
    expect(Node.createConfig({ variant: "tank" }).label.text).toBe("");
  });

  it("should keep the input's fields over the defaults", () => {
    const config = Node.createConfig({ variant: "readout", channel: 42, units: "bar" });
    expect(config.channel).toBe(42);
    expect(config.units).toBe("bar");
  });

  it("should write the spec's value into a new text box", () => {
    expect(Node.createConfig({ variant: "text_box" }).value).toBe("Text box");
  });

  it("should keep a text box value the input sets", () => {
    expect(Node.createConfig({ variant: "text_box", value: "" }).value).toBe("");
  });

  it("should reject an unknown variant", () => {
    expect(() => Node.createConfig({ variant: "not-a-symbol" } as never)).toThrow(
      "No matching discriminator",
    );
  });
});

describe("Schematic.Node.symbolKey", () => {
  it("should return the variant of a built-in symbol", () => {
    expect(Node.symbolKey(Node.createConfig({ variant: "tank" }))).toBe("tank");
  });

  it("should return the name of the built-in that a symbol node draws", () => {
    const config = Node.createConfig({
      variant: "symbol",
      spec: { type: "builtin", name: "ball_valve" },
    });
    expect(Node.symbolKey(config)).toBe("ball_valve");
  });

  it("should return the key of the custom symbol that a symbol node draws", () => {
    const key = uuid.create();
    const config = Node.createConfig({
      variant: "symbol",
      spec: { type: "custom", key },
    });
    expect(Node.symbolKey(config)).toBe(key);
  });

  it("should return the key of a missing symbol that a symbol node draws", () => {
    const config = Node.createConfig({
      variant: "symbol",
      spec: { type: "missing", key: "gone" },
    });
    expect(Node.symbolKey(config)).toBe("gone");
  });
});

describe("Schematic.Node.channelsOf", () => {
  it("should return the channel that a value reads", () => {
    expect(
      Node.channelsOf(Node.createConfig({ variant: "readout", channel: 12 })),
    ).toEqual([12]);
  });

  it.each(["gauge", "scale", "tank"] as const)(
    "should return the target of a %s after its value",
    (variant) => {
      const channelsOf = (targetChannel: number) =>
        Node.channelsOf(Node.createConfig({ variant, channel: 12, targetChannel }));
      expect(channelsOf(9)).toEqual([12, 9]);
      expect(channelsOf(0)).toEqual([12]);
    },
  );

  it("should return the state channel and leave out the command channel", () => {
    expect(
      Node.channelsOf(createSetpoint({ stateChannel: 3, commandChannel: 4 })),
    ).toEqual([3]);
  });

  it("should return each channel that the states of a symbol read, once", () => {
    const config = Node.createConfig({
      variant: "symbol",
      spec: { type: "builtin", name: "valve" },
      states: [
        { key: "open", source: { type: "channel", key: 7, command: 8 } },
        { key: "closed", source: { type: "channel", key: 7 } },
        { key: "local", source: { type: "local", value: 1 } },
      ],
    });
    expect(Node.channelsOf(config)).toEqual([7]);
  });

  it("should return no channels for a symbol with none set", () => {
    expect(Node.channelsOf(Node.createConfig({ variant: "readout" }))).toEqual([]);
    expect(Node.channelsOf(Node.createConfig({ variant: "tank" }))).toEqual([]);
  });
});

describe("Schematic.Node.defaultName", () => {
  const ofSymbol = (spec: schematic.SymbolNodeConfig["spec"]): Node.Config =>
    Node.createConfig({ variant: "symbol", spec });

  it("should return the name of the spec", () => {
    expect(Node.defaultName(Node.createConfig({ variant: "tank" }))).toBe("Tank");
  });

  it("should return the label of a built-in symbol", () => {
    const config = ofSymbol({ type: "builtin", name: "normally_open_solenoid_valve" });
    expect(Node.defaultName(config)).toBe("Normally open solenoid");
  });

  it.each(["text_box", "line", "group_box"] as const)(
    "should leave a %s without a name, as it draws no label",
    (variant) => expect(Node.defaultName(Node.createConfig({ variant }))).toBe(""),
  );

  it("should return the name of a custom symbol when the caller knows it", () => {
    const config = ofSymbol({ type: "custom", key: uuid.create() });
    expect(Node.defaultName(config, "Injector")).toBe("Injector");
    expect(Node.defaultName(config)).toBeUndefined();
  });
});

describe("Schematic.Node.followName", () => {
  it("should take the default of the new symbol over the default of the old", () => {
    expect(Node.followName("Gate valve", "Gate valve", "Ball valve")).toBe(
      "Ball valve",
    );
  });

  it("should keep a name that a person wrote", () => {
    expect(Node.followName("OX-1", "Gate valve", "Ball valve")).toBe("OX-1");
  });

  it("should keep the name when the new symbol has no known default", () => {
    expect(Node.followName("Gate valve", "Gate valve", undefined)).toBe("Gate valve");
  });
});

describe("Schematic.Node.builtinLabel", () => {
  it("should return the label of the variant that draws the built-in", () => {
    expect(Node.builtinLabel("valve")).toBe("Valve");
  });

  it("should label a built-in that no variant draws", () => {
    expect(Node.builtinLabel("normally_open_solenoid_valve")).toBe(
      "Normally open solenoid",
    );
  });

  it("should label every built-in", () => {
    for (const name of Node.BUILTINS.keys())
      expect(Node.builtinLabel(name)).toBeDefined();
  });

  it.each(["not_a_symbol", "constructor", "symbol"])(
    "should return undefined for %s, which no built-in has",
    (name) => expect(Node.builtinLabel(name)).toBeUndefined(),
  );
});

describe("Schematic.Node.builtinName", () => {
  it("should return the toolbar name of the built-in", () => {
    expect(Node.builtinName("angled_valve")).toBe("Angled");
  });

  it("should name a built-in that no variant draws", () => {
    expect(Node.builtinName("normally_open_solenoid_valve")).toBe(
      "Normally open solenoid",
    );
  });

  it("should name every built-in", () => {
    for (const name of Node.BUILTINS.keys())
      expect(Node.builtinName(name)).toBeDefined();
  });

  it.each(["not_a_symbol", "constructor", "symbol"])(
    "should return undefined for %s, which no built-in has",
    (name) => expect(Node.builtinName(name)).toBeUndefined(),
  );
});

describe("Schematic.Node.changeConfig", () => {
  it("should keep the wrap width of a symbol that changes to a button", () => {
    const tank = Node.createConfig({ variant: "tank", label: { maxInlineSize: 80 } });
    const changed = Node.changeConfig(tank, { variant: "button" });
    expect(changed.label.maxInlineSize).toBe(80);
  });

  it("should keep the size of a field that changes", () => {
    const input = Node.createConfig({ variant: "input", size: "large" });
    expect(Node.changeConfig(input, { variant: "button" }).size).toBe("large");
  });

  it.each([
    ["without names", undefined, "psi"],
    ["with names, which ignores them", uuid.create(), ""],
  ])("should give a select the units of a readout %s", (_, enumeration, units) => {
    const readout = Node.createConfig({
      variant: "readout",
      units: "psi",
      enumeration,
    });
    expect(Node.changeConfig(readout, { variant: "select" }).units).toBe(units);
  });

  it("should keep each field the new variant accepts", () => {
    const setpoint = createSetpoint({
      label: { text: "OX-1" },
      orientation: "top",
      stateChannel: 12,
    });
    const changed = Node.changeConfig(setpoint, {
      variant: "symbol",
      spec: { type: "builtin", name: "solenoid_valve" },
    });
    expect(changed).toMatchObject({
      variant: "symbol",
      spec: { type: "builtin", name: "solenoid_valve" },
      label: { text: "OX-1" },
      orientation: "top",
    });
  });

  const VALVE = {
    variant: "symbol",
    spec: { type: "builtin", name: "valve" },
  } as const;

  describe.each([
    ["a tank that changes to a valve", { variant: "tank" }, VALVE],
    ["a valve that changes to a tank", VALVE, { variant: "tank" }],
  ] as const)("on %s", (_, from, to) => {
    it.each(location.OUTER_LOCATIONS)(
      "should keep the label on its side of the screen, turned to the %s",
      (orientation) => {
        const base = Node.createConfig({ ...from, orientation });
        for (const side of location.OUTER_LOCATIONS) {
          const config = { ...base, places: Node.moveLabel(base, side) };
          expect(Node.labelSide(Node.changeConfig(config, to))).toBe(side);
        }
      },
    );
  });

  it("should drop the fields the new variant does not accept", () => {
    const setpoint = createSetpoint({ stateChannel: 12 });
    const changed = Node.changeConfig(setpoint, { variant: "tank" });
    expect(changed.variant).toBe("tank");
    expect(changed).not.toHaveProperty("stateChannel");
  });

  it("should fill the new variant's defaults", () => {
    const changed = Node.changeConfig(Node.createConfig({ variant: "box" }), {
      variant: "readout",
    });
    expect(changed.inlineSize).toBeUndefined();
    expect(changed.stalenessTimeout).toBe(TimeSpan.seconds(30).nanoseconds);
  });

  it("should take the spec of the new symbol node and keep its bindings", () => {
    const config = Node.createConfig({
      variant: "symbol",
      spec: { type: "builtin", name: "valve" },
      states: [{ key: "active", source: { type: "channel", key: 12 } }],
      commands: [{ key: "open", channel: 13 }],
    });
    const changed = Node.changeConfig(config, {
      variant: "symbol",
      spec: { type: "builtin", name: "ball_valve" },
    });
    expect(changed).toMatchObject({
      spec: { type: "builtin", name: "ball_valve" },
      states: [{ key: "active", source: { type: "channel", key: 12 } }],
      commands: [{ key: "open", channel: 13 }],
    });
  });

  it("should throw for an unknown variant", () => {
    const config = Node.createConfig({ variant: "tank" });
    expect(() =>
      Node.changeConfig(config, { variant: "not-a-symbol" } as never),
    ).toThrow("No matching discriminator");
  });
});

const builtin = (name: string): schematic.symbol.Spec => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`no built-in ${name}`);
  return spec;
};

const createSymbol = (
  name: string,
  states: schematic.StateBinding[] = [],
): schematic.SymbolNodeConfig =>
  Node.createConfig({ variant: "symbol", spec: { type: "builtin", name }, states });

const channelBinding = (
  key: string,
  source: Omit<schematic.ChannelSource, "type">,
): schematic.StateBinding =>
  schematic.stateBindingZ.parse({ key, source: { type: "channel", ...source } });

describe("Schematic.Node.slotChannelsOf", () => {
  it("should read the channel of a value as its state", () => {
    expect(
      Node.slotChannelsOf(Node.createConfig({ variant: "readout", channel: 4 })),
    ).toEqual({
      state: 4,
      command: undefined,
    });
  });

  it("should read the state and command channels of a setpoint", () => {
    expect(
      Node.slotChannelsOf(createSetpoint({ stateChannel: 4, commandChannel: 5 })),
    ).toEqual({ state: 4, command: 5 });
  });

  it("should leave out a slot that holds no channel", () => {
    expect(Node.slotChannelsOf(createSetpoint())).toEqual({
      state: undefined,
      command: undefined,
    });
  });

  it("should read the first binding of a symbol node that reads a channel", () => {
    const config = createSymbol("valve", [
      schematic.stateBindingZ.parse({ key: "a", source: { type: "local", value: 1 } }),
      channelBinding("active", { key: 4, command: 5 }),
    ]);
    expect(Node.slotChannelsOf(config)).toEqual({ state: 4, command: 5 });
  });

  it("should read the binding of the first state of the spec", () => {
    const config = createSymbol("valve", [
      channelBinding("other", { key: 6 }),
      channelBinding("active", { key: 4 }),
    ]);
    expect(Node.slotChannelsOf(config, builtin("valve"))).toEqual({
      state: 4,
      command: undefined,
    });
  });
});

describe("Schematic.Node.slotsIn", () => {
  it("should give a value a state slot only", () => {
    expect(Node.slotsIn(Node.createConfig({ variant: "readout" }))).toEqual(["state"]);
  });

  it("should give a button a state and a command slot", () => {
    expect(Node.slotsIn(Node.createConfig({ variant: "button" }))).toEqual([
      "state",
      "command",
    ]);
  });

  it("should give a valve a state and a command slot", () => {
    expect(Node.slotsIn(createSymbol("valve"), builtin("valve"))).toEqual([
      "state",
      "command",
    ]);
  });

  it("should give a light a state slot only, as no command writes to it", () => {
    expect(Node.slotsIn(createSymbol("light"), builtin("light"))).toEqual(["state"]);
  });

  it("should give a symbol node no slots without its spec", () => {
    expect(Node.slotsIn(createSymbol("valve"))).toEqual([]);
  });
});

describe("Schematic.Node.bind", () => {
  it("should bind the channel of a value", () => {
    const config = Node.bind(Node.createConfig({ variant: "readout" }), { state: 4 });
    expect(config).toMatchObject({ variant: "readout", channel: 4 });
  });

  it.each(["button", "setpoint"] as const)(
    "should bind the state and command channels of a %s",
    (variant) => {
      const config = Node.createConfig({ variant });
      expect(Node.bind(config, { state: 4, command: 5 })).toMatchObject({
        stateChannel: 4,
        commandChannel: 5,
      });
    },
  );

  it("should leave out a slot the config lacks", () => {
    const config = Node.bind(Node.createConfig({ variant: "readout" }), { command: 5 });
    expect(config).not.toHaveProperty("commandChannel");
  });

  it.each(["setpoint", "input", "select"] as const)(
    "should enable the %s when a command binds to it",
    (variant) => {
      const config = Node.createConfig({ variant, commandChannel: 0, disabled: true });
      expect(Node.bind(config, { command: 5 })).toMatchObject({
        commandChannel: 5,
        disabled: false,
      });
    },
  );

  it.each(["setpoint", "input", "select"] as const)(
    "should keep the %s disabled when only its state binds",
    (variant) => {
      const config = Node.createConfig({ variant, commandChannel: 0, disabled: true });
      expect(Node.bind(config, { state: 4 })).toMatchObject({ disabled: true });
    },
  );

  it("should bind the first state of a valve and keep its other fields", () => {
    const config = createSymbol("valve", [
      schematic.stateBindingZ.parse({
        key: "active",
        source: { type: "channel", key: 4, command: 5 },
        units: "psi",
      }),
    ]);
    expect(Node.bind(config, { command: 7 }, builtin("valve")).states).toEqual([
      schematic.stateBindingZ.parse({
        key: "active",
        source: { type: "channel", key: 4, command: 7 },
        units: "psi",
      }),
    ]);
  });

  it("should add a binding for a state that has none", () => {
    expect(
      Node.bind(createSymbol("valve"), { state: 4 }, builtin("valve")).states,
    ).toEqual([channelBinding("active", { key: 4 })]);
  });

  it("should replace a local source with a channel source", () => {
    const config = createSymbol("valve", [
      schematic.stateBindingZ.parse({
        key: "active",
        source: { type: "local", value: 1 },
      }),
    ]);
    expect(Node.bind(config, { state: 4 }, builtin("valve")).states).toEqual([
      channelBinding("active", { key: 4 }),
    ]);
  });
});

describe("Schematic.Node.changeConfig slots", () => {
  it("should keep the channel of a readout that changes to a valve", () => {
    const readout = Node.createConfig({ variant: "readout", channel: 4 });
    const changed = Node.changeConfig(
      readout,
      { variant: "symbol", spec: { type: "builtin", name: "valve" } },
      builtin("valve"),
    );
    expect(changed.states).toEqual([channelBinding("active", { key: 4 })]);
  });

  it("should keep both channels of a setpoint that changes to a valve", () => {
    const changed = Node.changeConfig(
      createSetpoint({ stateChannel: 4, commandChannel: 5 }),
      { variant: "symbol", spec: { type: "builtin", name: "valve" } },
      builtin("valve"),
    );
    expect(changed.states).toEqual([channelBinding("active", { key: 4, command: 5 })]);
  });

  it("should keep the state channel of a valve that changes to a readout", () => {
    const valve = createSymbol("valve", [
      channelBinding("active", { key: 4, command: 5 }),
    ]);
    expect(Node.changeConfig(valve, { variant: "readout" })).toMatchObject({
      variant: "readout",
      channel: 4,
    });
  });

  it("should keep both channels of a valve that changes to a setpoint", () => {
    const valve = createSymbol("valve", [
      channelBinding("active", { key: 4, command: 5 }),
    ]);
    expect(Node.changeConfig(valve, { variant: "setpoint" })).toMatchObject({
      stateChannel: 4,
      commandChannel: 5,
    });
  });

  it("should give a light the state channel and not the command channel", () => {
    const changed = Node.changeConfig(
      createSetpoint({ stateChannel: 4, commandChannel: 5 }),
      { variant: "symbol", spec: { type: "builtin", name: "light" } },
      builtin("light"),
    );
    expect(changed.states).toEqual([channelBinding("active", { key: 4 })]);
  });

  it("should not move a channel that the new symbol still binds", () => {
    const spec: schematic.symbol.Spec = {
      ...builtin("valve"),
      states: [
        { ...builtin("valve").states[0], key: "open" },
        builtin("valve").states[0],
      ],
    };
    const valve = createSymbol("valve", [channelBinding("active", { key: 4 })]);
    const changed = Node.changeConfig(
      valve,
      { variant: "symbol", spec: { type: "builtin", name: "ball_valve" } },
      spec,
    );
    expect(changed.states).toEqual([channelBinding("active", { key: 4 })]);
  });

  it("should keep the channel that a slot of the new config already holds", () => {
    const changed = Node.changeConfig(
      Node.createConfig({ variant: "readout", channel: 4 }),
      { variant: "setpoint", stateChannel: 9 },
    );
    expect(changed).toMatchObject({ stateChannel: 9 });
  });
});

const fieldPath = deep.path<Record<string, number>>();

describe("Schematic.Node.REGISTRY forms", () => {
  it.each([
    {
      variant: "circle",
      tab: undefined,
      label: "Radius",
      field: "radius",
      typed: "80.6",
      expected: 81,
    },
    {
      variant: "gauge",
      tab: "style",
      label: "Bar width",
      field: "barWidth",
      typed: "9.6",
      expected: 10,
    },
    {
      variant: "text_box",
      tab: undefined,
      label: "Wrap width",
      field: "inlineSize",
      typed: "80.6",
      expected: 81,
    },
    {
      variant: "box",
      tab: undefined,
      label: "Border radius",
      field: "borderRadius",
      typed: "80.6",
      expected: 81,
    },
    {
      variant: "readout",
      tab: "style",
      label: "Width",
      field: "inlineSize",
      typed: "80.6",
      expected: 81,
    },
    {
      variant: "readout",
      tab: "telemetry",
      label: "Averaging window",
      field: "rollingAverage",
      typed: "80.6",
      expected: 81,
    },
    {
      variant: "scale",
      tab: "telemetry",
      label: "Averaging window",
      field: "rollingAverage",
      typed: "80.6",
      expected: 81,
    },
  ] as const)(
    "should store a whole $label for a $variant",
    ({ variant, tab, label, field, typed, expected }) => {
      const { Form } = Node.REGISTRY[variant];
      const { container, value } = renderForm(
        <CreatePromptStub>
          <Form tab={tab} />
        </CreatePromptStub>,
        Node.createConfig({ variant }),
        schematic.nodeConfigZ,
        createSynnaxWrapper({ client: null }),
      );
      const input = Array.from(container.querySelectorAll(".lyra-input__item"))
        .find((el) => el.querySelector("label")?.textContent?.trim() === label)
        ?.querySelector("input");
      if (input == null) throw new Error(`expected a ${label} input`);
      fireEvent.change(input, { target: { value: typed } });
      fireEvent.blur(input);
      expect(value(fieldPath[field])).toBe(expected);
    },
  );
});
