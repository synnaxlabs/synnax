// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Text } from "@synnaxlabs/lyra/text";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import { createNIDevice, renderNITaskForm } from "@/feature/ni/task/testutil";
import { Task } from "@/platform/task";
import {
  clickDeploy,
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
  await client.tasks.create({ ...ZERO_DRAFT, config }, NI.Task.DIGITAL_WRITE_SCHEMAS, {
    renameIfTaken: true,
  });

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

  it("should create command and state channels for each line", async () => {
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
    const nameOf = async (key: number) => (await client.channels.retrieve(key)).name;
    expect(await nameOf(onA.cmdChannel)).toBe(`${a.identifier}_do_0_0_cmd`);
    expect(await nameOf(onB.cmdChannel)).toBe(`${b.identifier}_do_0_0_cmd`);
  });

  it("should keep the channels of an output that moves to another line", async () => {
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
    const [{ cmdChannel, stateChannel }] = deployed.config.channels;
    const cmd = await client.channels.retrieve(cmdChannel);
    await screen.findByText(cmd.name);
    commitFieldInput(screen.getByLabelText<HTMLInputElement>("Line"), "7");
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: rendered.draft.key,
        schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
      });
      expect(saved.config.channels[0]).toMatchObject({
        line: 7,
        cmdChannel,
        stateChannel,
      });
    });
    expect(screen.getByText(cmd.name)).toBeTruthy();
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
    expect(config.channels[0]).toMatchObject({ cmdChannel: 0, stateChannel: 0 });
    expect(config.channels[1].cmdChannel).not.toBe(0);
    expect(config.channels[1].stateChannel).not.toBe(0);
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

  it("should name the channel whose command name another channel has", async () => {
    const dev = await createNIDevice(client);
    const { container } = await renderDigitalWrite(
      createConfig(
        [2, 3].map((line) => createChannel(0, line, { cmdChannelName: "twin_cmd" })),
        dev.key,
      ),
    );
    await clickDeploy(container);
    const text = await screen.findByText(
      "port0/line2 command name: Name twin_cmd is used for multiple channels",
    );
    const described = document.querySelector(`[aria-describedby="${text.id}"]`);
    expect(described?.textContent).toBe("twin_cmd");
  });

  it("should name the device of a line that another device also has", async () => {
    const a = await createNIDevice(client);
    const b = await createNIDevice(client, { rack: a.rack });
    const { container } = await renderDigitalWrite(
      createConfig(
        [a, b].map(({ key }) =>
          createChannel(0, 2, { device: key, cmdChannelName: "twin_cmd" }),
        ),
      ),
    );
    await clickDeploy(container);
    await screen.findByText(
      `${a.name} port0/line2 command name: Name twin_cmd is used for multiple channels`,
    );
  });

  it("should not name the device of a line that no other device has", async () => {
    const a = await createNIDevice(client);
    const b = await createNIDevice(client, { rack: a.rack });
    const { container } = await renderDigitalWrite(
      createConfig(
        [a, b].map(({ key }, i) =>
          createChannel(0, 2 + i, { device: key, cmdChannelName: "twin_cmd" }),
        ),
      ),
    );
    await clickDeploy(container);
    await screen.findByText(
      "port0/line2 command name: Name twin_cmd is used for multiple channels",
    );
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
