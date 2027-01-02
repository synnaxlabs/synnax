// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, project, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Component } from "@synnaxlabs/lyra/component";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Task } from "@/platform/task";
import { renderInTaskForm, renderInTaskFormWithClient } from "@/platform/task/testutil";
import { getIconButton } from "@/testutil";

const path = deep.path<{
  config: { channels: Task.Channel[]; endpoints: Task.Channel[] };
}>();

interface Named extends Task.Channel {
  name: string;
}

const ListItem = ({ itemKey, ...p }: Task.ChannelListItemProps) => (
  <Select.Item itemKey={itemKey} {...p}>
    item-{itemKey}
  </Select.Item>
);

const listItem = Component.renderProp(ListItem);

const Details = ({ path }: Task.Views.DetailsProps<Task.Channel>) => (
  <span>details-for-{String(path)}</span>
);

const details = Component.renderProp(Details);

// Picks channel b, and names the channels it shows as selected.
const Ports = ({ selected, onSelect }: Task.Views.PortsProps<Task.Channel>) => (
  <button type="button" onClick={() => onSelect(["b"])}>
    ports-{selected.join(",")}
  </button>
);

const ports = Component.renderProp(Ports);

const renderListAndDetails = (
  channels: Task.Channel[],
  createChannel: Task.Views.CreateChannel<Task.Channel> = () => null,
  portsView?: typeof ports,
) =>
  renderInTaskForm(
    <Task.Views.ListAndDetails<Task.Channel>
      path={path.config.channels}
      createChannel={createChannel}
      listItem={listItem}
      details={details}
      rowName={({ key }) => key}
      ports={portsView}
    />,
    { values: { config: { channels } } },
  );

describe("layouts.ListAndDetails", () => {
  it("should show an empty state and a disabled details panel when there are no channels", async () => {
    const { container } = await renderListAndDetails([]);
    await waitFor(() => expect(screen.getByText("No channels in task")).toBeTruthy());
    expect(screen.queryByText(/details-for-/)).toBeNull();
    const copyButton = getIconButton(container, "json");
    expect(copyButton.className).toContain("lyra--disabled");
  });

  it("should open with the first channel's details shown", async () => {
    await renderListAndDetails([
      { key: "a", disabled: false },
      { key: "b", disabled: false },
    ]);
    await waitFor(() =>
      expect(screen.getByText("details-for-config.channels.a")).toBeTruthy(),
    );
  });

  it("should switch the details panel to the channel that is selected", async () => {
    await renderListAndDetails([
      { key: "a", disabled: false },
      { key: "b", disabled: false },
    ]);
    fireEvent.click(await screen.findByText("item-a"));
    await waitFor(() =>
      expect(screen.getByText("details-for-config.channels.a")).toBeTruthy(),
    );
    fireEvent.click(screen.getByText("item-b"));
    await waitFor(() =>
      expect(screen.getByText("details-for-config.channels.b")).toBeTruthy(),
    );
    expect(screen.queryByText("details-for-config.channels.a")).toBeNull();
  });

  describe("line under the list", () => {
    const { channels } = deep.path<{ config: { channels: Named[] } }>().config;

    const renderFailed = async (...keys: string[]) => {
      const { form } = await renderListAndDetails(
        ["a", "b", "c"].map((key) => ({ key, disabled: false })),
      );
      await screen.findByText("details-for-config.channels.a");
      act(() =>
        keys.forEach((key) =>
          form.current?.setStatus(channels[key].name, {
            variant: "error",
            message: "Taken",
          }),
        ),
      );
    };

    const findLine = (text: string) => screen.findByText(text, { ignore: "[hidden]" });
    const queryLine = (text: RegExp) =>
      screen.queryByText(text, { ignore: "[hidden]" });

    it("should stay empty when only the selected channel has an error", async () => {
      await renderFailed("a");
      await screen.findByText("Taken", { selector: "[hidden]", ignore: false });
      expect(queryLine(/Taken/)).toBeNull();
    });

    it("should name and count only the channels that are not selected", async () => {
      await renderFailed("a", "b", "c");
      await findLine("b name: Taken");
      expect(screen.getByText("(1 more error)")).toBeTruthy();
    });

    it("should follow the selection", async () => {
      await renderFailed("a", "b");
      await findLine("b name: Taken");
      fireEvent.click(screen.getByText("item-b"));
      await findLine("a name: Taken");
      expect(queryLine(/^b name/)).toBeNull();
      expect(queryLine(/more error/)).toBeNull();
      fireEvent.click(screen.getByText("item-c"));
      await findLine("(1 more error)");
      expect(queryLine(/^a name/)).not.toBeNull();
    });
  });

  it("should read the channels at the path it gets", async () => {
    await renderInTaskForm(
      <Task.Views.ListAndDetails<Task.Channel>
        path={path.config.endpoints}
        createChannel={() => null}
        listItem={listItem}
        details={details}
        rowName={({ key }) => key}
      />,
      { values: { config: { endpoints: [{ key: "a", disabled: false }] } } },
    );
    await waitFor(() =>
      expect(screen.getByText("details-for-config.endpoints.a")).toBeTruthy(),
    );
  });

  it("should hand the channel path to the ports view", async () => {
    const PathPorts = ({ path }: Task.Views.PortsProps<Task.Channel>) => (
      <span>ports-at-{String(path)}</span>
    );
    await renderListAndDetails(
      [{ key: "a", disabled: false }],
      undefined,
      Component.renderProp(PathPorts),
    );
    fireEvent.click(await screen.findByText("Ports"));
    expect(await screen.findByText("ports-at-config.channels")).toBeTruthy();
  });

  it("should offer no view switch without a ports view", async () => {
    await renderListAndDetails([{ key: "a", disabled: false }]);
    await screen.findByText("item-a");
    expect(screen.queryByText("Ports")).toBeNull();
  });

  it("should show the ports view in place of the list and select what it picks", async () => {
    await renderListAndDetails(
      [
        { key: "a", disabled: false },
        { key: "b", disabled: false },
      ],
      undefined,
      ports,
    );
    await screen.findByText("item-a");
    fireEvent.click(screen.getByText("Ports"));
    fireEvent.click(await screen.findByText("ports-a"));
    await waitFor(() =>
      expect(screen.getByText("details-for-config.channels.b")).toBeTruthy(),
    );
    expect(screen.getByText("ports-b")).toBeTruthy();
    expect(screen.queryByText("item-a")).toBeNull();
    fireEvent.click(screen.getByText("List"));
    await screen.findByText("item-a");
  });

  it("should create a channel with the selected key as the copy source when Add is pressed", async () => {
    const createChannel = vi.fn(
      (_channels: Task.Channel[], copyFrom?: string): Task.Channel => ({
        key: `new_${copyFrom ?? "none"}`,
        disabled: false,
      }),
    );
    const { container, form } = await renderListAndDetails(
      [{ key: "a", disabled: false }],
      createChannel,
    );
    fireEvent.click(await screen.findByText("item-a"));
    fireEvent.click(getIconButton(container, "add"));
    await waitFor(() => expect(createChannel).toHaveBeenCalled());
    expect(createChannel.mock.calls[0][1]).toBe("a");
    await waitFor(() =>
      expect(form.current?.get(path.config.channels).value).toHaveLength(2),
    );
    expect(screen.getByText("item-new_a")).toBeTruthy();
  });

  it("should add and select a channel from the empty details panel", async () => {
    const createChannel = (): Task.Channel => ({ key: "new", disabled: false });
    const { form } = await renderListAndDetails([], createChannel);
    const empty = await screen.findByText("No channel selected");
    fireEvent.click(within(empty).getByText("Add channel"));
    await waitFor(() =>
      expect(screen.getByText("details-for-config.channels.new")).toBeTruthy(),
    );
    expect(form.current?.get(path.config.channels).value).toHaveLength(1);
  });

  it("should duplicate the selected channels through the context menu and select the copies", async () => {
    let counter = 0;
    const createChannel = (
      _channels: Task.Channel[],
      copyFrom?: string,
    ): Task.Channel => ({
      key: `dup_${copyFrom}_${counter++}`,
      disabled: false,
    });
    const { form } = await renderListAndDetails(
      [{ key: "a", disabled: false }],
      createChannel,
    );
    fireEvent.contextMenu(await screen.findByText("item-a"));
    fireEvent.click(await screen.findByText("Duplicate"));
    await waitFor(() =>
      expect(form.current?.get(path.config.channels).value).toHaveLength(2),
    );
    expect(screen.getByText("item-dup_a_0")).toBeTruthy();
    await screen.findByText("details-for-config.channels.dup_a_0");
  });

  describe("folder of a new channel", () => {
    interface Input extends Task.Channel {
      channel: channel.Key;
      name: string;
    }

    interface Output extends Task.Channel {
      cmdChannel: channel.Key;
      cmdChannelName: string;
      stateChannel: channel.Key;
      stateChannelName: string;
    }

    const inputsPath = deep.path<{ config: { channels: Input[] } }>();

    const client = createTestClient();

    const input = (key: string, name: string, channel: channel.Key = 0): Input => ({
      key,
      disabled: false,
      channel,
      name,
    });

    const renderInputs = async (inputs: Input[], as: Synnax = client) => {
      const { container, form } = await renderInTaskFormWithClient(
        <Task.Views.ListAndDetails<Task.Channel>
          path={path.config.channels}
          createChannel={() => input("new", "")}
          listItem={listItem}
          details={details}
          rowName={({ key }) => key}
        />,
        { client: as, values: { config: { channels: inputs } } },
      );
      const awaitName = async (name: string): Promise<void> =>
        await waitFor(() =>
          expect(
            form.current
              ?.get(inputsPath.config.channels)
              .value.find(({ key }) => key === "new")?.name,
          ).toBe(name),
        );
      return { container, awaitName };
    };

    const inputs = [input("a", "engine.ox.tank"), input("b", "valves.main")];

    it("should be the folder of the selected channel for an added one", async () => {
      const { container, awaitName } = await renderInputs(inputs);
      fireEvent.click(await screen.findByText("item-a"));
      fireEvent.click(getIconButton(container, "add"));
      await awaitName("engine.ox.");
    });

    it("should go to the command and the state of an added output", async () => {
      const createOutput = (key: string, cmd: string, state: string): Output => ({
        key,
        disabled: false,
        cmdChannel: 0,
        cmdChannelName: cmd,
        stateChannel: 0,
        stateChannelName: state,
      });
      const first = createOutput("a", "engine.valve_cmd", "engine.valve_state");
      const { container, form } = await renderInTaskFormWithClient(
        <Task.Views.ListAndDetails<Task.Channel>
          path={path.config.channels}
          createChannel={() => createOutput("new", "", "")}
          listItem={listItem}
          details={details}
          rowName={({ key }) => key}
        />,
        { client, values: { config: { channels: [first] } } },
      );
      fireEvent.click(await screen.findByText("item-a"));
      fireEvent.click(getIconButton(container, "add"));
      await waitFor(() =>
        expect(form.current?.get(path.config.channels).value).toEqual([
          first,
          createOutput("new", "engine.", "engine."),
        ]),
      );
    });

    it("should be the folder of the copied channel for a duplicate", async () => {
      const { awaitName } = await renderInputs(inputs);
      fireEvent.contextMenu(await screen.findByText("item-b"));
      fireEvent.click(await screen.findByText("Duplicate"));
      await awaitName("valves.");
    });

    it("should be the folder that a selected channel of the Core is in", async () => {
      const folder = await client.groups.create({
        name: uniqueName("folder"),
        scope: "channel",
      });
      const existing = await client.channels.create({
        name: uniqueName("tank"),
        dataType: DataType.FLOAT32,
        virtual: true,
        group: folder.key,
      });
      // A client that did not see the folder change holds only what the form reads. The
      // line of an input reads the channel alone.
      const later = createTestClient();
      await later.channels.retrieve(existing.key);
      const { container, awaitName } = await renderInputs(
        [input("a", "", existing.key)],
        later,
      );
      await waitFor(() =>
        expect(later.groups.getCachedPath(folder.key)).toEqual([folder.name]),
      );
      fireEvent.click(await screen.findByText("item-a"));
      fireEvent.click(getIconButton(container, "add"));
      await awaitName(`${folder.name}.`);
    });

    it("should be none next to a channel in a folder of another project", async () => {
      const other = await client.projects.create({ name: uniqueName("other") });
      const folder = await client.groups.create({
        name: uniqueName("folder"),
        scope: "channel",
        parent: project.resourceID(other.key),
      });
      const foreign = await client.channels.create({
        name: uniqueName("tank"),
        dataType: DataType.FLOAT32,
        virtual: true,
        group: folder.key,
      });
      await client.groups.retrieve({ ancestorsOf: [folder.key] });
      const { container, awaitName } = await renderInputs([
        input("a", "", foreign.key),
      ]);
      fireEvent.click(await screen.findByText("item-a"));
      fireEvent.click(getIconButton(container, "add"));
      await awaitName("");
    });

    it("should be none next to a channel that is in no folder", async () => {
      const { container, awaitName } = await renderInputs([input("a", "tank")]);
      fireEvent.click(await screen.findByText("item-a"));
      fireEvent.click(getIconButton(container, "add"));
      await awaitName("");
    });
  });

  it("should remove a channel through the context menu and clear the details panel", async () => {
    const { form } = await renderListAndDetails([{ key: "a", disabled: false }]);
    fireEvent.click(await screen.findByText("item-a"));
    await waitFor(() =>
      expect(screen.getByText("details-for-config.channels.a")).toBeTruthy(),
    );
    fireEvent.contextMenu(screen.getByText("item-a"));
    fireEvent.click(await screen.findByText("Remove"));
    await waitFor(() =>
      expect(form.current?.get(path.config.channels).value).toHaveLength(0),
    );
    await waitFor(() => expect(screen.queryByText(/details-for-/)).toBeNull());
  });
});
