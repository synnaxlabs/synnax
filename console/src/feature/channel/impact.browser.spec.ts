// Copyright 2027 Synnax Labs, Inc.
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
  type resource,
  status,
  type Synnax,
  task as taskClient,
  TimeSpan,
  ValidationError,
} from "@synnaxlabs/client";
import {
  createEmptyRole,
  createTestClient,
  createTestClientAs,
  createTestClientWithPolicy,
  createTestUser,
  failRequests,
  newStoredChannel,
} from "@synnaxlabs/client/testutil";
import { HTTPStatusError, RequestTooLarge, Unreachable } from "@synnaxlabs/freighter";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import * as z from "zod";

import { Channel } from "@/feature/channel";
import {
  boxOf,
  createAlarm,
  createAlarmed,
  createReadTask,
  createVirtualChannel,
  expectGone,
  findChoiceOf,
  findDeleteItem,
  hostChannels,
  openDelete,
  pickChoice,
  waitForDelete,
} from "@/feature/channel/testutil";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { findLastButton, findSurface, isModalDrawn } from "@/platform/modals/testutil";
import { UncappedFeed } from "@/platform/notifications/testutil";
import {
  HOST_ID,
  openTreeRowContextMenu,
  renderLiveTree,
} from "@/platform/tree/testutil";
import { centerOf, getBySelector, getCaret, textLeftOf } from "@/testutil";

const client = createTestClient();

const CHANGED = "These records changed. Check them again.";
const UPDATE_FAILED = "Failed to update the records";
const STOPS = "A running task stops first.";
const STAYS_STOPPED = "A running task stops and stays stopped.";
const BLOCKS = "Blocks the delete";
const REMOVE = "Remove from task";
const DELETE_TASK = "Delete task";
const NOTHING_ELSE =
  "Deletes the channel and its data. Nothing else uses it. " +
  "This action cannot be undone.";
const LISTING = "Listing the records that this delete touches";
const ROLE_LIMIT =
  "Your role cannot see or change a record that this delete touches. Ask an " +
  "admin for access or to delete it for you, or cancel.";
const REMOVED =
  "Removed each entry that used a deleted channel. Start the task to use the change.";

/** Reads the channel of each entry of a Modbus read task config. */
const configZ = z.object({ channels: z.object({ channel: z.number() }).array() });

const deleteEnabled = (): boolean =>
  findLastButton("Delete").getAttribute("aria-disabled") == null;

/** Returns the text of the error in the dialog's footer, or an empty text. */
const footerError = (): string =>
  within(screen.getByRole("dialog"))
    .queryAllByRole("alert")
    .filter((el) => el.parentElement?.contains(findLastButton("Cancel")))
    .map((el) => el.textContent)
    .join();

/** Sizes the window until the test ends. */
const setViewport = async (width: number, height: number): Promise<void> => {
  const { innerWidth, innerHeight } = window;
  onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
  await page.viewport(width, height);
};

/** Waits until the plan in flight lands or fails. */
const settle = async () =>
  await waitFor(() =>
    expect(deleteEnabled() || footerError().includes(UPDATE_FAILED)).toBe(true),
  );

/** Waits for the dialog's Delete button to finish planning, then clicks it. */
const clickDelete = async (): Promise<void> => {
  await waitForDelete();
  fireEvent.click(findLastButton("Delete"));
};

/** Creates a table in a new project with a readout of the channel. */
const createTable = async (ch: channel.Channel): Promise<void> => {
  const proj = await client.projects.create({ name: uniqueName("proj") });
  await client.tables.create({
    project: proj.key,
    name: uniqueName("table"),
    columns: [{ key: "a" }],
    rows: [
      {
        key: "r",
        cells: [{ key: "a", config: { variant: "readout", channel: ch.key } }],
      },
    ],
  });
};

/** Returns the client of a user who may only retrieve and delete the records. */
const createDeleter = async (...objects: resource.ID[]): Promise<Synnax> =>
  await createTestClientWithPolicy(client, {
    name: uniqueName("impact"),
    objects,
    actions: ["retrieve", "delete"],
  });

/**
 * Creates a user who may retrieve and delete the records, and returns its client. A
 * spec revokes the retrieve to make the next plan fail, and grants it again to retry.
 */
const createRevocable = async (...objects: resource.ID[]) => {
  const role = await createEmptyRole(client);
  const grant = async (action: "retrieve" | "delete") =>
    await client.access.policies.create({
      name: uniqueName("impact"),
      role: role.key,
      objects,
      actions: [action],
    });
  await grant("delete");
  const retrieve = await grant("retrieve");
  const { username, password } = await createTestUser(client, { role: role.key });
  return {
    userClient: createTestClientAs(username, password),
    revoke: async () => await client.access.policies.delete(retrieve.key),
    grant: async () => await grant("retrieve"),
  };
};

describe("impact dialog", () => {
  describe("records", () => {
    it("lists a status that the channel owns under Deleted with it", async () => {
      const ch = await createVirtualChannel(client);
      const { name } = await createAlarm(client, ch.key);
      await openDelete(client, [ch]);
      const group = await screen.findByRole("region", { name: "Deleted with it" });
      await within(group).findByText(name);
    });

    it("does not list a calculated channel under its own delete", async () => {
      const output = await createTestCalculatedChannel(client);
      await openDelete(client, [output]);
      await screen.findByText(NOTHING_ELSE);
      expect(screen.queryByRole("region", { name: "Deleted with it" })).toBeNull();
      await clickDelete();
      await expectGone(async () => await client.channels.retrieve(output.key));
    });

    it("says that a status with the name of the channel is its status", async () => {
      const ch = await createVirtualChannel(client);
      await createAlarm(client, ch.key, ch.name);
      await openDelete(client, [ch]);
      const group = await screen.findByRole("region", { name: "Deleted with it" });
      await within(group).findByText(`Status of ${ch.name}`);
    });

    it("says that the retention rule of the channel is a rule", async () => {
      const ch = await createVirtualChannel(client);
      await client.retentionRules.create({
        target: channel.resourceID(ch.key),
        keep: TimeSpan.days(2),
      });
      await openDelete(client, [ch]);
      const group = await screen.findByRole("region", { name: "Deleted with it" });
      await within(group).findByText(`Retention rule of ${ch.name}`);
      expect(within(group).getByText("1")).toBeTruthy();
      await clickDelete();
      await expectGone(async () => await client.channels.retrieve(ch.key));
    });

    it("lines up a heading with the records below it", async () => {
      const ch = await createVirtualChannel(client);
      const { name } = await createAlarm(client, ch.key);
      await openDelete(client, [ch]);
      const group = await screen.findByRole("region", { name: "Deleted with it" });
      const record = await within(group).findByText(name);
      const title = within(group).getByText("Deleted with it");
      const icon = getBySelector(record.parentElement!, "svg");
      expect(Math.abs(centerOf(getCaret(title)) - centerOf(icon))).toBeLessThan(1);
      expect(Math.abs(textLeftOf(title) - textLeftOf(record))).toBeLessThan(1);
    });

    it("counts a table that keeps a link to the channel", async () => {
      const ch = await createVirtualChannel(client);
      await createTable(ch);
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
      await clickDelete();
      await expectGone(async () => await client.channels.retrieve(a.key));
      await expectGone(async () => await client.channels.retrieve(b.key));
    });

    it("names the groups and blockers of a delete of two channels", async () => {
      const a = await createVirtualChannel(client);
      const b = await createVirtualChannel(client);
      for (const ch of [a, b]) {
        await createReadTask(client, [ch.key]);
        await createTable(ch);
      }
      await createAlarm(client, a.key);
      await openDelete(client, [a, b]);
      await screen.findByRole("region", { name: "Deleted with them" });
      screen.getByText("2 more records keep a link and show a channel as deleted.");
      await clickDelete();
      await screen.findByText("2 records block the delete");
      screen.getByText(
        'Select "Remove from task" or "Delete task" on each one, or cancel.',
      );
    });

    it("starts every group but the first closed past 100 records", async () => {
      const { channels, alarms } = await createAlarmed(
        client,
        Array.from({ length: 101 }, () => uniqueName("alarm")),
      );
      const task = await createReadTask(client, [channels[0].key]);
      await openDelete(client, channels);
      const blocks = await screen.findByRole("region", { name: "Blocks the delete" });
      await within(blocks).findByText(task.name);
      const owned = screen.getByRole("region", { name: "Deleted with them" });
      expect(within(owned).getByText("101")).toBeTruthy();
      for (const { name } of alarms.slice(0, 8))
        expect(within(owned).queryByText(name)).toBeNull();
    });

    it.each([
      ["name", ["e", "c", "a", "d", "b", "f"], ["a", "b", "c", "d", "e", "f"]],
      ["the value of a number", ["10", "2", "1"], ["1", "2", "10"]],
    ])("orders the records of a group by %s", async (_, created, sorted) => {
      const prefix = uniqueName("alarm");
      const { channels } = await createAlarmed(
        client,
        created.map((n) => `${prefix}-${n}`),
      );
      await openDelete(client, channels);
      const owned = await screen.findByRole("region", { name: "Deleted with them" });
      await within(owned).findByText(`${prefix}-${created[0]}`);
      const shown = within(owned)
        .getAllByText(new RegExp(`^${prefix}-`))
        .map((el) => el.textContent);
      expect(shown).toEqual(sorted.map((n) => `${prefix}-${n}`));
    });

    it("passes the scroll of a long list on to the dialog at its end", async () => {
      const { channels } = await createAlarmed(
        client,
        Array.from({ length: 9 }, () => uniqueName("alarm")),
      );
      await openDelete(client, channels);
      const list = await screen.findByRole("region", {
        name: "Deleted with them, 9 records",
      });
      expect(getComputedStyle(list).overscrollBehaviorY).toBe("auto");
      const scrolls = (el: HTMLElement) =>
        ["auto", "scroll"].includes(getComputedStyle(el).overflowY);
      let body = list.parentElement;
      while (body != null && !scrolls(body)) body = body.parentElement;
      assertDefined(body);
      expect(getComputedStyle(body).overscrollBehaviorY).toBe("contain");
    });

    it("shows the spinner when the plan is slow, then the records", async () => {
      const ch = await createVirtualChannel(client);
      await createReadTask(client, [ch.key]);
      const item = await findDeleteItem(client, [ch]);
      // Everything under fake timers runs at once, so the plan is still in flight when
      // the spinner delay ends.
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        fireEvent.click(item);
        expect(isModalDrawn()).toBe(false);
        act(() => {
          vi.advanceTimersByTime(1000);
        });
      } finally {
        vi.useRealTimers();
      }
      screen.getByText(LISTING);
      await waitFor(() => expect(isModalDrawn()).toBe(true));
      await screen.findByRole("region", { name: "Blocks the delete" });
      expect(screen.queryByText(LISTING)).toBeNull();
    });
  });

  describe("picks", () => {
    it("says Remove from task drops each entry that uses a deleted channel", async () => {
      const a = await createVirtualChannel(client);
      const b = await createVirtualChannel(client);
      const task = await createReadTask(client, [a.key, b.key]);
      await openDelete(client, [a, b]);
      fireEvent.click(await findChoiceOf(task.name));
      await screen.findByRole("option", {
        name: (n) =>
          n.includes("The task stays without each entry that uses a deleted channel."),
      });
    });

    // A "Delete task" pick also deletes, but it adds no channel to the delete.
    it("titles a group by the one channel when a pick deletes a task", async () => {
      const ch = await createVirtualChannel(client);
      const alarm = await createAlarm(client, ch.key);
      const task = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      await pickChoice(task.name, DELETE_TASK);
      await waitForDelete();
      const owned = screen.getByRole("region", { name: "Deleted with it" });
      expect(within(owned).getByText(alarm.name)).toBeTruthy();
    });
  });

  describe("blockers", () => {
    it("deletes a task that blocks the delete once the user picks it", async () => {
      const ch = await newStoredChannel(client);
      const task = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      await screen.findByRole("region", { name: "Blocks the delete" });
      await screen.findByText(task.name);
      await clickDelete();
      await screen.findByText("Uses the channel");
      await screen.findByText("1 record blocks the delete");
      screen.getByText('Select "Remove from task" or "Delete task", or cancel.');
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
      await pickChoice(task.name, DELETE_TASK);
      await waitFor(() => expect(screen.queryByText("Uses the channel")).toBeNull());
      await clickDelete();
      await expectGone(async () => await client.channels.retrieve(ch.key));
      await expectGone(async () => await client.tasks.retrieve({ key: task.key }));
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
      await clickDelete();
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
      await clickDelete();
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
      await clickDelete();
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await screen.findByText("Updated task");
      screen.getByText(task.name);
      screen.getByText(REMOVED);
    });

    it("starts Delete all too at the edge of the selectors", async () => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      const choice = await findChoiceOf(task.name);
      await settle();
      const all = screen.getByRole("checkbox", { name: "Delete all too" });
      expect(boxOf(all).getBoundingClientRect().left).toBeCloseTo(
        choice.getBoundingClientRect().left,
        0,
      );
    });
  });

  describe("changed records", () => {
    it("shows the current name of a listed record after a later plan", async () => {
      const ch = await createVirtualChannel(client);
      const alarm = await createAlarm(client, ch.key);
      const task = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      await screen.findByText(alarm.name);
      await waitForDelete();
      const renamed = uniqueName("alarm");
      await client.statuses.set({ ...alarm, name: renamed });
      await waitFor(async () =>
        expect(
          (await client.resources.retrieve(status.resourceID(alarm.key))).name,
        ).toBe(renamed),
      );
      await pickChoice(task.name, DELETE_TASK);
      await waitForDelete();
      await screen.findByText(renamed);
    });

    it("shows the new plan when a picked blocker goes before the delete", async () => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      await pickChoice(task.name, DELETE_TASK);
      await waitFor(() => expect(deleteEnabled()).toBe(true));
      await client.tasks.delete(task.key);
      fireEvent.click(findLastButton("Delete"));
      await waitFor(() =>
        expect(
          screen.queryByText(CHANGED) != null || footerError().includes("Failed"),
        ).toBe(true),
      );
      expect(footerError()).not.toContain("Failed");
      screen.getByText(CHANGED);
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
    });

    it("marks a record that a changed plan adds as New", async () => {
      const ch = await createVirtualChannel(client);
      await openDelete(client, [ch]);
      await screen.findByText(NOTHING_ELSE);
      const alarm = await createAlarm(client, ch.key);
      await clickDelete();
      await screen.findByText(CHANGED);
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
      const owned = await screen.findByRole("region", { name: "Deleted with it" });
      const name = await within(owned).findByText(alarm.name);
      const item = name.parentElement;
      assertDefined(item);
      expect(within(item).getByText("New")).toBeTruthy();
    });

    it("keeps the opened name of a channel that another viewer deleted", async () => {
      const ch = await createVirtualChannel(client);
      await createAlarm(client, ch.key);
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

    it("plans again on Delete after a listed record is deleted elsewhere", async () => {
      const {
        channels,
        alarms: [kept, gone],
      } = await createAlarmed(client, [uniqueName("alarm"), uniqueName("alarm")]);
      await openDelete(client, channels);
      await screen.findByText(gone.name);
      await client.statuses.delete(gone.key);
      // The client's cache drops the record, and the dialog keeps the plan's name.
      await expectGone(() => client.resources.retrieve(status.resourceID(gone.key)));
      expect(screen.getByText(gone.name)).toBeVisible();
      expect(screen.queryByText(gone.key)).toBeNull();
      await clickDelete();
      await screen.findByText(CHANGED);
      await waitFor(() => expect(screen.queryByText(gone.name)).toBeNull());
      expect(screen.queryByText(gone.key)).toBeNull();
      expect(screen.getByText(kept.name)).toBeVisible();
      await client.channels.retrieve(channels.map(({ key }) => key));
    });
  });

  describe("apply", () => {
    // A disabled check or selector takes no click, key, or label click, so the picks
    // that the apply carries stay shown until it ends.
    it("locks every check and selector while the delete applies", async () => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      const other = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      await findChoiceOf(task.name);
      await settle();
      const check = screen.getByRole("checkbox", { name: "Delete all too" });
      fireEvent.click(check);
      await waitFor(() => expect(deleteEnabled()).toBe(true));
      const choice = await findChoiceOf(task.name);
      const label = screen.getByText("Delete all too", { selector: "label" });
      const before = getComputedStyle(label).color;
      fireEvent.click(findLastButton("Delete"));
      for (const box of within(screen.getByRole("dialog")).getAllByRole("checkbox"))
        expect(box).toBeDisabled();
      expect(choice).toHaveAttribute("aria-disabled", "true");
      expect(check).toBeChecked();
      expect(getComputedStyle(label).color).not.toBe(before);
      expect(choice).toHaveAccessibleName(`${task.name} ${DELETE_TASK}`);
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await expectGone(async () => await client.channels.retrieve(ch.key));
      for (const { key } of [task, other])
        await expectGone(async () => await client.tasks.retrieve({ key }));
    });

    it("locks Cancel, the close, and Escape while the delete applies", async () => {
      const ch = await createVirtualChannel(client);
      await openDelete(client, [ch]);
      await clickDelete();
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
      const userClient = await createDeleter(
        channel.resourceID(ch.key),
        taskClient.resourceID(task.key),
      );
      await openDelete(userClient, [ch]);
      await pickChoice(task.name, DELETE_TASK);
      await clickDelete();
      await screen.findByText(`Cannot delete channel ${ch.name}`);
      screen.getByText(ROLE_LIMIT);
      expect(screen.queryByText(/access denied/)).toBeNull();
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
    });

    it("names the role's limit when a record it cannot see starts to hold the channel", async () => {
      const ch = await createVirtualChannel(client);
      const userClient = await createDeleter(channel.resourceID(ch.key));
      await openDelete(userClient, [ch]);
      await waitForDelete();
      const task = await createReadTask(client, [ch.key]);
      fireEvent.click(findLastButton("Delete"));
      await screen.findByText(`Cannot delete channel ${ch.name}`);
      screen.getByText(ROLE_LIMIT);
      expect(screen.getByRole("dialog").textContent).not.toContain(task.key);
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
    });
    it("keeps the label of a status after a rename by another client and a new pick", async () => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      await pickChoice(task.name, REMOVE);
      await settle();
      const renamed = uniqueName("ch");
      const rename = impact.renameChannel(ch.key, renamed);
      const { token } = await client.impact.plan(rename);
      await client.impact.apply(rename, { token });
      await createAlarm(client, ch.key, renamed);
      await clickDelete();
      await screen.findByText(CHANGED);
      await screen.findByText(`Status of ${renamed}`);
      await settle();
      const second = await createReadTask(client, [ch.key]);
      await pickChoice(task.name, DELETE_TASK);
      // The plan of the new pick lists the second task, so it shows that it landed.
      await screen.findByText(second.name);
      expect(screen.getByText(`Status of ${renamed}`)).toBeVisible();
    });

    it("names the channel as it is now when the Core denies the delete after a refusal", async () => {
      const ch = await createVirtualChannel(client);
      const userClient = await createDeleter(
        channel.resourceID(ch.key),
        status.TYPE_RESOURCE_ID,
      );
      await openDelete(userClient, [ch]);
      await waitForDelete();
      const renamed = uniqueName("ch");
      const rename = impact.renameChannel(ch.key, renamed);
      const { token } = await client.impact.plan(rename);
      await client.impact.apply(rename, { token });
      await createAlarm(client, ch.key);
      fireEvent.click(findLastButton("Delete"));
      await screen.findByText(CHANGED);
      // The dialog plans again after the refusal. A task made during that plan fails
      // the plan, so the task comes after it, and only the next press meets it.
      await waitForDelete();
      await createReadTask(client, [ch.key]);
      fireEvent.click(findLastButton("Delete"));
      await screen.findByText(`Cannot delete channel ${renamed}`);
    });

    it("wraps a long channel name inside the dialog", async () => {
      const ch = await client.channels.create({
        name: `${uniqueName("ch")}_${"pressure_".repeat(12)}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const task = await createReadTask(client, [ch.key]);
      // A task delete also needs update on the task's rack, which the user lacks.
      const userClient = await createDeleter(
        channel.resourceID(ch.key),
        taskClient.resourceID(task.key),
      );
      await openDelete(userClient, [ch]);
      const surface = findSurface();
      const insideSurface = (el: HTMLElement): boolean => {
        const text = document.createRange();
        text.selectNodeContents(el);
        return (
          text.getBoundingClientRect().right <= surface.getBoundingClientRect().right
        );
      };
      expect(insideSurface(await screen.findByText(`Delete channel ${ch.name}`))).toBe(
        true,
      );
      await pickChoice(task.name, DELETE_TASK);
      await clickDelete();
      const denied = await screen.findByText(`Cannot delete channel ${ch.name}`);
      expect(insideSurface(denied)).toBe(true);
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
      const userClient = await createDeleter(
        channel.resourceID(ch.key),
        taskClient.resourceID(task.key),
      );
      await openDelete(userClient, [ch]);
      await pickChoice(task.name, DELETE_TASK);
      await waitForDelete();
      (await findChoiceOf(task.name)).focus();
      await userEvent.keyboard("{Control>}{Enter}{/Control}");
      await screen.findByText(`Cannot delete channel ${ch.name}`);
      expect(screen.getByRole("dialog").contains(document.activeElement)).toBe(true);
    });

    it("focuses the pick of the first blocker when the records arrive", async () => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      const choice = await findChoiceOf(task.name);
      await waitFor(() => expect(document.activeElement).toBe(choice));
    });

    it("keeps the focus off Delete when nothing blocks the delete", async () => {
      const ch = await createVirtualChannel(client);
      await createAlarm(client, ch.key);
      await openDelete(client, [ch]);
      await waitForDelete();
      const del = findLastButton("Delete");
      const dialog = del.closest("dialog");
      assertDefined(dialog);
      await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true));
      await act(async () => {});
      expect(document.activeElement).not.toBe(del);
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
        expect(footerError()).toContain(reason);
        expect(dialog.textContent).not.toContain("[freighter]");
        expect(
          within(dialog).queryByRole("button", { name: /Try again/ }) != null,
        ).toBe(retry);
      },
    );

    it("names the role's limit when the delete touches a record it cannot see", async () => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      const userClient = await createDeleter(channel.resourceID(ch.key));
      await openDelete(userClient, [ch]);
      await screen.findByText("Failed to list the records that this delete touches");
      screen.getByText(
        "Your role cannot see a record that this delete touches. Ask an admin for " +
          "access, then try again.",
      );
      expect(screen.getByRole("dialog").textContent).not.toContain(task.key);
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
    });

    it("clears a failed first plan on Try again, plans again, and deletes", async () => {
      const ch = await createVirtualChannel(client);
      const { userClient, revoke, grant } = await createRevocable(
        channel.resourceID(ch.key),
      );
      const item = await findDeleteItem(userClient, [ch]);
      // The plan needs retrieve on the channel, so losing it fails the plan.
      await revoke();
      fireEvent.click(item);
      const failed = "Failed to list the records that this delete touches";
      await screen.findByText(failed);
      // The user can press Try again only once the dialog draws.
      await waitFor(() => expect(isModalDrawn()).toBe(true));
      expect(deleteEnabled()).toBe(false);
      await grant();
      const retry = findLastButton("Try again");
      retry.focus();
      fireEvent.click(retry);
      expect(screen.getByRole("dialog")).toHaveFocus();
      expect(screen.queryByText(failed)).toBeNull();
      expect(screen.queryByText(/Try again/)).toBeNull();
      await screen.findByText(NOTHING_ELSE);
      await clickDelete();
      await expectGone(async () => await client.channels.retrieve(ch.key));
    });

    it("lists the records after a Core that did not answer comes back, with the keyboard", async () => {
      const ch = await createVirtualChannel(client);
      let down = true;
      failRequests(client, (t) => down && t === "/impact/plan", new Unreachable());
      await openDelete(client, [ch]);
      const failed = "Failed to list the records that this delete touches";
      await screen.findByText(failed);
      expect(footerError()).toContain(failed);
      expect(footerError()).toContain("Check the connection to the Core");
      expect(screen.getByRole("dialog").textContent.split(failed)).toHaveLength(2);
      const retry = findLastButton("Try again");
      // Tab goes past Close to Try again.
      await userEvent.tab();
      await userEvent.tab();
      expect(retry).toHaveFocus();
      down = false;
      await userEvent.keyboard("{Enter}");
      await screen.findByText(NOTHING_ELSE);
      expect(screen.queryByText(failed)).toBeNull();
      expect(screen.getByRole("dialog")).toHaveFocus();
    });

    it("keeps the buttons whole under a long error in a narrow window", async () => {
      await setViewport(480, 700);
      const ch = await createVirtualChannel(client);
      failRequests(
        client,
        "/impact/plan",
        new ValidationError(`no channel is at "${"pressure_".repeat(120)}"`),
      );
      await openDelete(client, [ch]);
      await screen.findByText("Failed to delete channel");
      await waitFor(() => expect(isModalDrawn()).toBe(true));
      const surface = findSurface().getBoundingClientRect();
      const cancel = findLastButton("Cancel");
      const del = findLastButton("Delete");
      const error = getBySelector(document, ".console-impact__status");
      // The buttons take the line under the error, so its words stay whole.
      expect(error.getBoundingClientRect().bottom).toBeLessThanOrEqual(
        cancel.getBoundingClientRect().top,
      );
      expect(error.scrollWidth).toBe(error.clientWidth);
      // The words end on the content edge, as the buttons do.
      expect(error.getBoundingClientRect().left + error.clientWidth).toBeCloseTo(
        del.getBoundingClientRect().right,
        0,
      );
      for (const button of [cancel, del]) {
        expect(button.scrollWidth).toBeLessThanOrEqual(button.clientWidth);
        expect(button.getBoundingClientRect().right).toBeLessThan(surface.right);
        expect(button.getBoundingClientRect().bottom).toBeLessThan(surface.bottom);
      }
      expect(surface.bottom).toBeLessThanOrEqual(700);
    });

    it("holds a long error off the buttons beside it by the footer's inset", async () => {
      await setViewport(1000, 700);
      const ch = await createVirtualChannel(client);
      failRequests(
        client,
        "/impact/plan",
        new ValidationError(`no channel is at "${"pressure_".repeat(40)}"`),
      );
      await openDelete(client, [ch]);
      await screen.findByText("Failed to delete channel");
      await waitFor(() => expect(isModalDrawn()).toBe(true));
      const error = getBySelector(document, ".console-impact__status");
      const inset = Number.parseFloat(
        getComputedStyle(getBySelector(document, ".console-impact__footer"))
          .paddingBottom,
      );
      expect(
        findLastButton("Cancel").getBoundingClientRect().left -
          error.getBoundingClientRect().right,
      ).toBeCloseTo(inset, 0);
    });

    it("keeps the records listed when a plan after a pick fails", async () => {
      const ch = await createVirtualChannel(client);
      const task = await createReadTask(client, [ch.key]);
      const { userClient, revoke, grant } = await createRevocable(
        channel.resourceID(ch.key),
        taskClient.resourceID(task.key),
      );
      await openDelete(userClient, [ch]);
      await findChoiceOf(task.name);
      await waitForDelete();
      // The plan needs retrieve on the channel, so losing it fails the next plan.
      await revoke();
      await pickChoice(task.name, DELETE_TASK);
      await screen.findByText(UPDATE_FAILED);
      expect(footerError()).toContain(UPDATE_FAILED);
      expect(deleteEnabled()).toBe(false);
      await findChoiceOf(task.name);
      await grant();
      fireEvent.click(findLastButton("Try again"));
      await waitFor(() => expect(screen.queryByText(UPDATE_FAILED)).toBeNull());
      await waitFor(() => expect(deleteEnabled()).toBe(true));
      expect(await findChoiceOf(task.name)).toHaveAccessibleName(
        `${task.name} ${DELETE_TASK}`,
      );
    });
  });
});
