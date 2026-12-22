// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, type task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Text } from "@synnaxlabs/lyra/text";
import { id, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { NI } from "@/feature/ni";
import { createNIDevice, renderNITaskForm } from "@/feature/ni/task/testutil";
import { Task } from "@/platform/task";
import {
  clickFailedDeploy,
  commitFieldInput,
  createWithHook,
  deployAndAwaitTask,
  findChannelListItem,
  preloadForms,
} from "@/platform/task/testutil";
import { awaitTextEditing, commitTextEdit } from "@/testutil";

const client = createTestClient();

await preloadForms(NI.Task.FORMS);

interface CreateChannelOverrides extends Partial<NI.Task.DOChannel> {}

const createChannel = (
  port: number,
  line: number,
  overrides: CreateChannelOverrides = {},
): NI.Task.DOChannel => ({
  ...NI.Task.createDOChannel(),
  key: id.create(),
  port,
  line,
  ...overrides,
});

// Drafts carry no key; the created row mints its own.
const ZERO_DRAFT: task.New<NI.Task.DigitalWriteSchemas> = {
  name: "NI digital write task",
  type: NI.Task.DIGITAL_WRITE_TYPE,
  config: NI.Task.DIGITAL_WRITE_SCHEMAS.config.parse({}),
};

const createDraft = async (
  config: task.Payload<NI.Task.DigitalWriteSchemas>["config"],
) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, NI.Task.DIGITAL_WRITE_SCHEMAS);

const renderDigitalWrite = async (
  config: task.Payload<NI.Task.DigitalWriteSchemas>["config"],
) => {
  const draft = await createDraft(config);
  const rendered = await renderNITaskForm(NI.Task.FORMS[NI.Task.DIGITAL_WRITE_TYPE], {
    client,
    taskKey: draft.key,
  });
  return { ...rendered, draft };
};

// Channels without a device of their own take the given one.
const createConfig = (channels: NI.Task.DOChannel[], device?: string) => ({
  ...NI.Task.DIGITAL_WRITE_SCHEMAS.config.parse({}),
  channels: channels.map((c) => ({ ...c, device: c.device ?? device })),
});

describe("DigitalWrite", () => {
  it("should write edits to a channel's line number back into the form", async () => {
    await renderDigitalWrite(
      createConfig([
        createChannel(0, 0, { cmdChannelName: "cmd_a", stateChannelName: "state_a" }),
        createChannel(0, 1, { cmdChannelName: "cmd_b", stateChannelName: "state_b" }),
      ]),
    );
    await waitFor(() => expect(screen.getByText("cmd_b")).toBeTruthy());
    commitFieldInput(screen.getByDisplayValue("1"), "5");
    await waitFor(() => expect(screen.getByDisplayValue("5")).toBeTruthy());
    expect(screen.queryByDisplayValue("1")).toBeNull();
  });

  it("should create per-line command and state channels keyed by port and line", async () => {
    const dev = await createNIDevice(client);
    const rendered = await renderDigitalWrite(
      createConfig([createChannel(0, 0), createChannel(0, 1)], dev.key),
    );
    await deployAndAwaitTask(client, rendered.container, rendered.draft.key);
    const created = await client.tasks.retrieve({
      key: rendered.draft.key,
      schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
    });
    expect(created.type).toBe(NI.Task.DIGITAL_WRITE_TYPE);
    expect(created.rack).toBe(dev.rack);
    const [c0, c1] = created.config.channels;
    expect(c0.cmdChannel).not.toBe(0);
    expect(c1.stateChannel).not.toBe(0);

    const identifier = dev.identifier;
    const cmd = await client.channels.retrieve(c0.cmdChannel);
    expect(cmd.name).toBe(`${identifier}_do_0_0_cmd`);
    const state = await client.channels.retrieve(c1.stateChannel);
    expect(state.name).toBe(`${identifier}_do_0_1_state`);

    const [updated] = await NI.Device.retrieveTargets(
      client,
      [dev.key],
      "digitalOutput",
    );
    expect(updated.channels.channels["0l0"]).toEqual({
      command: c0.cmdChannel,
      state: c0.stateChannel,
    });
    expect(updated.channels.channels["0l1"]).toEqual({
      command: c1.cmdChannel,
      state: c1.stateChannel,
    });
    const stateIndex = await client.channels.retrieve(state.index);
    expect(stateIndex.name).toBe(`${identifier}_do_state_time`);
    expect(stateIndex.isIndex).toBe(true);
  });

  it("should deploy after a failed deploy that created command indexes", async () => {
    const dev = await createNIDevice(client);
    const cmdChannelName = uniqueName("do_cmd");
    const taken = await client.channels.create({
      name: cmdChannelName,
      dataType: "uint8",
      virtual: true,
    });
    const rendered = await renderDigitalWrite(
      createConfig([createChannel(0, 0, { cmdChannelName })], dev.key),
    );
    await clickFailedDeploy(rendered.container);
    await client.channels.delete(taken.key);
    const { config } = await deployAndAwaitTask(
      client,
      rendered.container,
      rendered.draft.key,
      NI.Task.DIGITAL_WRITE_SCHEMAS,
    );
    expect(config.channels[0].cmdChannel).not.toBe(0);
  });

  it("should deploy after a lost connection left the command index", async () => {
    const dev = await createNIDevice(client);
    const cmdChannelName = uniqueName("do_cmd");
    const taken = await client.channels.create({
      name: cmdChannelName,
      dataType: "uint8",
      virtual: true,
    });
    const { container, draft } = await renderDigitalWrite(
      createConfig([createChannel(0, 0, { cmdChannelName })], dev.key),
    );
    const lost = [
      vi
        .spyOn(client.channels, "delete")
        .mockRejectedValueOnce(new Error("the connection is lost")),
      // The failed cleanup logs its error.
      vi.spyOn(console, "error").mockImplementation(() => {}),
    ];
    onTestFinished(() => lost.forEach((spy) => spy.mockRestore()));
    await clickFailedDeploy(container);
    const left = await client.channels.retrieve(`${cmdChannelName}_time`);
    await client.channels.delete(taken.key);
    await deployAndAwaitTask(
      client,
      container,
      draft.key,
      NI.Task.DIGITAL_WRITE_SCHEMAS,
    );
    const cmd = await client.channels.retrieve(cmdChannelName);
    expect(cmd.index).toBe(left.key);
  });

  it("should deploy after a lost connection left every new channel", async () => {
    const dev = await createNIDevice(client);
    const cmdChannelName = uniqueName("do_cmd");
    const { container, draft } = await renderDigitalWrite(
      createConfig([createChannel(0, 0, { cmdChannelName })], dev.key),
    );
    const lost = vi
      .spyOn(client.ni.devices, "dispatch")
      .mockRejectedValueOnce(new Error("the connection is lost"));
    onTestFinished(() => lost.mockRestore());
    await clickFailedDeploy(container);
    const left = await client.channels.retrieve(cmdChannelName);
    await deployAndAwaitTask(
      client,
      container,
      draft.key,
      NI.Task.DIGITAL_WRITE_SCHEMAS,
    );
    const [target] = await NI.Device.retrieveTargets(
      client,
      [dev.key],
      "digitalOutput",
    );
    const [pair] = Object.values(target.channels.channels);
    expect(pair.command).toBe(left.key);
    expect(pair.state).not.toBe(0);
  });

  it("should create the command and state channels of each device on deploy", async () => {
    const a = await createNIDevice(client);
    const b = await createNIDevice(client, { rack: a.rack });
    const rendered = await renderDigitalWrite(
      createConfig([
        createChannel(0, 0, { device: a.key }),
        createChannel(0, 0, { device: b.key }),
      ]),
    );
    const { config } = await deployAndAwaitTask(
      client,
      rendered.container,
      rendered.draft.key,
      NI.Task.DIGITAL_WRITE_SCHEMAS,
    );
    const [onA, onB] = config.channels;
    expect(onA.cmdChannel).not.toBe(onB.cmdChannel);
    const targets = await NI.Device.retrieveTargets(
      client,
      [a.key, b.key],
      "digitalOutput",
    );
    const mapped = (key: string) =>
      targets.find((t) => t.key === key)?.channels.channels["0l0"];
    expect(mapped(a.key)).toEqual({ command: onA.cmdChannel, state: onA.stateChannel });
    expect(mapped(b.key)).toEqual({ command: onB.cmdChannel, state: onB.stateChannel });
  });

  // A row still showing the channel its old line mapped would rename that channel
  // instead of the one the row now names.
  it("should unbind a row moved to a line the device maps nothing for", async () => {
    const dev = await createNIDevice(client);
    const rendered = await renderDigitalWrite(
      createConfig([createChannel(0, 0)], dev.key),
    );
    const deployed = await deployAndAwaitTask(
      client,
      rendered.container,
      rendered.draft.key,
      NI.Task.DIGITAL_WRITE_SCHEMAS,
    );
    const cmd = await client.channels.retrieve(deployed.config.channels[0].cmdChannel);
    await screen.findByText(cmd.name);
    commitFieldInput(screen.getByLabelText<HTMLInputElement>("Line"), "7");
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: rendered.draft.key,
        schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
      });
      expect(saved.config.channels[0].line).toBe(7);
      expect(saved.config.channels[0].cmdChannel).toBe(0);
      expect(saved.config.channels[0].stateChannel).toBe(0);
    });
    expect(screen.queryByText(cmd.name)).toBeNull();
  });

  it("should use custom command and state channel names when provided", async () => {
    const dev = await createNIDevice(client);
    const cmdName = uniqueName("do_cmd");
    const stateName = uniqueName("do_state");
    const rendered = await renderDigitalWrite(
      createConfig(
        [
          createChannel(0, 0, {
            cmdChannelName: cmdName,
            stateChannelName: stateName,
          }),
        ],
        dev.key,
      ),
    );
    await deployAndAwaitTask(client, rendered.container, rendered.draft.key);
    const created = await client.tasks.retrieve({
      key: rendered.draft.key,
      schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
    });
    const [c0] = created.config.channels;
    const cmd = await client.channels.retrieve(c0.cmdChannel);
    expect(cmd.name).toBe(cmdName);
    const state = await client.channels.retrieve(c0.stateChannel);
    expect(state.name).toBe(stateName);
    const cmdIndex = await client.channels.retrieve(cmd.index);
    expect(cmdIndex.name).toBe(`${cmdName}_time`);
  });

  it("should bind a new entry to the channel the device already maps, so a rename reaches the Core", async () => {
    const dev = await createNIDevice(client);
    const first = await renderDigitalWrite(
      createConfig([createChannel(0, 0)], dev.key),
    );
    await deployAndAwaitTask(client, first.container, first.draft.key);
    const firstTask = await client.tasks.retrieve({
      key: first.draft.key,
      schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
    });
    first.unmount();
    const [bound] = firstTask.config.channels;
    const cmd = await client.channels.retrieve(bound.cmdChannel);
    const state = await client.channels.retrieve(bound.stateChannel);
    const ch = createChannel(0, 0);
    const second = await renderDigitalWrite(createConfig([ch], dev.key));
    await screen.findByText(cmd.name);
    await screen.findByText(state.name);
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: second.draft.key,
        schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
      });
      expect(saved.config.channels[0].cmdChannel).toBe(bound.cmdChannel);
      expect(saved.config.channels[0].stateChannel).toBe(bound.stateChannel);
    });
    const renamed = uniqueName("valve_cmd");
    const editID = Task.getChannelNameID(ch.key, "cmd");
    Text.edit(editID);
    const el = await awaitTextEditing(editID);
    act(() => commitTextEdit(el, renamed));
    await waitFor(async () => {
      const after = await client.channels.retrieve(bound.cmdChannel);
      expect(after.name).toBe(renamed);
    });
  });

  it("should reuse existing channels when redeployed", async () => {
    const dev = await createNIDevice(client);
    const config = createConfig([createChannel(0, 0)], dev.key);
    const first = await renderDigitalWrite(config);
    await deployAndAwaitTask(client, first.container, first.draft.key);
    const firstTask = await client.tasks.retrieve({
      key: first.draft.key,
      schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
    });
    first.unmount();
    const second = await renderDigitalWrite(config);
    await deployAndAwaitTask(client, second.container, second.draft.key);
    await waitFor(async () => {
      const again = await client.tasks.retrieve({
        key: second.draft.key,
        schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
      });
      expect(again.config.channels[0].cmdChannel).toBe(
        firstTask.config.channels[0].cmdChannel,
      );
    });
  });

  // The command channels hold indexes of their own, so a new state index must leave
  // them bound. Recreating them fails on their names, which they still hold.
  it("should keep the command channels when the state index is recreated", async () => {
    const dev = await createNIDevice(client);
    const config = createConfig([createChannel(0, 0)], dev.key);
    const first = await renderDigitalWrite(config);
    await deployAndAwaitTask(client, first.container, first.draft.key);
    const firstTask = await client.tasks.retrieve({
      key: first.draft.key,
      schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
    });
    first.unmount();
    const [{ cmdChannel, stateChannel }] = firstTask.config.channels;
    const { index: stateIndex } = await client.channels.retrieve(stateChannel);
    await client.tasks.delete(first.draft.key);
    // The Core refuses to delete a channel that the device holds, so clear it first.
    await client.ni.devices.dispatch(
      dev.key,
      ni.device.set({
        path: ["digital_output"],
        value: { 0: { lines: { 0: { command: cmdChannel } } } },
      }),
    );
    await client.channels.delete(stateChannel);
    await client.channels.delete(stateIndex);
    const second = await renderDigitalWrite(config);
    await deployAndAwaitTask(client, second.container, second.draft.key);
    await waitFor(async () => {
      const again = await client.tasks.retrieve({
        key: second.draft.key,
        schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
      });
      expect(again.config.channels[0].cmdChannel).toBe(cmdChannel);
      expect(again.config.channels[0].stateChannel).not.toBe(stateChannel);
    });
  });

  it("should create the task with one channel", async () => {
    const tsk = await createWithHook(
      NI.Task.useCreateDigitalWrite,
      NI.Task.DIGITAL_WRITE_SCHEMAS,
    );
    expect(tsk.config.channels).toHaveLength(1);
  });
});

describe("DigitalWrite disabled channels", () => {
  it("should deploy and redeploy a disabled channel on a line another channel uses", async () => {
    const dev = await createNIDevice(client);
    const first = await renderDigitalWrite(
      createConfig(
        [createChannel(0, 2, { disabled: true }), createChannel(0, 2)],
        dev.key,
      ),
    );
    const { config } = await deployAndAwaitTask(
      client,
      first.container,
      first.draft.key,
      NI.Task.DIGITAL_WRITE_SCHEMAS,
    );
    expect(config.channels[1].cmdChannel).toBe(config.channels[0].cmdChannel);
    expect(config.channels[1].stateChannel).toBe(config.channels[0].stateChannel);
    first.unmount();
    const second = await renderDigitalWrite(config);
    await deployAndAwaitTask(client, second.container, second.draft.key);
  });
});

describe("DigitalWrite channel names", () => {
  it("should show the names deploying gives each channel in the list", async () => {
    const dev = await createNIDevice(client);
    await renderDigitalWrite(createConfig([createChannel(0, 2)], dev.key));
    const { identifier } = dev;
    const item = await findChannelListItem(`${identifier}_do_0_2_cmd`);
    expect(within(item).getByText(`${identifier}_do_0_2_state`)).toBeTruthy();
    expect(within(item).getAllByRole("img", { name: "New channel" })).toHaveLength(2);
  });

  it("should let a disabled channel be renamed", async () => {
    const dev = await createNIDevice(client);
    const ch = createChannel(0, 2, { disabled: true });
    const { draft } = await renderDigitalWrite(createConfig([ch], dev.key));
    await findChannelListItem(`${dev.identifier}_do_0_2_cmd`);
    const editID = Task.getChannelNameID(ch.key, "cmd");
    act(() => Text.edit(editID));
    const el = await awaitTextEditing(editID);
    act(() => commitTextEdit(el, "spare_cmd"));
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
      });
      expect(saved.config.channels[0].cmdChannelName).toBe("spare_cmd");
    });
  });

  it("should not mark a disabled channel on a line another channel uses as new", async () => {
    const dev = await createNIDevice(client);
    await renderDigitalWrite(
      createConfig(
        [
          createChannel(0, 2, { disabled: true, cmdChannelName: "spare_cmd" }),
          createChannel(0, 2, { cmdChannelName: "main_cmd" }),
        ],
        dev.key,
      ),
    );
    const main = await findChannelListItem("main_cmd");
    expect(within(main).getAllByRole("img", { name: "New channel" })).toHaveLength(2);
    const spare = await findChannelListItem("spare_cmd");
    expect(within(spare).queryByRole("img", { name: "New channel" })).toBeNull();
  });
});

describe("DigitalWrite state index", () => {
  const deploy = async (device: string, lines: number[]) => {
    const { container, draft, unmount } = await renderDigitalWrite(
      createConfig(
        lines.map((line) =>
          createChannel(0, line, { cmdChannelName: uniqueName("do_cmd") }),
        ),
        device,
      ),
    );
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      NI.Task.DIGITAL_WRITE_SCHEMAS,
    );
    unmount();
    return { key: draft.key, channels: config.channels };
  };

  const failDeploy = async (device: string, lines: number[], index: string) => {
    const { container, unmount } = await renderDigitalWrite(
      createConfig(
        lines.map((line) =>
          createChannel(0, line, { cmdChannelName: uniqueName("do_cmd") }),
        ),
        device,
      ),
    );
    await clickFailedDeploy(container);
    await screen.findByText(
      new RegExp(`A channel named ${index} already exists. Rename or delete it`),
    );
    unmount();
  };

  it("should give a new line the state index after the index is renamed", async () => {
    const dev = await createNIDevice(client);
    const first = await deploy(dev.key, [0]);
    const state0 = await client.channels.retrieve(first.channels[0].stateChannel);
    await client.channels.rename(state0.index, `${dev.identifier}_do_clock`);
    const second = await deploy(dev.key, [0, 1]);
    const state1 = await client.channels.retrieve(second.channels[1].stateChannel);
    expect(state1.index).toBe(state0.index);
    expect(
      await client.channels.retrieve({ name: [`${dev.identifier}_do_state_time`] }),
    ).toEqual([]);
  });

  it("should name the state index when every state channel on it is deleted", async () => {
    const dev = await createNIDevice(client);
    const name = `${dev.identifier}_do_state_time`;
    const first = await deploy(dev.key, [0]);
    const [{ cmdChannel, stateChannel }] = first.channels;
    const state = await client.channels.retrieve(stateChannel);
    await client.tasks.delete(first.key);
    await client.ni.devices.dispatch(
      dev.key,
      ni.device.set({
        path: ["digital_output"],
        value: { 0: { lines: { 0: { command: cmdChannel } } } },
      }),
    );
    await client.write(TimeStamp.now(), { [state.index]: [TimeStamp.now()] });
    await client.channels.delete(stateChannel);
    await failDeploy(dev.key, [0], name);
    expect((await client.channels.retrieve(state.index)).name).toBe(name);
  });

  it("should refuse a second device with the same identifier", async () => {
    const dev = await createNIDevice(client);
    const other = await createNIDevice(client, { identifier: dev.identifier });
    const name = `${dev.identifier}_do_state_time`;
    const first = await deploy(dev.key, [0]);
    const state = await client.channels.retrieve(first.channels[0].stateChannel);
    await failDeploy(other.key, [0], name);
    expect((await client.channels.retrieve(state.index)).name).toBe(name);
    const stored = await client.ni.devices.retrieve({ key: other.key });
    expect(stored.digitalOutput[0]?.lines[0]?.state).toBeUndefined();
  });
});
