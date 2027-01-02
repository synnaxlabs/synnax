// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, type enumeration, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { color, deep, id } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, beforeEach, describe, expect, it, type Mock, vi } from "vitest";
import type { z } from "zod";

import { Enumeration } from "@/enumeration";
import { Node } from "@/schematic/node";
import { Form } from "@/schematic/node/symbol/Form";
import { createAsyncSynnaxWrapper, pickOption, renderFormSuspended } from "@/testutil";

const path = deep.path<schematic.SymbolNodeConfig>();

const VALVE: schematic.symbol.Ref = { type: "builtin", name: "valve" };

describe("Symbol form", () => {
  const client = createTestClient();
  let prompt: Mock<Enumeration.CreatePrompt>;
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    prompt = vi.fn();
    const Base = await createAsyncSynnaxWrapper({ client });
    wrapper = ({ children }) => (
      <Base>
        <Enumeration.CreatePromptProvider value={(params) => prompt(params)}>
          {children}
        </Enumeration.CreatePromptProvider>
      </Base>
    );
  });
  beforeEach(() => {
    // The user cancels the prompt unless a test says otherwise.
    prompt.mockReset().mockResolvedValue(null);
  });

  const render = async (
    tab: "telemetry" | "control" | "style" = "telemetry",
    spec: schematic.symbol.Ref = VALVE,
    states: Partial<schematic.StateBinding>[] = [],
    commands: schematic.CommandBinding[] = [],
  ) =>
    await renderFormSuspended(
      <Form tab={tab} onTabChange={vi.fn()} />,
      schematic.symbolNodeConfigZ.parse({ variant: "symbol", spec, states, commands }),
      schematic.symbolNodeConfigZ,
      wrapper,
    );

  it("keeps both pump sources visible before their settings in a narrow panel", async () => {
    const { container, value } = await render("telemetry", {
      type: "builtin",
      name: "pump",
    });
    const state = await screen.findByText("Select state to animate");
    const rate = screen.getByText("Optional");
    const strip = container.querySelector<HTMLElement>(".lyra-form-sections")!;
    strip.style.width = "62rem";
    const right = () => strip.getBoundingClientRect().right;
    const visible = (el: HTMLElement) => {
      const box = el.getBoundingClientRect();
      expect(box.width).toBeGreaterThan(0);
      expect(box.right).toBeLessThanOrEqual(right());
    };
    visible(state);
    visible(rate);
    const [activeLocal, rateLocal] = screen.getAllByText("Local");
    fireEvent.click(activeLocal);
    fireEvent.click(rateLocal);
    await waitFor(() =>
      expect(value(path.states)).toMatchObject([
        { key: "active", source: { type: "local", value: 0 } },
        { key: "rate", source: { type: "local", value: 0 } },
      ]),
    );
    visible(await screen.findByLabelText("Value", { selector: "input" }));
  });

  it("keeps both long channel names in view and restores their bindings after Local", async () => {
    const [active, rate, command] = await client.channels.create(
      ["state", "rate", "command"].map((name) => ({
        name: `pump_${name}_with_a_long_channel_name_${id.create()}`,
        dataType: DataType.FLOAT64,
        virtual: true,
      })),
    );
    const states = [
      schematic.stateBindingZ.parse({
        key: "active",
        source: { type: "channel", key: active.key, command: command.key },
      }),
      schematic.stateBindingZ.parse({
        key: "rate",
        source: { type: "channel", key: rate.key },
        bounds: { lower: 0, upper: 50 },
      }),
    ];
    const { container, value } = await render(
      "telemetry",
      { type: "builtin", name: "pump" },
      states,
    );
    const strip = container.querySelector<HTMLElement>(".lyra-form-sections")!;
    strip.style.width = "61rem";
    for (const { name } of [active, rate]) {
      const label = await screen.findByText(name);
      expect(label.clientWidth).toBeGreaterThan(0);
      expect(label.getBoundingClientRect().right).toBeLessThanOrEqual(
        strip.getBoundingClientRect().right,
      );
    }
    for (const local of screen.getAllByText("Local")) fireEvent.click(local);
    await screen.findByLabelText("Value", { selector: "input" });
    for (const channel of screen.getAllByText("Channel")) fireEvent.click(channel);
    await waitFor(() => expect(value(path.states)).toEqual(states));
  });

  it.each([
    ["agitator", "Shaft length", path.shaftLength, 120],
    ["two_impeller_agitator", "Impeller diameter", path.impellerDiameter, 80],
    ["temperature_transmitter", "Probe depth", path.probeDepth, 42],
    ["immersion_coil", "Turns", path.turns, 6],
    ["immersion_coil", "Tube size", path.tubeSize, 2],
  ] as const)(
    "edits %s %s independently of scale",
    async (name, label, field, length) => {
      const { value } = await render("style", { type: "builtin", name });
      const input = await screen.findByLabelText(label);
      fireEvent.change(input, { target: { value: String(length) } });
      fireEvent.blur(input);
      await waitFor(() => expect(value(field)).toBe(length));
      expect(value(path.scale)).toBe(1);
    },
  );

  it("limits coil size to the available pitch and explains how to gain room", async () => {
    const { value } = await render("style", {
      type: "builtin",
      name: "immersion_coil",
    });
    const size = await screen.findByLabelText("Tube size");
    fireEvent.change(size, { target: { value: "4" } });
    fireEvent.blur(size);
    await waitFor(() => expect(value(path.tubeSize)).toBe(2));
    expect(await screen.findByText(/Maximum 2.*Reduce turns/)).toBeDefined();
    const turns = screen.getByLabelText("Turns");
    fireEvent.change(turns, { target: { value: "1" } });
    fireEvent.blur(turns);
    fireEvent.change(size, { target: { value: "4" } });
    fireEvent.blur(size);
    await waitFor(() => expect(value(path.tubeSize)).toBe(4));
  });

  it("should store a custom color as the node color", async () => {
    const { container, value } = await render("style");
    const swatch = container.querySelector<HTMLElement>(".lyra-color-swatch");
    if (swatch == null) throw new Error("no swatch rendered");
    fireEvent.click(swatch);
    fireEvent.click(await screen.findByText("Custom"));
    fireEvent.change(screen.getByLabelText("Hex"), { target: { value: "0000ff" } });
    await waitFor(() =>
      expect(value(path.color)).toEqual({
        type: "fixed",
        value: color.construct("#0000ff"),
      }),
    );
  });

  it("should name an enumeration for an enumeration state", async () => {
    const created = await client.enumerations.create({
      name: `Valve ${id.create()}`,
      entries: [{ key: "shut", value: 0, name: "Shut" }],
    });
    const { findByRole, value } = await render();
    fireEvent.click(await findByRole("button", { name: /^Enumeration/ }));
    await pickOption(created.name, "Search enumerations...");
    await waitFor(() =>
      expect(value(path.states)).toEqual([
        schematic.stateBindingZ.parse({ key: "active", enumeration: created.key }),
      ]),
    );
  });

  describe("the match of a picked enumeration", () => {
    const createEnumeration = async (values: number[]) =>
      await client.enumerations.create({
        name: `Valve ${id.create()}`,
        entries: values.map((v) => ({ key: `e${v}`, value: v, name: `Entry ${v}` })),
      });

    it("should store an exact match for an enumeration with values other than 0 and 1", async () => {
      const created = await createEnumeration([0, 1, 2, 3]);
      const { findByRole, value } = await render();
      fireEvent.click(await findByRole("button", { name: /^Enumeration/ }));
      await pickOption(created.name, "Search enumerations...");
      await waitFor(() =>
        expect(value(path.states)).toEqual([
          schematic.stateBindingZ.parse({
            key: "active",
            enumeration: created.key,
            match: { type: "exact" },
          }),
        ]),
      );
    });

    it("should keep the match of the symbol for an enumeration of 0 and 1", async () => {
      const created = await createEnumeration([0, 1]);
      const { findByRole, value } = await render();
      fireEvent.click(await findByRole("button", { name: /^Enumeration/ }));
      await pickOption(created.name, "Search enumerations...");
      await waitFor(() =>
        expect(value(path.states)).toEqual([
          schematic.stateBindingZ.parse({ key: "active", enumeration: created.key }),
        ]),
      );
    });

    it("should store an exact match for a new enumeration with other values", async () => {
      const created = await createEnumeration([0, 1, 2]);
      prompt.mockResolvedValueOnce(created.key);
      const { findByRole, value } = await render();
      fireEvent.click(await findByRole("button", { name: /^Enumeration/ }));
      fireEvent.click(
        await screen.findByRole("option", { name: "Create enumeration" }),
      );
      await waitFor(() =>
        expect(value(path.states)).toEqual([
          schematic.stateBindingZ.parse({
            key: "active",
            enumeration: created.key,
            match: { type: "exact" },
          }),
        ]),
      );
    });

    it("should hide the threshold of a light once it reads exact values", async () => {
      const created = await createEnumeration([0, 1, 2]);
      const { findByRole, findByLabelText, queryByLabelText } = await render(
        "telemetry",
        { type: "builtin", name: "light" },
      );
      await findByLabelText("Threshold start");
      fireEvent.click(await findByRole("button", { name: /^Enumeration/ }));
      await pickOption(created.name, "Search enumerations...");
      await waitFor(() => expect(queryByLabelText("Threshold start")).toBeNull());
    });

    it("should drop the exact match on a pick of an enumeration of 0 and 1", async () => {
      const wide = await createEnumeration([0, 1, 2, 3]);
      const binary = await createEnumeration([0, 1]);
      const { findByRole, value } = await render("telemetry", VALVE, [
        { key: "active", enumeration: wide.key, match: { type: "exact" } },
      ]);
      fireEvent.click(await findByRole("button", { name: /^Enumeration/ }));
      await pickOption(binary.name, "Search enumerations...");
      await waitFor(() =>
        expect(value(path.states)).toEqual([
          schematic.stateBindingZ.parse({ key: "active", enumeration: binary.key }),
        ]),
      );
    });

    it("should drop the exact match on a pick of the drawing's own enumeration", async () => {
      const own = await createEnumeration([0, 1, 2, 3]);
      const wide = await createEnumeration([0, 1, 2]);
      const symbol = await client.schematics.symbols.create({
        name: `Mode ${id.create()}`,
        data: schematic.symbol.specZ.parse({
          drawing: { type: "svg", markup: "<svg/>" },
          states: [
            {
              type: "enumeration",
              key: "active",
              name: "Mode",
              enumeration: own.key,
              match: { type: "within", bounds: { lower: 0.9, upper: 1.1 } },
            },
          ],
        }),
      });
      const { findByRole, value } = await render(
        "telemetry",
        { type: "custom", key: symbol.key },
        [{ key: "active", enumeration: wide.key, match: { type: "exact" } }],
      );
      fireEvent.click(await findByRole("button", { name: /^Enumeration/ }));
      await pickOption(own.name, "Search enumerations...");
      await waitFor(() =>
        expect(value(path.states)).toEqual([
          schematic.stateBindingZ.parse({ key: "active", enumeration: own.key }),
        ]),
      );
    });
  });

  describe("the unit of a command with no state", () => {
    const setup = async (units?: string) => {
      const [psi, bar] = await client.channels.create(
        ["psi", "bar"].map((unit) => ({
          name: id.create(),
          dataType: DataType.FLOAT64,
          virtual: true,
          unit,
        })),
      );
      const symbol = await client.schematics.symbols.create({
        name: `Vent ${id.create()}`,
        data: schematic.symbol.specZ.parse({
          drawing: { type: "svg", markup: "<svg/>" },
          commands: [
            { key: "vent", name: "Vent", value: { type: "fixed", value: 50 } },
          ],
        }),
      });
      const { findByRole, value } = await render(
        "control",
        { type: "custom", key: symbol.key },
        [],
        [{ key: "vent", channel: psi.key, units }],
      );
      return { psi, bar, findByRole, stored: () => value(path.commands) };
    };

    it.each([
      ["store a unit that a person picks", undefined, /^kPa/, "kPa"],
      ["store the unit of its channel on a pick of it", "kPa", /^psi.*Pounds/, "psi"],
      ["drop the unit on a pick of Auto", "kPa", /^psi.*Auto/, undefined],
    ])("should %s", async (_, before, option, units) => {
      const { psi, findByRole, stored } = await setup(before);
      fireEvent.click(await findByRole("button", { name: /^Unit / }));
      fireEvent.click(await screen.findByRole("option", { name: option }));
      await waitFor(() =>
        expect(stored()).toEqual([{ key: "vent", channel: psi.key, units }]),
      );
    });

    it("should drop the unit on a pick of another channel", async () => {
      const { psi, bar, stored } = await setup("kPa");
      fireEvent.click(await screen.findByText(psi.name));
      await pickOption(bar.name, "Search channels...");
      await waitFor(() =>
        expect(stored()).toEqual([{ key: "vent", channel: bar.key }]),
      );
    });
  });

  it("should pick the default from the entries of the enumeration", async () => {
    const { findByRole, value } = await render();
    fireEvent.click(await findByRole("button", { name: "Default" }));
    fireEvent.click(await screen.findByRole("option", { name: "Open" }));
    await waitFor(() =>
      expect(value(path.states)).toEqual([
        schematic.stateBindingZ.parse({ key: "active", default: 1 }),
      ]),
    );
  });

  it("should store the default picked for a valve that shows no state", async () => {
    const { findByRole, value } = await render("telemetry", {
      type: "builtin",
      name: "normally_open_solenoid_valve",
    });
    const trigger = await findByRole("button", { name: "Default" });
    fireEvent.click(trigger);
    const open = await screen.findByRole("option", { name: "Open" });
    // The valve draws no state, so the select shows no entry and Open is a new pick.
    expect(trigger.textContent).not.toContain("Open");
    fireEvent.click(open);
    await waitFor(() =>
      expect(value(path.states)).toEqual([
        schematic.stateBindingZ.parse({ key: "active", default: 0 }),
      ]),
    );
  });

  it("should show the default of a valve that has a source", async () => {
    const { findByRole } = await render(
      "telemetry",
      { type: "builtin", name: "normally_open_solenoid_valve" },
      [{ key: "active", source: { type: "local", value: 1 } }],
    );
    const trigger = await findByRole("button", { name: /^Default/ });
    await waitFor(() => expect(trigger.textContent).toContain("Open"));
  });

  it("should keep the edits made while a new enumeration is created", async () => {
    let link: (key: enumeration.Key) => void = () => {};
    prompt.mockImplementationOnce(
      async () => await new Promise((resolve) => (link = resolve)),
    );
    const { findByRole, findByText, value } = await render();
    fireEvent.click(await findByRole("button", { name: /^Enumeration/ }));
    fireEvent.click(await screen.findByRole("option", { name: "Create enumeration" }));
    fireEvent.click(await findByText("Local"));
    const created = await client.enumerations.create({ name: `Valve ${id.create()}` });
    link(created.key);
    await waitFor(() =>
      expect(value(path.states)).toEqual([
        schematic.stateBindingZ.parse({
          key: "active",
          source: { type: "local", value: 0 },
          enumeration: created.key,
        }),
      ]),
    );
  });

  it("should start a new enumeration with the entries that the state draws", async () => {
    // A default of the node's own shows its entry once the entries load.
    const { findByRole, findByText } = await render("telemetry", VALVE, [
      { key: "active", default: 0 },
    ]);
    await findByText("Closed");
    fireEvent.click(await findByRole("button", { name: /^Enumeration/ }));
    fireEvent.click(await screen.findByRole("option", { name: "Create enumeration" }));
    const [state] = Node.BUILTINS.get("valve")?.states ?? [];
    if (state?.type !== "enumeration" || state.enumeration == null)
      throw new Error("expected the valve to draw an enumeration");
    const drawn = await client.enumerations.retrieve({ key: state.enumeration });
    await waitFor(() =>
      expect(prompt).toHaveBeenCalledWith({ name: "State", entries: drawn.entries }),
    );
  });

  describe("valve parts", () => {
    const builtin = (name: string): schematic.symbol.Ref => ({ type: "builtin", name });

    const render = async (
      config: Omit<z.input<typeof schematic.symbolNodeConfigZ>, "variant">,
    ) => {
      const onBuiltinChange = vi.fn();
      await renderFormSuspended(
        <Form tab="style" onTabChange={vi.fn()} onBuiltinChange={onBuiltinChange} />,
        schematic.symbolNodeConfigZ.parse({ variant: "symbol", ...config }),
        schematic.symbolNodeConfigZ,
        wrapper,
      );
      return onBuiltinChange;
    };

    const pickPart = async (part: "Body" | "Actuator", option: string) => {
      fireEvent.click(
        await screen.findByRole("button", { name: new RegExp(`^${part}`) }),
      );
      fireEvent.click(await screen.findByRole("option", { name: option }));
    };

    it("should ask for the valve with the picked body and its actuator", async () => {
      const onBuiltinChange = await render({ spec: builtin("solenoid_valve") });
      await pickPart("Body", "Globe");
      expect(onBuiltinChange).toHaveBeenCalledWith("globe_valve_solenoid");
    });

    it("should ask for the valve with the picked actuator and its body", async () => {
      const onBuiltinChange = await render({ spec: builtin("ball_valve") });
      await pickPart("Actuator", "Hand wheel");
      expect(onBuiltinChange).toHaveBeenCalledWith("ball_valve_manual");
    });

    it("should keep an alias when the pick keeps its pair", async () => {
      const onBuiltinChange = await render({ spec: VALVE });
      await pickPart("Body", "Gate");
      expect(onBuiltinChange).not.toHaveBeenCalled();
    });

    // bodiesOffered opens the Body select and returns the names of its options.
    const bodiesOffered = async (): Promise<string[]> => {
      fireEvent.click(await screen.findByRole("button", { name: /^Body/ }));
      return (await screen.findAllByRole("option")).map((o) => o.textContent);
    };

    it.each<[string, string[]]>([
      [
        "solenoid_valve",
        ["Gate", "Ball", "Globe", "Butterfly", "Plug", "Diaphragm", "Needle"],
      ],
      ["three_way_valve_motor", ["Three way", "Three way ball"]],
      ["angled_valve", ["Angled"]],
    ])("should offer %s only the bodies with its ports", async (name, bodies) => {
      await render({ spec: builtin(name) });
      expect(await bodiesOffered()).toEqual(bodies);
    });
  });
});
