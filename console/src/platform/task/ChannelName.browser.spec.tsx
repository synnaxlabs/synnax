// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/client";
import { createTestClient, newStoredChannel } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { Text } from "@synnaxlabs/lyra/text";
import { deep, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Modals } from "@/platform/modals";
import { findLastButton } from "@/platform/modals/testutil";
import { Task } from "@/platform/task";
import {
  planChannelNames,
  renderInTaskForm,
  renderInTaskFormWithClient,
} from "@/platform/task/testutil";
import { Tree } from "@/platform/tree";
import { awaitTextEditing, commitTextEdit } from "@/testutil";

const path = deep.path<{
  config: { name: string; channel: number };
  name: string;
  channel: number;
}>();

const isMissing = (): boolean =>
  screen.queryByRole("img", { name: "Channel not found" }) != null;

const hoverTip = async (name: string): Promise<string> => {
  fireEvent.pointerOver(screen.getByText(name), { pointerType: "mouse" });
  return (await screen.findByRole("tooltip")).textContent;
};

describe("ChannelName", () => {
  it("should show New channel, dim, while nobody knows the name", async () => {
    await renderInTaskForm(
      <Task.ChannelName
        channel={0}
        path={path.config.channel}
        namePath={path.config.name}
      />,
      { values: { config: { name: "" } } },
    );
    const name = await screen.findByText("New channel");
    expect(screen.getByRole("img", { name: "New channel" })).toBeTruthy();
    const { color } = getComputedStyle(name);
    cleanup();
    await renderInTaskForm(
      <Task.ChannelName
        channel={0}
        path={path.config.channel}
        namePath={path.config.name}
      />,
      { values: { config: { name: "pressure" } } },
    );
    expect(getComputedStyle(await screen.findByText("pressure")).color).not.toBe(color);
  });

  it("should mark a channel that deploying will create as new", async () => {
    await renderInTaskForm(
      <Task.ChannelName
        channel={0}
        path={path.config.channel}
        namePath={path.config.name}
      />,
      { values: { config: { name: "unbound_name" } } },
    );
    await waitFor(() => expect(screen.getByText("unbound_name")).toBeTruthy());
    expect(screen.getByRole("img", { name: "New channel" })).toBeTruthy();
    expect(await hoverTip("unbound_name")).toBe(
      "New channelDeploying the task creates it.",
    );
  });

  it("should show the new icon in place of the given icon", async () => {
    await renderInTaskForm(
      <Task.ChannelName
        channel={0}
        path={path.config.channel}
        namePath={path.config.name}
        icon={<span>lead</span>}
      />,
      { values: { config: { name: "pressure_0" } } },
    );
    await waitFor(() => expect(screen.getByText("pressure_0")).toBeTruthy());
    expect(screen.queryByText("lead")).toBeNull();
    expect(screen.getByRole("img", { name: "New channel" })).toBeTruthy();
  });

  it("should write a committed rename to the form when no channel is bound", async () => {
    const editID = Task.getChannelNameID("unbound");
    const { form } = await renderInTaskForm(
      <Task.ChannelName
        channel={0}
        path={path.config.channel}
        namePath={path.config.name}
        id={editID}
      />,
      { values: { config: { name: "name_before" } } },
    );
    act(() => Text.edit(editID));
    const el = await awaitTextEditing(editID);
    act(() => commitTextEdit(el, "name_after"));
    await waitFor(() =>
      expect(form.current?.get(path.config.name).value).toBe("name_after"),
    );
  });

  it("should show the folder of a new channel after its name", async () => {
    await renderInTaskForm(
      <Task.ChannelName
        channel={0}
        path={path.config.channel}
        namePath={path.config.name}
      />,
      { values: { config: { name: "engine.ox.tank" } } },
    );
    const name = await screen.findByText("tank");
    const folder = screen.getByText("engine.ox");
    expect(name.compareDocumentPosition(folder)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(getComputedStyle(folder).color).not.toBe(getComputedStyle(name).color);
  });

  it.each([
    { typed: "pump", expected: "engine.ox.pump", rule: "keep the folder" },
    { typed: "valves.pump", expected: "valves.pump", rule: "take the typed folder" },
  ])("should $rule of a new channel in a rename to $typed", async (rename) => {
    const editID = Task.getChannelNameID(rename.typed);
    const { form } = await renderInTaskForm(
      <Task.ChannelName
        channel={0}
        path={path.config.channel}
        namePath={path.config.name}
        id={editID}
      />,
      { values: { config: { name: "engine.ox.tank" } } },
    );
    act(() => Text.edit(editID));
    const el = await awaitTextEditing(editID);
    act(() => commitTextEdit(el, rename.typed));
    await waitFor(() =>
      expect(form.current?.get(path.config.name).value).toBe(rename.expected),
    );
  });

  it("should mark a refused name until the user types another", async () => {
    const editID = Task.getChannelNameID("refused");
    const { form } = await renderInTaskForm(
      <Task.ChannelName
        channel={0}
        path={path.config.channel}
        namePath={path.config.name}
        id={editID}
      />,
      { values: { config: { name: "" } } },
    );
    act(() =>
      form.current?.setStatus(path.config.name, {
        variant: "error",
        message: "enter a name",
      }),
    );
    expect(await hoverTip("New channel")).toBe(
      "Enter a nameRename the channel, then deploy the task.",
    );
    act(() => Text.edit(editID));
    const el = await awaitTextEditing(editID);
    act(() => commitTextEdit(el, "valve"));
    await waitFor(() =>
      expect(form.current?.get(path.config.name)).toMatchObject({
        value: "valve",
        status: { variant: "success" },
      }),
    );
  });

  it("should not mark a skipped channel as new", async () => {
    await renderInTaskForm(
      <Task.ChannelName
        channel={0}
        path={path.config.channel}
        namePath={path.config.name}
        icon={<span>lead</span>}
        skipped
      />,
      { values: { config: { name: "pressure_0" } } },
    );
    await waitFor(() => expect(screen.getByText("pressure_0")).toBeTruthy());
    expect(screen.getByText("lead")).toBeTruthy();
    expect(screen.queryByRole("img", { name: "New channel" })).toBeNull();
    expect(await hoverTip("pressure_0")).toBe(
      "Skipped channelDeploying the task does not create a disabled channel.",
    );
  });

  it("should say that deploying skips a disabled channel with no name", async () => {
    await renderInTaskForm(
      <Task.ChannelName
        channel={0}
        path={path.config.channel}
        namePath={path.config.name}
        skipped
      />,
      { values: { config: { name: "" } } },
    );
    expect(await hoverTip("New channel")).toBe(
      "Skipped channelDeploying the task does not create a disabled channel.",
    );
  });

  describe("with a live client", () => {
    const client = createTestClient();

    const createChannel = async () =>
      await client.channels.create({
        name: uniqueName("chan"),
        dataType: DataType.FLOAT32,
        virtual: true,
      });

    /** Creates a program that names the channel, so its rename opens the dialog. */
    const createProgram = async (name: string) =>
      await client.arcs.create({
        name: uniqueName("program"),
        type: "automation",
        source: {
          mode: "text",
          text: { raw: `func a() f64 {\n    return ${name}\n}` },
        },
      });

    it("should show the planned name while the form has none", async () => {
      const key = planChannelNames(client, [[path.config.channel, "tank_2"]]);
      const { form } = await renderInTaskFormWithClient(
        <Task.ChannelName
          channel={0}
          path={path.config.channel}
          namePath={path.config.name}
        />,
        { client, values: { key, config: { name: "" } } },
      );
      await screen.findByText("tank_2");
      act(() => form.current?.set(path.config.name, "tank"));
      await screen.findByText("tank");
    });

    it("should show the planned name of a channel that the form names nowhere", async () => {
      const key = planChannelNames(client, [[path.config.channel, "tank_raw"]]);
      await renderInTaskFormWithClient(
        <Task.ChannelName channel={0} path={path.config.channel} />,
        { client, values: { key } },
      );
      await screen.findByText("tank_raw");
      expect(screen.getByRole("img", { name: "New channel" })).toBeTruthy();
    });

    it("should resolve and display the name of a real channel", async () => {
      const ch = await createChannel();
      await renderInTaskFormWithClient(
        <Task.ChannelName channel={ch.key} path={path.channel} namePath={path.name} />,
        { client, values: { name: "" } },
      );
      await waitFor(() => expect(screen.getByText(ch.name)).toBeTruthy());
      expect(screen.queryByRole("img")).toBeNull();
    });

    it("should say which other task writes the channel of the task", async () => {
      const ch = await client.channels.create({
        name: uniqueName("chan"),
        dataType: DataType.FLOAT32,
      });
      const create = async (disabled: boolean) =>
        await client.tasks.create({
          name: uniqueName("task"),
          type: "labjack_read",
          config: {
            channels: [
              { key: "in", type: "analog", port: "AIN0", channel: ch.key, disabled },
            ],
          },
        });
      const [own, other] = [await create(false), await create(false)];
      // A task whose entry is off does not write the channel.
      await create(true);
      await renderInTaskFormWithClient(
        <Task.ChannelName channel={ch.key} path={path.channel} namePath={path.name} />,
        { client, values: { key: own.key, name: "" } },
      );
      await screen.findByRole("img", { name: "Another task writes this channel" });
      expect(await hoverTip(ch.name)).toBe(
        "Another task writes this channel" +
          `Deploying this task can take it from ${other.name}.`,
      );
      await client.tasks.delete(other.key);
      await waitFor(() => expect(screen.queryByRole("img")).toBeNull());
    });

    it("should not mark a command that another task writes", async () => {
      const [cmd, state] = [await createChannel(), await createChannel()];
      const own = await client.tasks.create({
        name: uniqueName("task"),
        type: "labjack_write",
        config: {
          channels: [
            {
              key: "out",
              type: "digital",
              port: "DIO0",
              cmdChannel: cmd.key,
              stateChannel: state.key,
            },
          ],
        },
      });
      await client.tasks.create({
        name: uniqueName("task"),
        type: "labjack_read",
        config: {
          channels: [cmd, state].map(({ key }, i) => ({
            key: `${i}`,
            type: "digital",
            port: `DIO${i}`,
            channel: key,
          })),
        },
      });
      await renderInTaskFormWithClient(
        <>
          <Task.ChannelName channel={state.key} path={path.channel} />
          <Task.ChannelName channel={cmd.key} path={path.channel} />
        </>,
        { client, values: { key: own.key, name: "" } },
      );
      const mark = await screen.findByRole("img", {
        name: "Another task writes this channel",
      });
      const name = screen.getByText(state.name);
      await screen.findByText(cmd.name);
      expect(mark.compareDocumentPosition(name)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
      expect(screen.getAllByRole("img")).toHaveLength(1);
    });

    // A key with no channel behind it settles only after the retrieve's not-found
    // grace period, so the name has to hold through both the wait and the failure.
    it("should mark a channel that is not found as missing", async () => {
      await renderInTaskFormWithClient(
        <Task.ChannelName
          channel={123456789}
          path={path.channel}
          namePath={path.name}
        />,
        { client, values: { name: "form_name" } },
      );
      expect(screen.getByText("form_name")).toBeTruthy();
      await waitFor(() => expect(isMissing()).toBe(true), { timeout: 15000 });
      expect(await hoverTip("form_name")).toBe(
        "Channel not foundIt may have been deleted. Deploying the task creates a new " +
          "channel with this name.",
      );
    }, 20000);

    it("should rename the channel on the Core when an edit is committed", async () => {
      const ch = await createChannel();
      const editID = Task.getChannelNameID("live_ch");
      await renderInTaskFormWithClient(
        <>
          <Task.ChannelName
            channel={ch.key}
            path={path.channel}
            namePath={path.name}
            id={editID}
          />
          <Modals.Stack />
        </>,
        { client, values: { name: "" } },
      );
      await waitFor(() => expect(screen.getByText(ch.name)).toBeTruthy());
      Text.edit(editID);
      const el = await awaitTextEditing(editID);
      const newName = uniqueName("renamed");
      act(() => commitTextEdit(el, newName));
      await waitFor(async () => {
        const renamed = await client.channels.retrieve(ch.key);
        expect(renamed.name).toBe(newName);
      });
    });

    it("should show the old name when the user cancels the rename", async () => {
      const ch = await createChannel();
      const program = await createProgram(ch.name);
      const editID = Task.getChannelNameID("live_ch");
      await renderInTaskFormWithClient(
        <Tree.Provider items={{}}>
          <Task.ChannelName
            channel={ch.key}
            path={path.channel}
            namePath={path.name}
            id={editID}
          />
          <Modals.Stack />
        </Tree.Provider>,
        { client, values: { name: "" } },
      );
      await waitFor(() => expect(screen.getByText(ch.name)).toBeTruthy());
      Text.edit(editID);
      const el = await awaitTextEditing(editID);
      const newName = uniqueName("renamed");
      act(() => commitTextEdit(el, newName));
      await screen.findByText(`Rename channel ${ch.name} to ${newName}`);
      await screen.findByText(program.name);
      expect(el.textContent).toBe(newName);
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(el.textContent).toBe(ch.name));
      expect((await client.channels.retrieve(ch.key)).name).toBe(ch.name);
    });

    const createDeleted = async () => {
      const ch = await createChannel();
      await client.channels.delete(ch.key);
      return ch;
    };

    it("should write a rename of a missing channel to the form", async () => {
      const deleted = await createDeleted();
      const editID = Task.getChannelNameID("missing");
      const { form } = await renderInTaskFormWithClient(
        <Task.ChannelName
          channel={deleted.key}
          path={path.channel}
          namePath={path.name}
          id={editID}
        />,
        { client, values: { name: "name_before" } },
      );
      await waitFor(() => expect(isMissing()).toBe(true));
      act(() => Text.edit(editID));
      const el = await awaitTextEditing(editID);
      act(() => commitTextEdit(el, "name_after"));
      await waitFor(() =>
        expect(form.current?.get(path.name).value).toBe("name_after"),
      );
    });

    it("should say that deploying skips a missing skipped channel", async () => {
      const deleted = await createDeleted();
      await renderInTaskFormWithClient(
        <Task.ChannelName
          channel={deleted.key}
          path={path.channel}
          namePath={path.name}
          skipped
        />,
        { client, values: { name: "form_name" } },
      );
      await waitFor(() => expect(isMissing()).toBe(true));
      expect(await hoverTip("form_name")).toBe(
        "Channel not foundIt may have been deleted. Deploying the task does not " +
          "create a disabled channel.",
      );
    });

    describe("recovering from a failed lookup", () => {
      // Reads its key from the form so a spec can change it under a mounted name.
      const FormBound = () => {
        const channel = Form.useFieldValue(path.channel);
        return (
          <Task.ChannelName
            channel={channel}
            path={path.channel}
            namePath={path.name}
          />
        );
      };

      it("should show the channel once the row's key changes to one that resolves", async () => {
        const deleted = await createChannel();
        await client.channels.delete(deleted.key);
        const live = await createChannel();
        const { form } = await renderInTaskFormWithClient(<FormBound />, {
          client,
          values: { name: "form_name", channel: deleted.key },
        });
        await waitFor(() => expect(isMissing()).toBe(true));
        act(() => form.current?.set(path.channel, live.key));
        await screen.findByText(live.name);
        expect(isMissing()).toBe(false);
      });

      it("should show the channel again after a delete that fails", async () => {
        const ch = await newStoredChannel(client);
        const writer = await client.openWriter({
          channels: [ch.key],
          start: TimeStamp.now(),
        });
        try {
          await renderInTaskFormWithClient(
            <Task.ChannelName
              channel={ch.key}
              path={path.channel}
              namePath={path.name}
            />,
            { client, values: { name: "" } },
          );
          await screen.findByText(ch.name);
          await expect(client.channels.delete(ch.key)).rejects.toThrow(
            "unclosed writers",
          );
          await waitFor(() => expect(isMissing()).toBe(false));
        } finally {
          await writer.close();
        }
      });
    });
  });
});
