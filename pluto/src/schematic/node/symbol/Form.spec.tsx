// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, schematic } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { deep, id } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { CreatePromptStub } from "@/enumeration/testutil";
import { Form } from "@/schematic/node/symbol/Form";
import {
  createAsyncSynnaxWrapper,
  createSynnaxWrapper,
  renderForm,
  renderFormSuspended,
} from "@/testutil";

const path = deep.path<schematic.SymbolNodeConfig>();

const commit = (input: HTMLElement, value: string): void => {
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
};

const asInput = (el: HTMLElement): HTMLInputElement => {
  if (!(el instanceof HTMLInputElement)) throw new Error("expected an input");
  return el;
};

const VALVE: schematic.symbol.Ref = { type: "builtin", name: "valve" };
const LIGHT: schematic.symbol.Ref = { type: "builtin", name: "light" };

describe("Symbol form", () => {
  const client = createTestClient();
  let wrapper: FC<PropsWithChildren>;
  let heater: schematic.symbol.Ref;
  let ch: channel.Channel;
  beforeAll(async () => {
    const Base = await createAsyncSynnaxWrapper({ client });
    wrapper = ({ children }) => (
      <Base>
        <CreatePromptStub>{children}</CreatePromptStub>
      </Base>
    );
    ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const symbol = await client.schematics.symbols.create({
      name: `Heater ${id.create()}`,
      data: schematic.symbol.specZ.parse({
        drawing: { type: "svg", markup: "<svg/>" },
        states: [
          {
            type: "enumeration",
            key: "active",
            name: "Active",
            match: { type: "within", bounds: { lower: 2, upper: 3 } },
          },
          { type: "number", key: "level", name: "Level" },
        ],
        commands: [
          {
            key: "on",
            name: "On",
            state: "active",
            value: { type: "fixed", value: 1 },
          },
          { key: "reset", name: "Reset", value: { type: "fixed", value: 0 } },
        ],
      }),
    });
    heater = { type: "custom", key: symbol.key };
  });

  const render = async (
    config: Partial<schematic.SymbolNodeConfig>,
    tab: "telemetry" | "control" | "style" | "label" = "telemetry",
    places?: ReactElement,
  ) =>
    await renderFormSuspended(
      <Form tab={tab} onTabChange={vi.fn()} places={places} />,
      schematic.symbolNodeConfigZ.parse({ variant: "symbol", ...config }),
      schematic.symbolNodeConfigZ,
      wrapper,
    );

  it("should draw the places it gets beside the label", async () => {
    const { findByText } = await render({ spec: VALVE }, "label", <p>Places</p>);
    expect(await findByText("Places")).toBeDefined();
  });

  describe("sources", () => {
    it("should add a binding on the first pick of a Local source", async () => {
      const { findByText, value } = await render({ spec: VALVE });
      fireEvent.click(await findByText("Local"));
      expect(value(path.states)).toEqual([
        schematic.stateBindingZ.parse({
          key: "active",
          source: { type: "local", value: 0 },
        }),
      ]);
    });

    it("should restore the earlier channel on a switch back from Local", async () => {
      const source = { type: "channel", key: ch.key, command: ch.key } as const;
      const { findByText, getByText, value } = await render({
        spec: VALVE,
        states: [schematic.stateBindingZ.parse({ key: "active", source })],
      });
      fireEvent.click(await findByText("Local"));
      fireEvent.click(getByText("Channel"));
      expect(value(path.states)).toEqual([
        schematic.stateBindingZ.parse({ key: "active", source }),
      ]);
    });

    it("should keep the binding when its channel is cleared", async () => {
      const { findByLabelText, value } = await render({
        spec: VALVE,
        states: [
          schematic.stateBindingZ.parse({
            key: "active",
            source: { type: "channel", key: ch.key },
          }),
        ],
      });
      fireEvent.click(await findByLabelText(`Clear ${ch.name}`));
      await waitFor(() =>
        expect(value(path.states)).toEqual([
          schematic.stateBindingZ.parse({
            key: "active",
            source: { type: "channel" },
          }),
        ]),
      );
    });
  });

  describe("overrides", () => {
    const within = (lower: number, upper: number) =>
      schematic.stateBindingZ.parse({
        key: "active",
        match: { type: "within", bounds: { lower, upper } },
      });

    it("should replace the threshold of a within match", async () => {
      const { findByLabelText, value } = await render({ spec: LIGHT });
      commit(await findByLabelText("Threshold end"), "1.5");
      expect(value(path.states)).toEqual([within(0.9, 1.5)]);
    });

    it("should show no threshold for a state that a command writes", async () => {
      const { findByText, queryByLabelText } = await render({ spec: VALVE });
      await findByText("States");
      expect(queryByLabelText("Threshold start")).toBeNull();
    });

    it("should drop a held pair when the stored bounds change", async () => {
      const { container, findByLabelText, getByLabelText, getByText } = await render({
        spec: LIGHT,
        states: [within(2, 3)],
      });
      commit(await findByLabelText("Threshold start"), "5");
      expect(container.querySelector(".lyra--error")).not.toBeNull();
      fireEvent.click(getByText("Reset"));
      expect(container.querySelector(".lyra--error")).toBeNull();
      expect(getByLabelText("Threshold start")).toHaveProperty("value", "0.9");
    });

    it("should replace the default of a state with no enumeration", async () => {
      const { findByLabelText, value } = await render({ spec: heater });
      commit(await findByLabelText("Default"), "1");
      expect(value(path.states)).toEqual([
        schematic.stateBindingZ.parse({ key: "active", default: 1 }),
      ]);
    });

    it.each([20, 0])(
      "sets a pump nominal rate of %i without exposing a lower bound",
      async (upper) => {
        const { findByLabelText, queryByLabelText, value } = await render({
          spec: { type: "builtin", name: "pump" },
        });
        commit(await findByLabelText("Nominal"), String(upper));
        expect(queryByLabelText("Range start")).toBeNull();
        expect(schematic.stateBindingZ.array().parse(value(path.states))).toMatchObject(
          [{ key: "rate", bounds: { upper } }],
        );
      },
    );

    it("should reset the nominal pump rate and keep its source", async () => {
      const rate = schematic.stateBindingZ.parse({
        key: "rate",
        source: { type: "local", value: -4 },
      });
      const { findByLabelText, findByText, value } = await render({
        spec: { type: "builtin", name: "pump" },
        states: [rate],
      });
      commit(await findByLabelText("Nominal"), "20");
      fireEvent.click(await findByText("Reset"));
      expect(value(path.states)).toEqual([rate]);
      expect(await findByLabelText("Nominal")).toHaveProperty("value", "100");
    });

    it("should replace the range of a number state", async () => {
      const { findByLabelText, value } = await render({ spec: heater });
      commit(await findByLabelText("Range end"), "50");
      expect(value(path.states)).toEqual([
        schematic.stateBindingZ.parse({
          key: "level",
          bounds: { lower: 0, upper: 50 },
        }),
      ]);
    });

    it("should clear the overrides and keep the source on a reset", async () => {
      const source = { type: "channel" } as const;
      const { findByText, value } = await render({
        spec: VALVE,
        states: [
          schematic.stateBindingZ.parse({
            key: "active",
            source,
            match: { type: "exact" },
            default: 1,
          }),
        ],
      });
      fireEvent.click(await findByText("Reset"));
      expect(value(path.states)).toEqual([
        schematic.stateBindingZ.parse({ key: "active", source }),
      ]);
    });
  });

  it("should warn when no entry has the value of the default", async () => {
    const { findByText } = await render({
      spec: VALVE,
      states: [schematic.stateBindingZ.parse({ key: "active", default: 5 })],
    });
    expect(await findByText("No entry has the value 5")).toBeDefined();
  });

  it.each(["Telemetry", "Control"] as const)(
    "should warn on the %s tab when the symbol is missing",
    (name) => {
      const tab = name === "Control" ? "control" : "telemetry";
      const { getByRole, getByText } = renderForm(
        <Form tab={tab} onTabChange={vi.fn()} />,
        schematic.symbolNodeConfigZ.parse({
          variant: "symbol",
          spec: { type: "missing", key: id.create() },
        }),
        schematic.symbolNodeConfigZ,
        createSynnaxWrapper({ client: null }),
      );
      expect(getByRole("tab", { name, selected: true })).toBeDefined();
      expect(getByText("The symbol of this node was not found.")).toBeDefined();
    },
  );

  it.each(["Telemetry", "Control"] as const)(
    "should warn on the %s tab when the symbol fails to load",
    async (name) => {
      const tab = name === "Control" ? "control" : "telemetry";
      // A user with no policies cannot read the symbol, so its load fails.
      const denied = await createTestClientWithPolicy(client, []);
      const { findByRole, findByText } = renderForm(
        <Form tab={tab} onTabChange={vi.fn()} />,
        schematic.symbolNodeConfigZ.parse({ variant: "symbol", spec: heater }),
        schematic.symbolNodeConfigZ,
        await createAsyncSynnaxWrapper({ client: denied }),
      );
      expect(await findByText("The symbol of this node failed to load.")).toBeDefined();
      expect(await findByRole("tab", { name, selected: true })).toBeDefined();
    },
  );

  describe("commands", () => {
    it("should list only the commands with no state", async () => {
      const { findByText, queryByText } = await render({ spec: heater }, "control");
      await findByText("Reset");
      expect(queryByText("On")).toBeNull();
    });

    it("should remove a command binding when its channel is cleared", async () => {
      const { findByLabelText, value } = await render(
        { spec: heater, commands: [{ key: "reset", channel: ch.key }] },
        "control",
      );
      fireEvent.click(await findByLabelText(`Clear ${ch.name}`));
      await waitFor(() => expect(value(path.commands)).toEqual([]));
    });

    it("should show the units of a command whose channel has a unit", async () => {
      const psi = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        unit: "psi",
      });
      const { findByRole } = await render(
        { spec: heater, commands: [{ key: "reset", channel: psi.key }] },
        "control",
      );
      expect(await findByRole("button", { name: /^Unit / })).toBeDefined();
    });

    it("should hide the units of a command when it and its channel have none", async () => {
      const reset = { key: "reset", channel: ch.key };
      const { findByLabelText, queryByLabelText, value } = await render(
        { spec: heater, commands: [{ ...reset, units: "psi" }] },
        "control",
      );
      fireEvent.change(await findByLabelText("Units"), { target: { value: "" } });
      expect(value(path.commands)).toEqual([reset]);
      await waitFor(() => expect(queryByLabelText("Units")).toBeNull());
    });
  });

  describe("state commands", () => {
    it("should store the command channel of a state in its source", async () => {
      const { findByLabelText, value } = await render(
        {
          spec: VALVE,
          states: [
            schematic.stateBindingZ.parse({
              key: "active",
              source: { type: "channel", key: ch.key, command: ch.key },
            }),
          ],
        },
        "control",
      );
      fireEvent.click(await findByLabelText(`Clear ${ch.name}`));
      await waitFor(() =>
        expect(value(path.states)).toEqual([
          schematic.stateBindingZ.parse({
            key: "active",
            source: { type: "channel", key: ch.key },
          }),
        ]),
      );
    });

    it("should tell that the commands of a local state set its value", async () => {
      const { findByText } = await render(
        {
          spec: VALVE,
          states: [
            schematic.stateBindingZ.parse({
              key: "active",
              source: { type: "local", value: 0 },
            }),
          ],
        },
        "control",
      );
      expect(await findByText("Commands set the local value")).toBeDefined();
    });
  });

  describe("style tab", () => {
    it.each(["vent", "cap", "t_junction", "cross_junction", "olet_tee", "block_tee"])(
      "leaves scale off the %s fitting",
      async (name) => {
        const { findByText, queryByText } = await render(
          { spec: { type: "builtin", name } },
          "style",
        );
        await findByText("Appearance");
        expect(queryByText("Scale")).toBeNull();
      },
    );
    it.each([
      ["paddle_agitator", "Blade height"],
      ["flare_stack", "Stack height"],
      ["differential_pressure_transmitter", "Port spacing"],
      ["pressure_transmitter", "Mounting height"],
      ["immersion_coil", "Coil span"],
      ["immersion_coil", "Coil depth"],
    ])("shows Scale and the dedicated field for %s", async (name, label) => {
      const { findByText } = await render({ spec: { type: "builtin", name } }, "style");
      expect(await findByText(label)).toBeDefined();
      expect(await findByText("Scale")).toBeDefined();
    });

    it.each(["t_junction", "cryopump", "cold_trap"])(
      "should show the pipe ends of %s",
      async (name) => {
        const { findByText } = await render(
          { spec: { type: "builtin", name } },
          "style",
        );
        expect(await findByText("Pipe ends")).toBeDefined();
      },
    );

    it("should show no pipe ends for a tee that draws a body", async () => {
      const { findByText, queryByText } = await render(
        { spec: { type: "builtin", name: "olet_tee" } },
        "style",
      );
      await findByText("Appearance");
      expect(queryByText("Pipe ends")).toBeNull();
    });
  });

  describe("valve parts", () => {
    const builtin = (name: string): schematic.symbol.Ref => ({ type: "builtin", name });
    it.each<[string, string, string]>([
      ["globe_valve_pneumatic", "Globe", "Pneumatic"],
      ["solenoid_valve", "Gate", "Solenoid"],
      ["butterfly_valve_one", "Butterfly", "None"],
      ["valve", "Gate", "None"],
      ["butterfly_valve_two", "Butterfly", "None"],
    ])("should show the body and actuator of %s", async (name, body, actuator) => {
      await render({ spec: builtin(name) }, "style");
      expect(
        (await screen.findByRole("button", { name: /^Body/ })).textContent,
      ).toContain(body);
      expect(screen.getByRole("button", { name: /^Actuator/ }).textContent).toContain(
        actuator,
      );
    });

    it.each(["check_valve", "normally_open_solenoid_valve", "relief_valve", "pump"])(
      "should show no valve parts for %s",
      async (name) => {
        const { findByText, queryByText } = await render(
          { spec: builtin(name) },
          "style",
        );
        await findByText("Appearance");
        expect(queryByText("Body")).toBeNull();
        expect(queryByText("Actuator")).toBeNull();
      },
    );
  });

  describe("control tab", () => {
    it("should show no Control tab for a symbol with no click or command", async () => {
      const { findByRole, queryByRole } = await render({ spec: LIGHT });
      await findByRole("tab", { name: "Style" });
      expect(queryByRole("tab", { name: "Control" })).toBeNull();
    });

    it("should show the clicks of a symbol with a click", async () => {
      const { findByLabelText } = await render({ spec: VALVE }, "control");
      expect(await findByLabelText("Clickable")).toBeDefined();
    });

    it("should show the chip but no clicks of a symbol with no click", async () => {
      const { findByLabelText, queryByLabelText } = await render(
        { spec: heater },
        "control",
      );
      expect(await findByLabelText("Control icon")).toBeDefined();
      expect(queryByLabelText("Clickable")).toBeNull();
    });

    it("should keep the Control tab when every command has a state", async () => {
      const symbol = await client.schematics.symbols.create({
        name: `Lamp ${id.create()}`,
        data: schematic.symbol.specZ.parse({
          drawing: { type: "svg", markup: "<svg/>" },
          states: [{ type: "enumeration", key: "active", name: "Active" }],
          commands: [
            {
              key: "on",
              name: "On",
              state: "active",
              value: { type: "fixed", value: 1 },
            },
          ],
        }),
      });
      const { findByLabelText } = await render(
        { spec: { type: "custom", key: symbol.key } },
        "control",
      );
      expect(await findByLabelText("Control icon")).toBeDefined();
    });

    it("should open the Telemetry tab of a light when Control was open", async () => {
      const { findByRole, findByText } = await render({ spec: LIGHT }, "control");
      await findByRole("tab", { name: "Telemetry", selected: true });
      expect(await findByText("Staleness")).toBeDefined();
    });
  });

  describe("readout", () => {
    it("should hide the readout of a valve, and clear the choice to show it", async () => {
      const { findByLabelText, value } = await render({
        spec: { type: "builtin", name: "valve" },
      });
      const input = asInput(await findByLabelText("Show readout"));
      expect(input.checked).toBe(true);
      fireEvent.click(input);
      expect(value(path.readout.hidden)).toBe(true);
      expect(input.checked).toBe(false);
      fireEvent.click(input);
      expect(value(path.readout.hidden)).toBeUndefined();
      expect(input.checked).toBe(true);
    });

    it("should show the readout of an on/off pump, and clear the choice to hide it", async () => {
      const { findByLabelText, value } = await render({
        spec: { type: "builtin", name: "pump" },
        states: [
          schematic.stateBindingZ.parse({
            key: "active",
            source: { type: "channel", key: ch.key },
          }),
        ],
      });
      const input = asInput(await findByLabelText("Show readout"));
      expect(input.checked).toBe(false);
      fireEvent.click(input);
      expect(value(path.readout.hidden)).toBe(false);
      expect(input.checked).toBe(true);
      fireEvent.click(input);
      expect(value(path.readout.hidden)).toBeUndefined();
      expect(input.checked).toBe(false);
    });

    it.each([
      ["a light", LIGHT],
      ["a switch", { type: "builtin", name: "switch" }],
    ] as const)("should offer a readout that hides on %s", async (_, spec) => {
      const { findByLabelText } = await render({ spec });
      const input = asInput(await findByLabelText("Show readout"));
      expect(input.checked).toBe(false);
    });

    it("should offer a readout that hides on a symbol whose node picks an enumeration", async () => {
      const picked = await client.enumerations.create({
        name: `Heater ${id.create()}`,
        entries: [{ key: "off", value: 0, name: "Off" }],
      });
      const { findByLabelText } = await render({
        spec: heater,
        states: [
          schematic.stateBindingZ.parse({ key: "active", enumeration: picked.key }),
        ],
      });
      const input = asInput(await findByLabelText("Show readout"));
      expect(input.checked).toBe(false);
    });

    it("should offer no readout for a symbol whose states name no entries", async () => {
      const { findByText, queryByLabelText } = await render({ spec: heater });
      await findByText("Staleness");
      expect(queryByLabelText("Show readout")).toBeNull();
    });

    it("should set the units of a pump's rate", async () => {
      const rate = schematic.stateBindingZ.parse({
        key: "rate",
        source: { type: "channel", key: ch.key },
      });
      const { findByLabelText, value } = await render({
        spec: { type: "builtin", name: "pump" },
        states: [rate],
      });
      fireEvent.change(await findByLabelText("Units"), { target: { value: "rpm" } });
      expect(value(path.states)).toEqual([{ ...rate, units: "rpm" }]);
    });

    it("should offer no readout for a symbol with no state to name", async () => {
      const { findByText, queryByLabelText } = await render({
        spec: { type: "builtin", name: "pressure_transmitter" },
      });
      await findByText("Staleness");
      expect(queryByLabelText("Show readout")).toBeNull();
    });
  });

  it("should store no units when the units are cleared", async () => {
    const { findByLabelText, value } = await render({
      spec: heater,
      states: [schematic.stateBindingZ.parse({ key: "level", units: "psi" })],
    });
    fireEvent.change(await findByLabelText("Units"), { target: { value: "" } });
    expect(value(path.states)).toEqual([
      schematic.stateBindingZ.parse({ key: "level" }),
    ]);
  });

  it("should show the format of a number state only", async () => {
    const { findByText, getAllByLabelText } = await render({ spec: heater });
    await findByText("Level");
    expect(getAllByLabelText("Units")).toHaveLength(1);
  });
});
