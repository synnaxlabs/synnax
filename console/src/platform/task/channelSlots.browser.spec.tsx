// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, labjack, type Synnax, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { deep, id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { type FC, Profiler } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

import { Task } from "@/platform/task";
import {
  planChannelNames,
  renderInTaskFormWithClient,
  renderTaskFormTab,
} from "@/platform/task/testutil";

const KEYS = ["a", "b", "c"];

const segments = (path: deep.Target<unknown>): string[] =>
  String(path).split(deep.SEPARATOR);

interface StoredTask {
  taskKey: task.Key;
  /** The names that the Core plans for the channels, in the order of KEYS. */
  names: string[];
}

const schemas = {
  type: z.literal("labjack_read"),
  config: labjack.readConfigZ,
  statusData: z.unknown(),
};

const { channels } = deep.path<Task.Values<typeof schemas>>().config;

const client = createTestClient();

const createChannel = async (): Promise<channel.Channel> =>
  await client.channels.create({ name: uniqueName("slot"), dataType: "float32" });

describe("channelSlots", () => {
  /** Creates a read task with three new channels. */
  const createTask = async (): Promise<StoredTask> => {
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
    const names = KEYS.map((_, i) => `${device.identifier}_AIN${i}`);
    return { taskKey, names };
  };

  /** Renders a form of the task, as the client. */
  const openForm = async (Fields: FC, { taskKey }: StoredTask, as = client) => {
    await renderTaskFormTab(
      Task.wrapForm<typeof schemas>({
        Form: Fields,
        schemas,
        deployConfigZ: schemas.config,
        type: "labjack_read",
      }),
      { client, as, taskKey },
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
            path={channels[key].channel}
            namePath={channels[key].name}
          />
        </Counted>
      ));
    };
    await openForm(Fields, await createTask());
    const set = <V,>(path: deep.Target<V>, value: NoInfer<V>): void =>
      act(() => form?.set(path, value));
    // The Core has named the slots once it numbers a name that another channel has.
    const settle = async (key: string): Promise<void> => {
      const { name } = await createChannel();
      set(channels[key].name, name);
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

  /** Holds each read of the slots by the client until release. */
  const holdReads = (as: Synnax) => {
    const read = as.tasks.retrieveChannelSlots.bind(as.tasks);
    const { promise, resolve: release } = Promise.withResolvers<void>();
    const spy = vi.spyOn(as.tasks, "retrieveChannelSlots");
    spy.mockImplementation(async (key) => {
      await promise;
      return await read(key);
    });
    return { spy, release };
  };

  const Lines = () =>
    KEYS.map((key) => (
      <Task.ChannelName
        key={key}
        channel={0}
        path={channels[key].channel}
        namePath={channels[key].name}
      />
    ));

  it("should open before the first answer, which names all lines at once", async () => {
    const as = createTestClient();
    const stored = await createTask();
    const { spy, release } = holdReads(as);
    const handleRender = vi.fn();
    await openForm(
      () => (
        <Profiler id="lines" onRender={handleRender}>
          <Lines />
        </Profiler>
      ),
      stored,
      as,
    );
    expect(spy).toHaveBeenCalledTimes(1);
    expect(screen.getAllByText("New channel")).toHaveLength(3);
    handleRender.mockClear();
    release();
    for (const name of stored.names) await screen.findByText(name);
    expect(handleRender).toHaveBeenCalledTimes(1);
  });

  it("should show the last answer in the first render of a form opened again", async () => {
    const as = createTestClient();
    const stored = await createTask();
    await openForm(Lines, stored, as);
    await screen.findByText(stored.names[0]);
    cleanup();
    holdReads(as);
    const seen: (string | undefined)[] = [];
    const First = () => {
      seen.push(Task.usePlannedChannelName(channels.a.channel));
      return "opened";
    };
    await openForm(First, stored, as);
    await screen.findByText("opened");
    expect(seen[0]).toBe(stored.names[0]);
  });

  it("should keep the last name while a new answer loads", async () => {
    const as = createTestClient();
    const stored = await createTask();
    let form: Form.ContextValue | undefined;
    const Fields = () => {
      form = Form.useContext();
      return <Lines />;
    };
    await openForm(Fields, stored, as);
    await screen.findByText(stored.names[0]);
    const { spy, release } = holdReads(as);
    act(() => form?.set(channels.a.port, "AIN9"));
    await waitFor(() => expect(spy).toHaveBeenCalled());
    expect(screen.getByText(stored.names[0])).toBeTruthy();
    release();
    await screen.findByText(stored.names[0].replace("AIN0", "AIN9"));
  });

  it("should name the lines at the next answer when the first one fails", async () => {
    const as = createTestClient();
    const stored = await createTask();
    const error = new Error("no answer");
    vi.spyOn(as.tasks, "retrieveChannelSlots").mockRejectedValueOnce(error);
    const log = vi.spyOn(console, "error").mockImplementation(() => {});
    onTestFinished(() => log.mockRestore());
    await openForm(Lines, stored, as);
    await waitFor(() =>
      expect(log).toHaveBeenCalledWith("failed to read the channel slots", error),
    );
    expect(screen.getAllByText("New channel")).toHaveLength(3);
    // A new channel can take a planned name, so it makes the form read again.
    await as.channels.create({ name: uniqueName("slot"), dataType: "float32" });
    await screen.findByText(stored.names[0]);
  });

  describe("count of new channels", () => {
    const seen: (number | undefined)[] = [];
    const Count = () => {
      const count = Task.useNewChannelCount();
      seen.push(count);
      return `creates ${count}`;
    };

    it("should not count an entry that is off", async () => {
      const stored = await createTask();
      await openForm(Count, stored);
      await screen.findByText("creates 3");
      const path = segments(channels.b.disabled);
      await client.tasks.dispatch(stored.taskKey, task.set({ path, value: true }));
      await screen.findByText("creates 2");
    });

    it("should not count from before a deploy in a form opened again", async () => {
      const as = createTestClient();
      const stored = await createTask();
      await openForm(Count, stored, as);
      await screen.findByText("creates 3");
      cleanup();
      for (const key of KEYS)
        await as.tasks.dispatch(
          stored.taskKey,
          task.set({
            path: segments(channels[key].channel),
            value: (await createChannel()).key,
          }),
        );
      await as.tasks.settled(stored.taskKey);
      holdReads(as);
      seen.length = 0;
      await openForm(Count, stored, as);
      await screen.findByText("creates 0");
      expect(seen[0]).toBe(0);
    });
  });

  it("should not show the name of another message after a message above goes", async () => {
    const { messages } = deep.path<{ config: { messages: Message[] } }>().config;
    interface Message {
      message: string;
      bindings: { field: string; channel: channel.Key }[];
    }
    const createMessage = (message: string): Message => ({
      message,
      bindings: [{ field: "value", channel: 0 }],
    });
    const both = [createMessage("first"), createMessage("second")];
    const pathOf = (i: number) => messages[i].bindings[0].channel;
    const key = planChannelNames(
      client,
      [
        [pathOf(0), "first_value"],
        [pathOf(1), "second_value"],
      ],
      { config: { messages: both } },
    );
    const { form } = await renderInTaskFormWithClient(
      <Task.ChannelName channel={0} path={pathOf(0)} />,
      { client, values: { key, config: { messages: both } } },
    );
    await screen.findByText("first_value");
    act(() => form.current?.set(messages, [both[1]]));
    await screen.findByText("New channel");
  });

  it("should offer a channel again once another entry gives it up", async () => {
    const { set } = await openFields();
    const { key, name } = await createChannel();
    set(channels.a.channel, key);
    fireEvent.click(screen.getAllByText("New channel")[0]);
    const search = await screen.findByPlaceholderText("Search channels...");
    fireEvent.change(search, { target: { value: name } });
    const offered = () =>
      screen.getAllByRole("option").map(({ textContent }) => textContent);
    await waitFor(() => expect(offered()).toEqual(["Create channel"]));
    set(channels.a.channel, 0);
    await waitFor(() => expect(offered()).toEqual([name, "Create channel"]));
  });
});
