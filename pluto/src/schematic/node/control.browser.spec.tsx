// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, schematic } from "@synnaxlabs/client";
import { box } from "@synnaxlabs/x";
import { act, fireEvent } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { TestProvider } from "@/schematic/control/testutil";
import { Node } from "@/schematic/node";
import { renderNode } from "@/schematic/node/fieldtest";
import { createControl, SELF } from "@/telem/control/parts/testutil";
import { TelemTest } from "@/telem/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { Mode } from "@/vis/diagram/testutil";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const KEY = "n1";
const COMMAND: channel.Key = 7;

const renderCommand = async (
  variant: Node.Variant,
  config: Record<string, unknown> = {},
  editable: boolean = true,
  selected: boolean = false,
) => {
  const { Node: Symbol } = Node.resolveSpec(variant);
  const { factory, sinks } = TelemTest.createChannels();
  const control = createControl();
  const Synnax = createSynnaxWrapper({
    client: null,
    additionalRegistry: {
      ...button.REGISTRY,
      ...setpoint.REGISTRY,
      ...stateIndicator.REGISTRY,
      ...readout.REGISTRY,
      ...control.registry,
    },
    telemFactories: [factory],
    renderContext: canvasTest.record(),
  });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Synnax>
      <TestProvider>
        <Mode editable={editable}>{children}</Mode>
      </TestProvider>
    </Synnax>
  );
  const result = renderNode(
    Wrapper,
    <Symbol
      nodeKey={KEY}
      selected={selected}
      name="N1"
      onNameChange={vi.fn()}
      onConfigChange={vi.fn()}
      config={schematic.nodeConfigZ.parse({
        variant,
        commandChannel: COMMAND,
        ...config,
      })}
    />,
  );
  await act(async () => {});
  const sent = (key: channel.Key = COMMAND): number[] => sinks.get(key)?.values ?? [];
  return { ...result, control, sent };
};

const fire = async (
  type: "click" | "mouseDown" | "mouseUp",
  el: Element | Document,
): Promise<void> => await act(async () => void fireEvent[type](el));

const type = async (container: HTMLElement): Promise<HTMLInputElement> => {
  const input = container.querySelector("input");
  if (input == null) throw new Error("no input");
  await act(async () => {
    fireEvent.change(input, { target: { value: "42" } });
    fireEvent.blur(input);
  });
  return input;
};

describe("Node control", () => {
  describe("setpoint", () => {
    it("should send while this schematic has control", async () => {
      const { container, getByText, control, sent } = await renderCommand("setpoint");
      await control.hold({ channel: COMMAND, key: SELF });
      await type(container);
      await fire("click", getByText("Set"));
      expect(sent()).toEqual([42]);
    });

    it("should send nothing and keep the number while another has control", async () => {
      const { container, getByText, control, sent } = await renderCommand("setpoint");
      await control.hold({ channel: COMMAND, key: "purge" });
      const input = await type(container);
      await fire("click", getByText("Set"));
      expect(sent()).toEqual([]);
      expect(input.value).toBe("42");
      // The number goes out once the schematic has control.
      await control.hold({ channel: COMMAND, key: SELF });
      await fire("click", getByText("Set"));
      expect(sent()).toEqual([42]);
    });
  });

  it.each<[string, schematic.PlacedItem["item"][]]>([
    ["nobody placed", []],
    ["a person placed under the name", ["label", "control"]],
    ["a person placed above the name", ["control", "label"]],
  ])("should hold the symbol still when an icon that %s comes", async (_, items) => {
    const { container, getByText, getByRole, control } = await renderCommand(
      "setpoint",
      { places: { items: items.map((item) => ({ item, side: "bottom" })) } },
      false,
    );
    const boxes = (): box.Box[] =>
      [getByText("N1"), getByRole("textbox")].map((el) => box.construct(el));
    const before = boxes();
    await control.hold({ channel: COMMAND, key: "purge" });
    expect(container.querySelector(".pluto-control-icon")).not.toBeNull();
    expect(boxes()).toEqual(before);
  });

  it.each<[string, schematic.PlacedItem["item"][]]>([
    ["under", ["label", "control"]],
    ["above", ["control", "label"]],
  ])("should show a hidden icon placed %s the name clear of it", async (_, items) => {
    const { container, getByText, control } = await renderCommand(
      "setpoint",
      {
        control: { hidden: true },
        places: { items: items.map((item) => ({ item, side: "bottom" })) },
      },
      false,
    );
    await control.hold({ channel: COMMAND, key: "purge" });
    const icon = (): Element | null => container.querySelector(".pluto-control-icon");
    expect(icon()).toBeNull();
    const boxes = (): box.Box[] =>
      [getByText("N1"), getByText("Set")].map((el) => box.construct(el));
    await type(container);
    const before = boxes();
    await fire("click", getByText("Set"));
    const shown = icon();
    if (shown == null) throw new Error("no icon");
    expect(boxes()).toEqual(before);
    for (const b of before)
      expect(box.areaIsZero(box.intersection(b, box.construct(shown)))).toBe(true);
  });

  describe("icon while a person edits", () => {
    const PLACED = { places: { items: [{ item: "control", side: "bottom" }] } };
    const renderIcon = async (
      config: Record<string, unknown>,
      selected: boolean = false,
    ) => {
      const r = await renderCommand("setpoint", config, true, selected);
      await r.control.hold({ channel: COMMAND, key: "purge", name: "Purge" });
      return r.queryByRole("button", { name: "Control icon" });
    };

    it("should show where a person placed it", async () => {
      expect(await renderIcon(PLACED)).not.toBeNull();
    });

    it("should show where nobody placed it only on a selected symbol", async () => {
      expect(await renderIcon({})).toBeNull();
      expect(await renderIcon({}, true)).not.toBeNull();
    });

    it("should not show when a person hid it", async () => {
      const hidden = { ...PLACED, control: { hidden: true } };
      expect(await renderIcon(hidden, true)).toBeNull();
    });

    it("should have the box of the icon that operates", async () => {
      const edit = await renderIcon(PLACED);
      if (edit == null) throw new Error("no icon");
      const size = box.dims(box.construct(edit));
      const { container, control } = await renderCommand("setpoint", PLACED, false);
      await control.hold({ channel: COMMAND, key: "purge" });
      const icon = container.querySelector(".pluto-control-icon");
      if (icon == null) throw new Error("no icon");
      expect(box.dims(box.construct(icon))).toEqual(size);
    });
  });

  describe.each<[Node.Variant, "button" | "textbox"]>([
    ["button", "button"],
    ["setpoint", "textbox"],
  ])("%s with no channel", (variant, role) => {
    const UNSET = { commandChannel: 0 };
    const isDisabled = (el: Element): boolean =>
      el.closest(":disabled, [aria-disabled='true'], .lyra--disabled") != null;

    it("should take no press", async () => {
      const { getByRole, sent } = await renderCommand(variant, UNSET, false);
      expect(isDisabled(getByRole(role))).toBe(true);
      await fire("click", getByRole(role));
      expect(sent(0)).toEqual([]);
    });

    it("should keep its look while a person edits", async () => {
      const { getByRole } = await renderCommand(variant, UNSET, true);
      expect(isDisabled(getByRole(role))).toBe(false);
    });
  });

  describe("momentary button", () => {
    const render = async () => {
      const r = await renderCommand("button", { mode: "momentary" });
      return { ...r, face: r.getByRole("button", { name: "N1" }) };
    };

    it("should send nothing while another has control", async () => {
      const { face, control, sent } = await render();
      await control.hold({ channel: COMMAND, key: "purge" });
      await fire("mouseDown", face);
      await fire("mouseUp", document);
      expect(sent()).toEqual([]);
    });

    it("should send the release of a press that went out", async () => {
      const { face, control, sent } = await render();
      await fire("mouseDown", face);
      await control.hold({ channel: COMMAND, key: "purge" });
      await fire("mouseUp", document);
      expect(sent()).toHaveLength(2);
    });

    it("should send no release for a press that did not go out", async () => {
      const { face, control, sent } = await render();
      await control.hold({ channel: COMMAND, key: "purge" });
      await fire("mouseDown", face);
      await control.hold({ channel: COMMAND, key: SELF });
      await fire("mouseUp", document);
      expect(sent()).toEqual([]);
    });
  });
});
