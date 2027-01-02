// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, group, project, type task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Component } from "@synnaxlabs/lyra/component";
import { Form } from "@synnaxlabs/lyra/form";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Modals } from "@/platform/modals";
import { findLastEnabledButton } from "@/platform/modals/testutil";
import { Task } from "@/platform/task";
import {
  awaitTare,
  findChannelListNote,
  renderInTaskForm,
  renderInTaskFormWithClient,
} from "@/platform/task/testutil";
import { Tree } from "@/platform/tree";
import { openSubmenu } from "@/testutil";

const path = deep.path<{ config: { channels: Task.Channel[] } }>();

const ListItem = ({ itemKey, tareable, ...p }: Task.ChannelListItemProps) => (
  <Select.Item itemKey={itemKey} {...p}>
    item-{itemKey}
  </Select.Item>
);

const listItem = Component.renderProp(ListItem);

interface HarnessProps {
  selected?: string[];
  onSelect?: (keys: string[]) => void;
  onDuplicate?: (channels: Task.Channel[], keys: string[]) => void;
  tareable?: boolean;
  ports?: ReactNode;
  rowErrors?: Task.RowErrors<Task.Channel>;
}

const Harness = ({
  selected = [],
  onSelect = vi.fn(),
  onDuplicate,
  tareable,
  ports,
  rowErrors,
}: HarnessProps) => {
  const { data, remove } = Form.useFieldList(path.config.channels);
  return (
    <Task.ChannelList<Task.Channel>
      data={data}
      remove={remove}
      path={path.config.channels}
      header={<div>My Header</div>}
      emptyContent={<div>Nothing here</div>}
      listItem={listItem}
      selected={selected}
      onSelect={onSelect}
      onDuplicate={onDuplicate}
      tareable={tareable}
      ports={ports}
      rowErrors={rowErrors}
    />
  );
};
Harness.displayName = "ChannelListHarness";

const CHANNEL_A: Task.Channel = { key: "a", disabled: false };
const CHANNEL_B: Task.Channel = { key: "b", disabled: true };

const twoChannels = { config: { channels: [CHANNEL_A, CHANNEL_B] } };

const PORTS: Task.Port.Group[] = [
  {
    key: "ports",
    columns: 2,
    cells: [
      {
        key: "0",
        name: "ai0",
        labels: ["0"],
        row: 1,
        column: 1,
        state: "used",
        channel: "a",
        channels: ["a"],
        tooltip: "ai0: a",
      },
      {
        key: "1",
        name: "ai1",
        labels: ["1"],
        row: 1,
        column: 2,
        state: "free",
        channels: [],
        tooltip: "ai1 is free",
      },
    ],
  },
];

const portGrid = <Task.Port.Grid label="Ports" groups={PORTS} onClick={vi.fn()} />;

describe("ChannelList", () => {
  it("should render the empty content when there are no channels", async () => {
    await renderInTaskForm(<Harness />, { values: { config: { channels: [] } } });
    await waitFor(() => expect(screen.getByText("Nothing here")).toBeTruthy());
  });

  it.each(["error", "warning"] as const)(
    "should show a list %s in a note under the channels",
    async (variant) => {
      const { form } = await renderInTaskForm(<Harness />, { values: twoChannels });
      act(() =>
        form.current?.setStatus(path.config.channels, {
          key: "config.channels",
          variant,
          message: "List problem",
        }),
      );
      const note = await findChannelListNote("List problem");
      expect(note.variant).toBe(variant);
      const last = screen.getAllByRole("option").at(-1);
      assertDefined(last, "no channel option");
      expect(
        last.compareDocumentPosition(note.note) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    },
  );

  it("should show the first error of the rows under the channels", async () => {
    const { form } = await renderInTaskForm(
      <Harness
        rowErrors={{ rowName: ({ key }) => `ai_${key}`, fields: { disabled: "" } }}
      />,
      { values: twoChannels },
    );
    const last = (await screen.findAllByRole("option")).at(-1);
    assertDefined(last, "no channel option");
    act(() =>
      form.current?.setStatus(path.config.channels.b.disabled, {
        variant: "error",
        message: "Port taken",
      }),
    );
    const line = await screen.findByText("ai_b: Port taken");
    expect(
      last.compareDocumentPosition(line) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("should select the clicked channel", async () => {
    const onSelect = vi.fn();
    await renderInTaskForm(<Harness onSelect={onSelect} />, { values: twoChannels });
    fireEvent.click(await screen.findByText("item-a"));
    await waitFor(() => expect(onSelect).toHaveBeenCalledWith(["a"]));
  });

  describe("context menu", () => {
    it("should disable a channel through the menu", async () => {
      const { form } = await renderInTaskForm(<Harness />, { values: twoChannels });
      fireEvent.contextMenu(await screen.findByText("item-a"));
      fireEvent.click(await screen.findByText("Disable"));
      await waitFor(() =>
        expect(form.current?.get(path.config.channels.a.disabled).value).toBe(true),
      );
    });

    it("should enable a channel through the menu", async () => {
      const { form } = await renderInTaskForm(<Harness />, { values: twoChannels });
      fireEvent.contextMenu(await screen.findByText("item-b"));
      fireEvent.click(await screen.findByText("Enable"));
      await waitFor(() =>
        expect(form.current?.get(path.config.channels.b.disabled).value).toBe(false),
      );
    });

    it("should remove the channel from the form and reselect the remainder", async () => {
      const onSelect = vi.fn();
      const { form } = await renderInTaskForm(<Harness onSelect={onSelect} />, {
        values: twoChannels,
      });
      fireEvent.contextMenu(await screen.findByText("item-a"));
      fireEvent.click(await screen.findByText("Remove"));
      await waitFor(() =>
        expect(form.current?.get(path.config.channels).value).toEqual([CHANNEL_B]),
      );
      expect(onSelect).toHaveBeenCalledWith(["b"]);
    });

    it("should pass all channels and the selected keys to onDuplicate", async () => {
      const onDuplicate = vi.fn();
      await renderInTaskForm(<Harness onDuplicate={onDuplicate} />, {
        values: twoChannels,
      });
      fireEvent.contextMenu(await screen.findByText("item-a"));
      fireEvent.click(await screen.findByText("Duplicate"));
      await waitFor(() =>
        expect(onDuplicate).toHaveBeenCalledWith([CHANNEL_A, CHANNEL_B], ["a"]),
      );
    });

    it("should hide the edit actions in preview", async () => {
      const onDuplicate = vi.fn();
      await renderInTaskForm(<Harness onDuplicate={onDuplicate} />, {
        values: twoChannels,
        mode: "preview",
      });
      fireEvent.contextMenu(await screen.findByText("item-a"));
      await waitFor(() => expect(screen.getByText("Reload Console")).toBeTruthy());
      expect(screen.queryByText("Remove")).toBeNull();
      expect(screen.queryByText("Duplicate")).toBeNull();
      expect(screen.queryByText("Disable")).toBeNull();
      expect(screen.queryByText("Enable")).toBeNull();
    });

    it("should act on the channel on a used port of the ports view", async () => {
      const { form } = await renderInTaskForm(<Harness ports={portGrid} />, {
        values: twoChannels,
      });
      fireEvent.contextMenu(await screen.findByRole("button", { name: "ai0" }));
      fireEvent.click(await screen.findByText("Remove"));
      await waitFor(() =>
        expect(form.current?.get(path.config.channels).value).toEqual([CHANNEL_B]),
      );
    });

    it("should offer no channel actions on a free port of a grid with no menu", async () => {
      await renderInTaskForm(<Harness ports={portGrid} />, { values: twoChannels });
      fireEvent.contextMenu(await screen.findByRole("button", { name: "ai1" }));
      await waitFor(() => expect(screen.getByText("Reload Console")).toBeTruthy());
      expect(screen.queryByText("Remove")).toBeNull();
    });
  });

  describe("Move to folder", () => {
    const client = createTestClient();

    const schema = z.looseObject({ project: project.keyZ.optional() });

    interface Input extends Task.Channel {
      channel: channel.Key;
      name: string;
    }

    const inputsPath = deep.path<{ config: { channels: Input[] } }>();

    const newInput = (key: string, name: string): Input => ({
      key,
      disabled: false,
      channel: 0,
      name,
    });

    const createHome = async (): Promise<project.Key> =>
      (await client.projects.create({ name: uniqueName("home") })).key;

    const createChannel = async (home: project.Key): Promise<channel.Channel> =>
      await client.channels.create({
        name: uniqueName("line"),
        project: home,
        dataType: DataType.FLOAT32,
        virtual: true,
      });

    const setup = async (inputs: Task.Channel[], home?: project.Key) => {
      home ??= await createHome();
      const engine = await client.groups.create({
        name: uniqueName("engine"),
        scope: "channel",
        parent: project.resourceID(home),
      });
      const ox = await client.groups.create({
        name: uniqueName("ox"),
        scope: "channel",
        parent: group.resourceID(engine.key),
      });
      const { form } = await renderInTaskFormWithClient(
        <Tree.Provider items={{}}>
          <Harness selected={inputs.map(({ key }) => key)} />
          <Modals.Stack />
        </Tree.Provider>,
        {
          client,
          values: { project: home, config: { channels: inputs } },
          schema,
        },
      );
      const names = () =>
        form.current?.get(inputsPath.config.channels).value.map(({ name }) => name);
      return { ox, inOx: `${engine.name}.${ox.name}`, names, form };
    };

    const findFolder = async (item: string, folder: string): Promise<HTMLElement> => {
      fireEvent.contextMenu(await screen.findByText(item));
      const folders = await openSubmenu("Move to folder");
      fireEvent.change(within(folders).getByPlaceholderText("Search folders..."), {
        target: { value: folder },
      });
      return await within(folders).findByText(folder);
    };

    const pickFolder = async (item: string, folder: string): Promise<void> => {
      fireEvent.click(await findFolder(item, folder));
    };

    it("should put the names of new channels in the picked folder", async () => {
      const { ox, inOx, names } = await setup([
        newInput("a", "tank"),
        newInput("b", "valves.line"),
        newInput("c", ""),
      ]);
      await pickFolder("item-a", ox.name);
      await waitFor(() =>
        expect(names()).toEqual([`${inOx}.tank`, `${inOx}.line`, `${inOx}.`]),
      );
    });

    it("should change every name in one edit", async () => {
      const { ox, inOx, names, form } = await setup([
        newInput("a", "tank"),
        newInput("b", "line"),
      ]);
      const handleEdit = vi.fn();
      form.current?.bind(handleEdit);
      await pickFolder("item-a", ox.name);
      await waitFor(() => expect(names()).toEqual([`${inOx}.tank`, `${inOx}.line`]));
      expect(handleEdit).toHaveBeenCalledOnce();
    });

    it("should put the command and the state of an output in the folder", async () => {
      const output = {
        key: "a",
        disabled: false,
        cmdChannel: 0,
        cmdChannelName: "valve_cmd",
        stateChannel: 0,
        stateChannelName: "valves.valve_state",
      };
      const { ox, inOx, form } = await setup([output]);
      await pickFolder("item-a", ox.name);
      await waitFor(() =>
        expect(form.current?.get(path.config.channels).value).toEqual([
          {
            ...output,
            cmdChannelName: `${inOx}.valve_cmd`,
            stateChannelName: `${inOx}.valve_state`,
          },
        ]),
      );
    });

    it.each([
      { rule: "disable", inputs: "a new channel", hasNew: true },
      { rule: "offer", inputs: "channels that exist", hasNew: false },
    ])("should $rule another project's folder for $inputs", async (moved) => {
      const [home, other] = await Promise.all([createHome(), createHome()]);
      const foreign = await client.groups.create({
        name: uniqueName("foreign"),
        scope: "channel",
        parent: project.resourceID(other),
      });
      const existing = await createChannel(home);
      await setup(
        [
          { ...newInput("a", ""), channel: existing.key },
          ...(moved.hasNew ? [newInput("b", "tank")] : []),
        ],
        home,
      );
      const folder = await findFolder("item-a", foreign.name);
      await waitFor(() =>
        expect(folder.closest("[aria-disabled=true]") != null).toBe(moved.hasNew),
      );
    });

    it("should take the names of new channels out of their folder", async () => {
      const { names } = await setup([newInput("a", "valves.tank")]);
      fireEvent.contextMenu(await screen.findByText("item-a"));
      const folders = await openSubmenu("Move to folder");
      fireEvent.click(await within(folders).findByText("No folder"));
      await waitFor(() => expect(names()).toEqual(["tank"]));
    });

    it("should move a channel that exists together with a new one", async () => {
      const home = await createHome();
      const existing = await createChannel(home);
      const { ox, inOx, names } = await setup(
        [newInput("a", "tank"), { ...newInput("b", ""), channel: existing.key }],
        home,
      );
      await pickFolder("item-a", ox.name);
      await waitFor(() => expect(names()).toEqual([`${inOx}.tank`, ""]));
      await waitFor(async () => {
        const { group: moved } = await client.channels.retrieve(existing.key);
        expect(moved).toBe(ox.key);
      });
    });

    it.each([
      { answer: "Cancel", isMoved: false },
      { answer: "Move", isMoved: true },
    ])("should settle both channels on $answer", async ({ answer, isMoved }) => {
      const home = await createHome();
      const existing = await createChannel(home);
      // The text of the calculation names the channel, so the move asks first.
      await client.calculations.create({
        name: uniqueName("calc"),
        expression: `return ${existing.name} * 2`,
        project: home,
      });
      const { ox, inOx, names } = await setup(
        [newInput("a", "tank"), { ...newInput("b", ""), channel: existing.key }],
        home,
      );
      await pickFolder("item-a", ox.name);
      await screen.findByText(`Move channel ${existing.name} to ${inOx}`);
      expect(names()).toEqual(["tank", ""]);
      fireEvent.click(await findLastEnabledButton(answer));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await waitFor(() =>
        expect(names()).toEqual([isMoved ? `${inOx}.tank` : "tank", ""]),
      );
      const { group: moved } = await client.channels.retrieve(existing.key);
      expect(moved).toBe(isMoved ? ox.key : undefined);
    });

    it("should not show for inputs that hold no channel", async () => {
      await renderInTaskForm(<Harness />, { values: twoChannels });
      fireEvent.contextMenu(await screen.findByText("item-a"));
      await screen.findByText("Disable");
      expect(screen.queryByText("Move to folder")).toBeNull();
    });
  });

  describe("tare", () => {
    const client = createTestClient();

    const createChannel = async (dataType: string) =>
      (
        await client.channels.create({
          name: uniqueName("tare"),
          dataType,
          virtual: true,
        })
      ).key;

    const renderTareable = async (
      taskKey: task.Key,
      channels: (Task.Channel & { channel: number })[],
      mode?: "preview",
    ) =>
      await renderInTaskFormWithClient(
        <Harness tareable selected={channels.map(({ key }) => key)} />,
        {
          client,
          mode,
          values: {
            key: taskKey,
            status: { details: { running: true } },
            config: { channels },
          },
        },
      );

    it("should tare the enabled float channels of the selection", async () => {
      const [float, disabledFloat, integer] = await Promise.all([
        createChannel("float32"),
        createChannel("float64"),
        createChannel("uint8"),
      ]);
      const rack = await client.racks.create({ name: uniqueName("rack") });
      const tsk = await rack.createTask({
        name: uniqueName("tsk"),
        type: "opc_read",
        config: {},
      });
      const args = await awaitTare(client, tsk.key, async () => {
        await renderTareable(tsk.key, [
          { key: "a", disabled: false, channel: float },
          { key: "b", disabled: true, channel: disabledFloat },
          { key: "c", disabled: false, channel: integer },
        ]);
        fireEvent.contextMenu(await screen.findByText("item-a"));
        fireEvent.click(await screen.findByText("Tare"));
      });
      expect(args).toEqual({ keys: [float] });
    });

    it("should keep Tare in preview", async () => {
      const float = await createChannel("float32");
      await renderTareable(
        "task-1",
        [{ key: "a", disabled: false, channel: float }],
        "preview",
      );
      fireEvent.contextMenu(await screen.findByText("item-a"));
      expect(await screen.findByText("Tare")).toBeTruthy();
    });

    it("should withdraw Tare when the task stops", async () => {
      const float = await createChannel("float32");
      const { form } = await renderTareable("task-1", [
        { key: "a", disabled: false, channel: float },
      ]);
      fireEvent.contextMenu(await screen.findByText("item-a"));
      expect(await screen.findByText("Tare")).toBeTruthy();
      const running = deep.path<{ status: { details: { running: boolean } } }>().status
        .details.running;
      act(() => form.current?.set(running, false));
      await waitFor(() => expect(screen.queryByText("Tare")).toBeNull());
    });
  });
});
