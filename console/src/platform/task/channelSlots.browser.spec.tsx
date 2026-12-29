// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, labjack } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import type { FC } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Task } from "@/platform/task";
import { renderTaskFormTab } from "@/platform/task/testutil";

const KEYS = ["a", "b", "c"];

const channelPath = (key: string): string => `config.channels.${key}.channel`;

const namePath = (key: string): string => `config.channels.${key}.name`;

const schemas = {
  type: z.literal("labjack_read"),
  config: labjack.readConfigZ,
  statusData: z.unknown(),
};

const client = createTestClient();

const createChannel = async (): Promise<channel.Channel> =>
  await client.channels.create({ name: uniqueName("slot"), dataType: "float32" });

describe("channelSlots", () => {
  /** Renders a form of a stored read task with three new channels. */
  const openForm = async (Fields: FC) => {
    const rack = await client.racks.create({ name: uniqueName("rack") });
    const device = await client.labjack.devices.create({
      rack: rack.key,
      name: uniqueName("LabJack"),
      serial: Math.floor(Math.random() * 0xfffffffe) + 1,
      connection: "LJM_ctUSB",
      model: "t7",
      identifier: `lj_${id.create().slice(0, 8)}`,
    });
    const { key: taskKey } = await rack.createTask({
      name: uniqueName("slots"),
      type: "labjack_read",
      config: {
        device: device.key,
        channels: KEYS.map((key, i) => ({ type: "analog", key, port: `AIN${i}` })),
      },
    });
    await renderTaskFormTab(
      Task.wrapForm<typeof schemas>({
        Form: Fields,
        schemas,
        deployConfigZ: schemas.config,
        type: "labjack_read",
      }),
      { client, taskKey },
    );
  };

  /** Renders the channel fields of the task, once settled. */
  const openFields = async () => {
    const { Counted, counts, reset } = createRenderCounter();
    let form: Form.ContextValue | undefined;
    const Fields = () => {
      form = Form.useContext();
      return KEYS.map((key) => (
        <Counted key={key} id={key}>
          <Task.ChannelField
            path={channelPath(key)}
            namePath={namePath(key)}
            defaultName={`default_${key}`}
          />
        </Counted>
      ));
    };
    await openForm(Fields);
    const set = (path: string, value: unknown): void =>
      act(() => form?.set(path, value));
    // The Core has named the slots once it numbers a name that another channel has.
    const settle = async (key: string): Promise<void> => {
      const { name } = await createChannel();
      set(namePath(key), name);
      await screen.findByText(`Saves as ${name}_2`);
    };
    await settle("a");
    reset();
    return { counts, set, settle };
  };

  it("should not render the channel fields of the other entries after a rename", async () => {
    const { counts, settle } = await openFields();
    await settle("a");
    expect(counts.get("a")).toBeGreaterThan(0);
    expect(counts.get("b")).toBeUndefined();
    expect(counts.get("c")).toBeUndefined();
  });

  it("should not render a name again when the first answer keeps it", async () => {
    const { Counted, counts } = createRenderCounter();
    const Name = () => Task.usePlannedChannelName(channelPath("a"), "pressure");
    const Count = () => `creates ${Task.useNewChannelCount()}`;
    await openForm(() => (
      <>
        <Counted id="name">
          <Name />
        </Counted>
        <Count />
      </>
    ));
    await screen.findByText(/creates [1-9]/);
    screen.getByText(/pressure/);
    expect(counts.get("name")).toBeUndefined();
  });

  it("should offer a channel again once another entry gives it up", async () => {
    const { set } = await openFields();
    const { key, name } = await createChannel();
    set(channelPath("a"), key);
    fireEvent.click(screen.getAllByText("New channel")[0]);
    const search = await screen.findByPlaceholderText("Search channels...");
    fireEvent.change(search, { target: { value: name } });
    const offered = () =>
      screen.getAllByRole("option").map(({ textContent }) => textContent);
    await waitFor(() => expect(offered()).toEqual(["New channel"]));
    set(channelPath("a"), 0);
    await waitFor(() => expect(offered()).toEqual([name, "New channel"]));
  });
});
