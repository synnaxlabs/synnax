// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep, id } from "@synnaxlabs/x";
import { fireEvent, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { CreatePromptStub } from "@/enumeration/testutil";
import { Cell } from "@/table/cells";
import { createAsyncSynnaxWrapper, renderForm } from "@/testutil";

type Variant = "button" | "switch" | "setpoint" | "select";

const VARIANTS: Variant[] = ["button", "switch", "setpoint", "select"];

const path = deep.path<table.ButtonCellConfig>();

const client = createTestClient();

describe("control cell forms", () => {
  let wrapper: FC<PropsWithChildren>;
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
  });

  const renderCellForm = (
    config: { variant: Variant } & Partial<
      Record<"mode" | "commandChannel" | "stateChannel", string | number>
    >,
    tab: "control" | "style" = "control",
  ) => {
    const C = Cell.REGISTRY[config.variant];
    const result = renderForm(
      <C.Form tab={tab} onTabChange={vi.fn()} />,
      table.cellConfigZ.parse(config),
      table.cellConfigZ,
      wrapper,
    );
    const labels = () =>
      Array.from(
        result.container.querySelectorAll(".lyra-input-label"),
        (el) => el.textContent?.trim() ?? "",
      );
    return { ...result, labels };
  };

  it.each<[Variant, string[]]>([
    [
      "button",
      ["Channel", "Enumeration", "Channel", "Mode", "Delay", "Confirm", "Timeout"],
    ],
    ["switch", ["Channel", "Channel", "Delay", "Timeout"]],
    ["setpoint", ["Channel", "Channel", "Step", "Delay", "Timeout"]],
    ["select", ["Channel", "Enumeration", "Channel", "Delay", "Timeout"]],
  ])("should show how a %s commands on the control tab", (variant, expected) => {
    expect(renderCellForm({ variant }).labels()).toEqual(expected);
  });

  it.each<[Variant, string[]]>([
    ["button", ["Label", "Color"]],
    ["switch", ["Color"]],
    ["setpoint", ["Units", "Size", "Color"]],
    ["select", ["Color"]],
  ])("should show how a %s looks on the style tab", (variant, expected) => {
    expect(renderCellForm({ variant }, "style").labels()).toEqual(expected);
  });

  it("should show the units of a select whose channel has a unit", async () => {
    const { key: commandChannel } = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
      unit: "psi",
    });
    const { labels } = renderCellForm({ variant: "select", commandChannel });
    await waitFor(() =>
      expect(labels().slice(0, 3)).toEqual(["Channel", "Enumeration", "Units"]),
    );
  });

  it("should offer no delay and no confirm for a momentary button", () => {
    const { labels } = renderCellForm({ variant: "button", mode: "momentary" });
    expect(labels()).toEqual(["Channel", "Enumeration", "Channel", "Mode", "Timeout"]);
  });

  it.each(VARIANTS)(
    "should store 0 when a %s loses its command channel",
    async (variant) => {
      const { findByLabelText, value } = renderCellForm({
        variant,
        commandChannel: ch.key,
      });
      fireEvent.click(await findByLabelText(`Clear ${ch.name}`));
      await waitFor(() => expect(value(path.commandChannel)).toBe(0));
    },
  );
});
