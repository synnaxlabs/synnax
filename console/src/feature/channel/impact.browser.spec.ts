// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  DataType,
  impact,
  NotFoundError,
  task as taskClient,
  udp,
} from "@synnaxlabs/client";
import {
  createEmptyRole,
  createTestClient,
  createTestClientAs,
  createTestClientWithPolicy,
  createTestUser,
  failRequests,
} from "@synnaxlabs/client/testutil";
import { HTTPStatusError, RequestTooLarge } from "@synnaxlabs/freighter";
import { TimeStamp } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";
import * as z from "zod";

import { Channel } from "@/feature/channel";
import {
  boxOf,
  createReadTask,
  createSocket,
  createVirtualChannel,
  entryEndOf,
  expectGone,
  findChoiceOf,
  hostChannels,
  openDelete,
  pickChoice,
  waitForDelete,
} from "@/feature/channel/testutil";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { findLastButton, isModalDrawn } from "@/platform/modals/testutil";
import { UncappedFeed } from "@/platform/notifications/testutil";
import {
  createResource,
  HOST_ID,
  openTreeRowContextMenu,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

const client = createTestClient();

const CHANGED = "These records changed. Check them again.";
const UPDATE_FAILED = "Failed to update the records";
const STOPS = "A running task stops first.";
const STAYS_STOPPED = "A running task stops and stays stopped.";
const BLOCKS = "Blocks the delete";
const REMOVE = "Remove from task";
const DELETE_TASK = "Delete task";
const REMOVED =
  "Removed each entry that used a deleted channel. Start the task to use the change.";

/** Reads the channel of each entry of a Modbus read task config. */
const configZ = z.object({ channels: z.object({ channel: z.number() }).array() });

const createIndex = async (): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("index"),
    dataType: DataType.TIMESTAMP,
    isIndex: true,
  });

const createData = async (index: channel.Channel): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("data"),
    dataType: DataType.UINT8,
    index: index.key,
  });

const deleteEnabled = (): boolean =>
  findLastButton("Delete").getAttribute("aria-disabled") == null;

/** Returns the text of the dialog's footer status. */
const footer = (): string =>
  within(screen.getByRole("dialog")).getByRole("status").textContent;

/** Waits until the plan in flight lands or fails. */
const settle = async () =>
  await waitFor(() =>
    expect(deleteEnabled() || footer().includes(UPDATE_FAILED)).toBe(true),
  );

const pickOf = (name: string): HTMLElement =>
  screen.getByRole("checkbox", { name: `${name} Delete too` });

const findPickOf = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("checkbox", { name: `${name} Delete too` });

const taskDeleted = async (key: string): Promise<boolean> =>
  await client.tasks.retrieve({ key }).then(
    () => false,
    (e: unknown) => NotFoundError.matches(e),
  );

describe("impact dialog", () => {
  describe("records", () => {
    it("lists a status that the channel owns under Deleted with it", async () => {
      const ch = await createVirtualChannel(client);
      const name = uniqueName("alarm");
      await client.statuses.set({
        key: uniqueName("status"),
        name,
        variant: "warning",
        message: "Near its limit",
        time: TimeStamp.now(),
        owner: channel.resourceID(ch.key),
      });
      await openDelete(client, [ch]);
      const group = await screen.findByRole("region", { name: "Deleted with it" });
      await within(group).findByText(name);
    });

    it("lists the calculation of a deleted output by the output's name", async () => {
      const output = await createTestCalculatedChannel(client);
      await openDelete(client, [output]);
      const group = await screen.findByRole("region", { name: "Deleted with it" });
      await within(group).findByText(output.name);
      await waitForDelete();
    });

    it("notes a program whose bare name followed the channel into a folder", async () => {
      // Arc cannot read a path with a space, so the move keeps the bare name.
      const folder = await client.groups.create({
        scope: "channel",
        name: `rig ${uniqueName("folder")}`,
      });
      const ch = await createVirtualChannel(client);
      const program = await client.arcs.create({
        name: uniqueName("program"),
        type: "automation",
        source: {
          mode: "text",
          text: { raw: `func a() f32 {\n    return ${ch.name}\n}` },
        },
      });
      await expect
        .poll(async () => (await client.arcs.retrieve(program.key)).reads)
        .toEqual([ch.key]);
      const move = impact.moveChannels([ch.key], folder.key);
      const { token } = await client.impact.plan(move);
      await client.impact.apply(move, { token });
      await openDelete(client, [ch]);
      const kept = await screen.findByRole("region", {
        name: "Text that still names it",
      });
      await within(kept).findByText(program.name);
      expect(within(kept).getByText("Bare name")).toBeTruthy();
    });

    it("counts a table that keeps a link to the channel", async () => {
      const ch = await createVirtualChannel(client);
      const proj = await client.projects.create({ name: uniqueName("proj") });
      await client.tables.create({
        project: proj.key,
        name: uniqueName("table"),
        columns: [{ key: "a" }],
        rows: [
          {
            key: "r",
            cells: [{ key: "a", config: { variant: "value", channel: ch.key } }],
          },
        ],
      });
      await openDelete(client, [ch]);
      await screen.findByText(
        "1 more record keeps a link and shows the channel as deleted.",
      );
      expect(
        screen.getByText(
          "Deletes the channel and its data. This action cannot be undone.",
        ),
      ).toBeTruthy();
    });

    it("names the count of channels in a delete of two", async () => {
      const a = await createVirtualChannel(client);
      const b = await createVirtualChannel(client);
      await openDelete(client, [a, b]);
      await screen.findByText("Delete 2 channels");
      await screen.findByText(
        "Deletes the channels and their data. Nothing else uses them. " +
          "This action cannot be undone.",
      );
      await waitForDelete();
      fireEvent.click(findLastButton("Delete"));
      await expectGone(async () => await client.channels.retrieve(a.key));
      await expectGone(async () => await client.channels.retrieve(b.key));
    });

    it("names the groups and blockers of a delete of two channels", async () => {
      const a = await createVirtualChannel(client);
      const b = await createVirtualChannel(client);
      const proj = await client.projects.create({ name: uniqueName("proj") });
      for (const ch of [a, b]) {
        await createReadTask(client, [ch.key]);
        await client.tables.create({
          project: proj.key,
          name: uniqueName("table"),
          columns: [{ key: "a" }],
          rows: [
            {
              key: "r",
              cells: [{ key: "a", config: { variant: "value", channel: ch.key } }],
            },
          ],
        });
      }
      await createSocket(client, [a.key, b.key]);
      await client.statuses.set({
        key: uniqueName("status"),
        name: uniqueName("alarm"),
        variant: "warning",
        message: "Near its limit",
        time: TimeStamp.now(),
        owner: channel.resourceID(a.key),
      });
      await openDelete(client, [a, b]);
      await screen.findByRole("region", { name: "Deleted with them" });
      screen.getByRole("region", { name: "Loses a channel" });
      screen.getByText("2 more records keep a link and show a channel as deleted.");
      await waitForDelete();
      fireEvent.click(findLastButton("Delete"));
      await screen.findByText("2 records block the delete");
      screen.getByText(
        'Select "Remove from task" or "Delete task" on each one, or cancel.',
      );
    });

    it("starts every group but the first closed past 100 records", async () => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      const rack = await client.racks.create({ name: uniqueName("rack") });
      const sockets = await client.udp.sockets.create(
        Array.from({ length: 101 }, (_, i) => ({
          rack: rack.key,
          name: `${uniqueName("socket")}-${i}`,
          local: { port: 5020 },
          reads: { "entry#message": { channels: { "/lat": ch.key } } },
        })),
      );
      await openDelete(client, [ch]);
      const blocks = await screen.findByRole("region", { name: "Blocks the delete" });
      await within(blocks).findByText(task.name);
      const loses = screen.getByRole("region", { name: "Loses the channel" });
      expect(within(loses).getByText("101")).toBeTruthy();
      for (const { name } of sockets.slice(0, 8))
        expect(within(loses).queryByText(name)).toBeNull();
    });

    it("orders the records of a group by name", async () => {
      const ch = await createVirtualChannel(client);
      const prefix = uniqueName("socket");
      const names = ["e", "c", "a", "d", "b", "f"].map((s) => `${prefix}-${s}`);
      for (const n of names) await createSocket(client, [ch.key], n);
      await openDelete(client, [ch]);
      const loses = await screen.findByRole("region", { name: "Loses the channel" });
      await within(loses).findByText(names[0]);
      const shown = within(loses)
        .getAllByText(new RegExp(`^${prefix}-`))
        .map((el) => el.textContent);
      expect(shown).toEqual(names.toSorted());
    });

    it("orders the numbers in the names of a group by value", async () => {
      const ch = await createVirtualChannel(client);
      const prefix = uniqueName("socket");
      const names = ["10", "2", "1"].map((s) => `${prefix}-${s}`);
      for (const n of names) await createSocket(client, [ch.key], n);
      await openDelete(client, [ch]);
      const loses = await screen.findByRole("region", { name: "Loses the channel" });
      await within(loses).findByText(names[0]);
      const shown = within(loses)
        .getAllByText(new RegExp(`^${prefix}-`))
        .map((el) => el.textContent);
      expect(shown).toEqual([`${prefix}-1`, `${prefix}-2`, `${prefix}-10`]);
    });
  });

  describe("picks", () => {
    // The task blocks only the data channel's delete, so the plan without that pick no
    // longer lists it.
    it("plans again when the user unchecks a channel whose delete added a blocker", async () => {
      const index = await createIndex();
      const data = await createData(index);
      const task = await createReadTask(client, [data.key]);
      await openDelete(client, [index]);
      fireEvent.click(await findPickOf(data.name));
      await findChoiceOf(task.name);
      await settle();
      await pickChoice(task.name, DELETE_TASK);
      await waitFor(() => expect(deleteEnabled()).toBe(true));
      fireEvent.click(pickOf(data.name));
      await settle();
      expect(footer()).not.toContain(UPDATE_FAILED);
      expect(screen.queryByText(task.name)).toBeNull();
      // The user's own uncheck removed the picked task, so nothing else changed.
      expect(screen.queryByText(CHANGED)).toBeNull();
    });

    it("keeps Delete disabled while a pick plans again", async () => {
      const index = await createIndex();
      const data = await createData(index);
      await openDelete(client, [index]);
      const check = await findPickOf(data.name);
      await waitForDelete();
      fireEvent.click(check);
      expect(findLastButton("Delete")).toHaveAttribute("aria-disabled", "true");
      await waitForDelete();
    });

    // A pick is consent for the record it names. Once a plan stops listing that record,
    // the record must come back unchecked.
    it("shows a record unchecked when the pick that brings it is made again", async () => {
      const index = await createIndex();
      const data = await createData(index);
      const task = await createReadTask(client, [data.key]);
      await openDelete(client, [index]);
      fireEvent.click(await findPickOf(data.name));
      await findChoiceOf(task.name);
      await settle();
      await pickChoice(task.name, DELETE_TASK);
      await waitForDelete();
      fireEvent.click(await findPickOf(data.name));
      await waitFor(() => expect(screen.queryByText(task.name)).toBeNull());
      await waitForDelete();
      fireEvent.click(await findPickOf(data.name));
      expect(await findChoiceOf(task.name)).toHaveAccessibleName(
        `${task.name} ${BLOCKS}`,
      );
    });

    // The task first shows in the plan after the refused token, which no pick asked
    // for.
    it("drops the pick of a task from a changed plan with its channel", async () => {
      const index = await createIndex();
      const data = await createData(index);
      await openDelete(client, [index]);
      fireEvent.click(await findPickOf(data.name));
      await settle();
      const task = await createReadTask(client, [data.key]);
      fireEvent.click(findLastButton("Delete"));
      await screen.findByText(CHANGED);
      await findChoiceOf(task.name);
      await settle();
      await pickChoice(task.name, DELETE_TASK);
      await settle();
      fireEvent.click(pickOf(data.name));
      await settle();
      expect(footer()).not.toContain(UPDATE_FAILED);
      expect(screen.queryByText(task.name)).toBeNull();
    });

    // The task reads both data channels, so it still blocks through the second one.
    it("keeps the pick of a task that another picked channel still brings", async () => {
      const index = await createIndex();
      const first = await createData(index);
      const second = await createData(index);
      const task = await createReadTask(client, [first.key, second.key]);
      await openDelete(client, [index]);
      fireEvent.click(await findPickOf(first.name));
      await findChoiceOf(task.name);
      await settle();
      fireEvent.click(pickOf(second.name));
      await settle();
      await pickChoice(task.name, DELETE_TASK);
      await settle();
      fireEvent.click(pickOf(first.name));
      await settle();
      expect(footer()).not.toContain(UPDATE_FAILED);
      expect(await findChoiceOf(task.name)).toHaveAccessibleName(
        `${task.name} ${DELETE_TASK}`,
      );
    });

    // Both picks go out before the first plan lands, as two clicks inside one round
    // trip to a remote Core do.
    it("drops the pick of a task that the first of two quick picks brings", async () => {
      const index = await createIndex();
      const first = await createData(index);
      const second = await createData(index);
      const task = await createReadTask(client, [first.key]);
      await openDelete(client, [index]);
      await findPickOf(first.name);
      await settle();
      fireEvent.click(pickOf(first.name));
      fireEvent.click(pickOf(second.name));
      await findChoiceOf(task.name);
      await settle();
      await pickChoice(task.name, DELETE_TASK);
      await settle();
      fireEvent.click(pickOf(first.name));
      await settle();
      expect(footer()).not.toContain(UPDATE_FAILED);
      expect(screen.queryByText(task.name)).toBeNull();
    });

    it("titles a group by every deleted channel once a pick deletes one more", async () => {
      // Arc cannot read a path with a space, so the move keeps the bare name.
      const folder = await client.groups.create({
        scope: "channel",
        name: `rig ${uniqueName("folder")}`,
      });
      const index = await createIndex();
      const data = await createData(index);
      const program = await client.arcs.create({
        name: uniqueName("program"),
        type: "automation",
        source: {
          mode: "text",
          text: { raw: `func a() u8 {\n    return ${data.name}\n}` },
        },
      });
      await expect
        .poll(async () => (await client.arcs.retrieve(program.key)).reads)
        .toEqual([data.key]);
      const move = impact.moveChannels([data.key], folder.key);
      const { token } = await client.impact.plan(move);
      await client.impact.apply(move, { token });
      await openDelete(client, [index]);
      fireEvent.click(await findPickOf(data.name));
      const kept = await screen.findByRole("region", {
        name: "Text that still names them",
      });
      await within(kept).findByText(program.name);
    });

    it("titles a group in the singular again once the pick is unchecked", async () => {
      const index = await createIndex();
      const data = await createData(index);
      const name = uniqueName("alarm");
      await client.statuses.set({
        key: uniqueName("status"),
        name,
        variant: "warning",
        message: "Near its limit",
        time: TimeStamp.now(),
        owner: channel.resourceID(index.key),
      });
      await openDelete(client, [index]);
      await screen.findByRole("region", { name: "Deleted with it" });
      fireEvent.click(await findPickOf(data.name));
      await screen.findByRole("region", { name: "Deleted with them" });
      await settle();
      fireEvent.click(pickOf(data.name));
      const group = await screen.findByRole("region", { name: "Deleted with it" });
      within(group).getByText(name);
    });

    it("counts the picked channel in the line of records that keep a link", async () => {
      const index = await createIndex();
      const data = await createData(index);
      const proj = await client.projects.create({ name: uniqueName("proj") });
      await client.tables.create({
        project: proj.key,
        name: uniqueName("table"),
        columns: [{ key: "a" }],
        rows: [
          {
            key: "r",
            cells: [{ key: "a", config: { variant: "value", channel: data.key } }],
          },
        ],
      });
      await openDelete(client, [index]);
      fireEvent.click(await findPickOf(data.name));
      await screen.findByText(
        "1 more record keeps a link and shows a channel as deleted.",
      );
    });

    it("says Remove from task drops each entry that uses a deleted channel", async () => {
      const index = await createIndex();
      const data = await createData(index);
      const task = await createReadTask(client, [data.key]);
      await openDelete(client, [index]);
      fireEvent.click(await findPickOf(data.name));
      fireEvent.click(await findChoiceOf(task.name));
      await screen.findByRole("option", {
        name: (n) =>
          n.includes("The task stays without each entry that uses a deleted channel."),
      });
    });

    // A "Delete task" pick also deletes, but it adds no channel to the delete.
    it("titles a group by the one channel when a pick deletes a task", async () => {
      const ch = await createVirtualChannel(client);
      const socket = await createSocket(client, [ch.key]);
      const task = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      await pickChoice(task.name, DELETE_TASK);
      await waitForDelete();
      const loses = screen.getByRole("region", { name: "Loses the channel" });
      expect(within(loses).getByText(socket.name)).toBeTruthy();
    });
  });

  describe("task stops", () => {
    it.each([
      [REMOVE, STAYS_STOPPED],
      [DELETE_TASK, STOPS],
    ])("names the stop of a task when %s picks it", async (option, stop) => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      await findChoiceOf(task.name);
      expect(screen.queryByText(stop)).toBeNull();
      await pickChoice(task.name, option);
      await settle();
      const note = await screen.findByText(stop);
      expect(await findChoiceOf(task.name)).toHaveAttribute(
        "aria-describedby",
        note.id,
      );
    });
  });

  describe("remove from task", () => {
    it("offers a task the choices Blocks the delete, Remove from task, and Delete task", async () => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      const choice = await findChoiceOf(task.name);
      expect(choice).toHaveAccessibleName(`${task.name} ${BLOCKS}`);
      expect(
        screen.queryByRole("checkbox", { name: `${task.name} Delete too` }),
      ).toBeNull();
      fireEvent.click(choice);
      await screen.findByRole("option", { name: (n) => n.startsWith(REMOVE) });
      const options = screen
        .getAllByRole("option")
        .map((o) =>
          [BLOCKS, REMOVE, DELETE_TASK].find((n) => o.textContent.startsWith(n)),
        );
      expect(options).toEqual([BLOCKS, REMOVE, DELETE_TASK]);
      screen.getByRole("option", {
        name: (n) =>
          n.includes("The task stays without each entry that uses the channel."),
      });
    });

    it("keeps the task without the deleted channel when Remove from task picks it", async () => {
      const ch = await createVirtualChannel(client);
      const kept = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key, kept.key]);
      await openDelete(client, [ch]);
      await findChoiceOf(task.name);
      await waitForDelete();
      await pickChoice(task.name, REMOVE);
      expect(findLastButton("Delete")).toHaveAttribute("aria-disabled", "true");
      await waitForDelete();
      fireEvent.click(findLastButton("Delete"));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await expectGone(async () => await client.channels.retrieve(ch.key));
      await waitFor(async () => {
        const { config } = await client.tasks.retrieve({ key: task.key });
        expect(configZ.parse(config).channels.map((c) => c.channel)).toEqual([
          kept.key,
        ]);
      });
    });

    it("sets every task to Delete task with Delete all too, and puts back each pick without it", async () => {
      const ch = await createVirtualChannel(client);
      const first = await createReadTask(client, [ch.key]);
      const second = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      await findChoiceOf(second.name);
      await waitForDelete();
      await pickChoice(first.name, REMOVE);
      await settle();
      const all = screen.getByRole("checkbox", { name: "Delete all too" });
      expect(all).not.toBeChecked();
      fireEvent.click(all);
      await settle();
      for (const t of [first, second])
        expect(await findChoiceOf(t.name)).toHaveAccessibleName(
          `${t.name} ${DELETE_TASK}`,
        );
      fireEvent.click(screen.getByRole("checkbox", { name: "Delete all too" }));
      await settle();
      expect(await findChoiceOf(first.name)).toHaveAccessibleName(
        `${first.name} ${REMOVE}`,
      );
      expect(await findChoiceOf(second.name)).toHaveAccessibleName(
        `${second.name} ${BLOCKS}`,
      );
    });

    it("names both picks when a check and a selector block the delete", async () => {
      const index = await createIndex();
      await createData(index);
      await createReadTask(client, [index.key]);
      await openDelete(client, [index]);
      await waitForDelete();
      fireEvent.click(findLastButton("Delete"));
      await screen.findByText("2 records block the delete");
      screen.getByText(
        'Check "Delete too", or select "Remove from task" or "Delete task", on each ' +
          "one, or cancel.",
      );
    });

    it("adds a status for each task that Remove from task changed", async () => {
      const ch = await createVirtualChannel(client);
      const tasks = [
        await createReadTask(client, [
          ch.key,
          (await createVirtualChannel(client)).key,
        ]),
        await createReadTask(client, [
          ch.key,
          (await createVirtualChannel(client)).key,
        ]),
      ];
      await openDelete(client, [ch], createElement(UncappedFeed));
      for (const t of tasks) {
        await findChoiceOf(t.name);
        await settle();
        await pickChoice(t.name, REMOVE);
      }
      await waitForDelete();
      fireEvent.click(findLastButton("Delete"));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      const removed = await screen.findAllByText("Updated task");
      expect(removed).toHaveLength(2);
      for (const t of tasks) screen.getByText(t.name);
      expect(screen.getAllByText(REMOVED)).toHaveLength(2);
    });

    it("adds the same status when a task held only some deleted channels", async () => {
      const a = await createVirtualChannel(client);
      const b = await createVirtualChannel(client);
      const task = await createReadTask(client, [a.key]);
      await openDelete(client, [a, b], createElement(UncappedFeed));
      await findChoiceOf(task.name);
      await settle();
      await pickChoice(task.name, REMOVE);
      await waitForDelete();
      fireEvent.click(findLastButton("Delete"));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await screen.findByText("Updated task");
      screen.getByText(task.name);
      screen.getByText(REMOVED);
    });

    it("starts each check of a group with a selector at the selector's edge", async () => {
      const index = await createIndex();
      const data = await createData(index);
      const task = await createReadTask(client, [index.key]);
      await openDelete(client, [index]);
      const choice = await findChoiceOf(task.name);
      await settle();
      const edge = choice.getBoundingClientRect().left;
      for (const check of [
        pickOf(data.name),
        screen.getByRole("checkbox", { name: "Delete all too" }),
      ])
        expect(boxOf(check).getBoundingClientRect().left).toBeCloseTo(edge, 0);
    });

    it("keeps each check of a group with no selector at the end of its entry", async () => {
      const index = await createIndex();
      const data = await createData(index);
      await openDelete(client, [index]);
      await findPickOf(data.name);
      await settle();
      const label = screen.getByText("Delete too", { selector: "label" });
      expect(label.getBoundingClientRect().right).toBeCloseTo(entryEndOf(label), 0);
    });
  });

  describe("changed records", () => {
    it("shows the current name of a listed record after a later plan", async () => {
      const ch = await createVirtualChannel(client);
      const socket = await createSocket(client, [ch.key]);
      const task = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      await screen.findByText(socket.name);
      await waitForDelete();
      const renamed = uniqueName("socket");
      await client.udp.sockets.dispatch(
        socket.key,
        udp.socket.set({ path: ["name"], value: renamed }),
      );
      await waitFor(async () =>
        expect(
          (await client.resources.retrieve(udp.socket.resourceID(socket.key))).name,
        ).toBe(renamed),
      );
      await pickChoice(task.name, DELETE_TASK);
      await waitForDelete();
      await screen.findByText(renamed);
    });

    it("shows the new plan when a picked blocker goes before the delete", async () => {
      const ch = await createIndex();
      const task = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      await pickChoice(task.name, DELETE_TASK);
      await waitFor(() => expect(deleteEnabled()).toBe(true));
      await client.tasks.delete(task.key);
      fireEvent.click(findLastButton("Delete"));
      await waitFor(() =>
        expect(screen.queryByText(CHANGED) != null || footer().includes("Failed")).toBe(
          true,
        ),
      );
      expect(footer()).not.toContain("Failed");
      screen.getByText(CHANGED);
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
    });

    it("marks a record that a changed plan adds as New", async () => {
      const ch = await createVirtualChannel(client);
      await openDelete(client, [ch]);
      await screen.findByText(
        "Deletes the channel and its data. Nothing else uses it. " +
          "This action cannot be undone.",
      );
      const socket = await createSocket(client, [ch.key]);
      await waitForDelete();
      fireEvent.click(findLastButton("Delete"));
      await screen.findByText(CHANGED);
      const loses = await screen.findByRole("region", { name: "Loses the channel" });
      const name = await within(loses).findByText(socket.name);
      const item = name.parentElement;
      assertDefined(item);
      expect(within(item).getByText("New")).toBeTruthy();
    });

    it("keeps the opened name of a channel that another viewer deleted", async () => {
      const ch = await createVirtualChannel(client);
      await createSocket(client, [ch.key]);
      await openDelete(client, [ch]);
      await waitForDelete();
      const change = impact.deleteChannels([ch.key]);
      const { token } = await client.impact.plan(change);
      await client.impact.apply(change, { token });
      fireEvent.click(findLastButton("Delete"));
      await screen.findByText(CHANGED);
      await waitForDelete();
      expect(screen.getByText(`Delete channel ${ch.name}`)).toBeTruthy();
    });
  });

  describe("apply", () => {
    // A disabled check or selector takes no click, key, or label click, so the picks
    // that the apply carries stay shown until it ends.
    it("locks every check and selector while the delete applies", async () => {
      const index = await createIndex();
      const data = await createData(index);
      const task = await createReadTask(client, [index.key]);
      await openDelete(client, [index]);
      const check = await findPickOf(data.name);
      fireEvent.click(check);
      await settle();
      await pickChoice(task.name, DELETE_TASK);
      await waitFor(() => expect(deleteEnabled()).toBe(true));
      const choice = await findChoiceOf(task.name);
      fireEvent.click(findLastButton("Delete"));
      for (const box of within(screen.getByRole("dialog")).getAllByRole("checkbox"))
        expect(box).toBeDisabled();
      expect(choice).toHaveAttribute("aria-disabled", "true");
      expect(check).toBeChecked();
      expect(choice).toHaveAccessibleName(`${task.name} ${DELETE_TASK}`);
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await waitFor(async () => expect(await taskDeleted(task.key)).toBe(true));
    });

    it("dims the label of a check while the delete applies", async () => {
      const index = await createIndex();
      const data = await createData(index);
      await openDelete(client, [index]);
      const check = await findPickOf(data.name);
      fireEvent.click(check);
      await waitForDelete();
      const label = screen.getByText("Delete too", { selector: "label" });
      const before = getComputedStyle(label).color;
      fireEvent.click(findLastButton("Delete"));
      expect(check).toBeDisabled();
      expect(getComputedStyle(label).color).not.toBe(before);
    });

    it("locks Cancel, the close, and Escape while the delete applies", async () => {
      const ch = await createVirtualChannel(client);
      await openDelete(client, [ch]);
      await waitForDelete();
      fireEvent.click(findLastButton("Delete"));
      expect(findLastButton("Cancel")).toHaveAttribute("aria-disabled", "true");
      expect(screen.getByLabelText("Close")).toHaveAttribute("aria-disabled", "true");
      act(() => {
        fireEvent.keyDown(window, { code: "Escape" });
        fireEvent.keyUp(window, { code: "Escape" });
      });
      expect(screen.getByRole("dialog")).toBeTruthy();
      await expectGone(async () => await client.channels.retrieve(ch.key));
    });

    // A task delete also needs update on the task's rack, which the user lacks.
    it("names the role's limit when the Core refuses the delete", async () => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      const userClient = await createTestClientWithPolicy(client, {
        name: uniqueName("impact"),
        objects: [channel.resourceID(ch.key), taskClient.resourceID(task.key)],
        actions: ["retrieve", "delete"],
      });
      await openDelete(userClient, [ch]);
      await pickChoice(task.name, DELETE_TASK);
      await waitForDelete();
      fireEvent.click(findLastButton("Delete"));
      await screen.findByText(`Cannot delete channel ${ch.name}`);
      screen.getByText(
        "Your role cannot see or change a record that this delete touches. Ask an " +
          "admin for access or to delete it for you, or cancel.",
      );
      expect(screen.queryByText(/access denied/)).toBeNull();
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
    });

    it("names the role's limit when a record it cannot see starts to hold the channel", async () => {
      const ch = await createVirtualChannel(client);
      const userClient = await createTestClientWithPolicy(client, {
        name: uniqueName("impact"),
        objects: [channel.resourceID(ch.key)],
        actions: ["retrieve", "delete"],
      });
      await openDelete(userClient, [ch]);
      await waitForDelete();
      const task = await createReadTask(client, [ch.key]);
      fireEvent.click(findLastButton("Delete"));
      await screen.findByText(`Cannot delete channel ${ch.name}`);
      screen.getByText(
        "Your role cannot see or change a record that this delete touches. Ask an " +
          "admin for access or to delete it for you, or cancel.",
      );
      expect(screen.getByRole("dialog").textContent).not.toContain(task.key);
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
    });
    it("names the channel as it is now when the Core denies the delete after a refusal", async () => {
      const ch = await createVirtualChannel(client);
      const userClient = await createTestClientWithPolicy(client, {
        name: uniqueName("impact"),
        objects: [channel.resourceID(ch.key), udp.socket.TYPE_RESOURCE_ID],
        actions: ["retrieve", "delete"],
      });
      await openDelete(userClient, [ch]);
      await waitForDelete();
      const renamed = uniqueName("ch");
      const rename = impact.renameChannel(ch.key, renamed);
      const { token } = await client.impact.plan(rename);
      await client.impact.apply(rename, { token });
      await createSocket(client, [ch.key]);
      fireEvent.click(findLastButton("Delete"));
      await screen.findByText(CHANGED);
      // The dialog plans again after the refusal. A task made during that plan fails
      // the plan, so the task comes after it, and only the next press meets it.
      await waitForDelete();
      await createReadTask(client, [ch.key]);
      fireEvent.click(findLastButton("Delete"));
      await screen.findByText(`Cannot delete channel ${renamed}`);
    });
  });

  describe("focus", () => {
    it("keeps focus out of the tree while the dialog waits for its plan", async () => {
      const ch = await createVirtualChannel(client);
      await createReadTask(client, [ch.key]);
      await renderLiveTree({
        client,
        root: HOST_ID,
        items: { ...Channel.TREE_ITEMS, ...hostChannels(ch) },
      });
      const tree = screen.getByRole("tree");
      // A right-click focuses the tree, so its menu gives the focus back to it.
      act(() => tree.focus());
      await openTreeRowContextMenu(ch.name);
      fireEvent.click(await screen.findByText("Delete"));
      // The native dialog opens at once, and it stays unseen while it waits for the
      // plan.
      const focused: string[] = [];
      let frame = 0;
      for (; frame < 300; frame++) {
        if (tree.contains(document.activeElement)) focused.push(`frame ${frame}`);
        if (isModalDrawn()) break;
        await new Promise((resolve) => requestAnimationFrame(resolve));
      }
      expect(isModalDrawn()).toBe(true);
      expect(focused).toEqual([]);
    });

    it("keeps focus in the dialog when an apply from a pick fails", async () => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      const userClient = await createTestClientWithPolicy(client, {
        name: uniqueName("impact"),
        objects: [channel.resourceID(ch.key), taskClient.resourceID(task.key)],
        actions: ["retrieve", "delete"],
      });
      await openDelete(userClient, [ch]);
      await pickChoice(task.name, DELETE_TASK);
      await waitForDelete();
      (await findChoiceOf(task.name)).focus();
      await userEvent.keyboard("{Control>}{Enter}{/Control}");
      await screen.findByText(`Cannot delete channel ${ch.name}`);
      expect(screen.getByRole("dialog").contains(document.activeElement)).toBe(true);
    });
  });

  describe("failures", () => {
    const statusError = (status: number): HTTPStatusError =>
      new HTTPStatusError(`[freighter] HTTP ${status} from /impact/plan: x`, status);
    it.each([
      {
        status: 503,
        error: statusError(503),
        reason: "The Core failed to answer (HTTP 503).",
        retry: true,
      },
      {
        status: 400,
        error: new HTTPStatusError("[freighter] - failed to decode error", 400, {
          cause: new SyntaxError("Unexpected end of JSON input"),
        }),
        reason: "The Core refused the request (HTTP 400).",
        retry: false,
      },
      {
        status: 404,
        error: statusError(404),
        reason: "The Core refused the request (HTTP 404).",
        retry: false,
      },
      {
        status: 408,
        error: statusError(408),
        reason: "The Core refused the request (HTTP 408).",
        retry: true,
      },
      {
        status: 429,
        error: statusError(429),
        reason: "The Core refused the request (HTTP 429).",
        retry: true,
      },
      {
        status: 413,
        error: new RequestTooLarge(
          "[freighter] /impact/plan refused the request as too large: HTTP 413",
        ),
        reason: "This delete is larger than the Core takes in one request.",
        retry: false,
      },
    ])(
      "says why the plan failed with HTTP $status in our words, with Try again only when a retry can pass",
      async ({ error, reason, retry }) => {
        const ch = await createVirtualChannel(client);
        failRequests(client, "/impact/plan", error);
        await openDelete(client, [ch]);
        const dialog = screen.getByRole("dialog");
        await within(dialog).findByText(reason);
        expect(dialog.textContent).not.toContain("[freighter]");
        expect(
          within(dialog).queryByRole("button", { name: /Try again/ }) != null,
        ).toBe(retry);
      },
    );

    it("names the role's limit when the delete touches a record it cannot see", async () => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      const userClient = await createTestClientWithPolicy(client, {
        name: uniqueName("impact"),
        objects: [channel.resourceID(ch.key)],
        actions: ["retrieve", "delete"],
      });
      await openDelete(userClient, [ch]);
      await screen.findByText("Failed to list the records that this delete touches");
      screen.getByText(
        "Your role cannot see a record that this delete touches. Ask an admin for " +
          "access, then try again.",
      );
      expect(screen.getByRole("dialog").textContent).not.toContain(task.key);
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
    });

    it("clears a failed first plan and Try again as soon as Try again plans", async () => {
      const ch = await createVirtualChannel(client);
      const role = await createEmptyRole(client);
      const grant = async (action: "retrieve" | "delete") =>
        await client.access.policies.create({
          name: uniqueName("impact"),
          role: role.key,
          objects: [channel.resourceID(ch.key)],
          actions: [action],
        });
      await grant("delete");
      const retrieve = await grant("retrieve");
      const { username, password } = await createTestUser(client, { role: role.key });
      const menu = Channel.TREE_ITEMS.channel.ContextMenu;
      assertDefined(menu);
      await renderTreeContextMenu(menu, {
        client: createTestClientAs(username, password),
        resources: [createResource(channel.resourceID(ch.key), ch.name)],
      });
      const item = await screen.findByText("Delete");
      // The plan needs retrieve on the channel, so losing it fails the plan.
      await client.access.policies.delete(retrieve.key);
      fireEvent.click(item);
      const failed = "Failed to list the records that this delete touches";
      await screen.findByText(failed);
      await grant("retrieve");
      fireEvent.click(findLastButton("Try again"));
      expect(screen.queryByText(failed)).toBeNull();
      expect(screen.queryByRole("button", { name: /Try again/ })).toBeNull();
      await waitForDelete();
    });
  });
});
