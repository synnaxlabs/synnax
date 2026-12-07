// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type bus, type icd, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Task } from "@/feature/task";
import { TCP } from "@/feature/tcp";
import { createServer } from "@/feature/tcp/testutil";
import { pickNewMessage } from "@/platform/icd/testutil";
import type { Notifications } from "@/platform/notifications";
import {
  awaitEditableForm,
  findListButton,
  preloadForms,
  renderTaskFormTab,
} from "@/platform/task/testutil";
import { Session } from "@/session";

const { FORMS, READ_SCHEMAS, READ_TYPE } = TCP.Task;

preloadForms(FORMS);

const client = createTestClient();

// The main window holds every task that the user made in use.
const RULES: Notifications.Rules = { task: Task.createNotificationRule([], []) };

const UNFIT = "Task cannot start";

const createDraft = async (name: string, device: string = ""): Promise<task.Task> =>
  await client.tasks.create(
    {
      name,
      type: READ_TYPE,
      config: READ_SCHEMAS.config.parse({ device, entries: [] }),
    },
    READ_SCHEMAS,
  );

const retrieveEntries = async (key: task.Key): Promise<bus.ReadEntry[]> =>
  (await client.tasks.retrieve({ key, schemas: READ_SCHEMAS })).config.entries;

/**
 * Renders the form of a new TCP read task in a focused window, with the notifications
 * of the main window. The form's tab shows when shown is true.
 * @returns the key and the name of the task, and every notification so far.
 */
const renderRead = async (shown: boolean) => {
  const focus = vi.spyOn(document, "hasFocus").mockReturnValue(true);
  onTestFinished(() => focus.mockRestore());
  const name = uniqueName("read task");
  const rack = await client.racks.create({ name: uniqueName("tcp_rack") });
  const draft = await createDraft(name, (await createServer(client, rack.key)).key);
  const notified: Status.NotificationSpec[] = [];
  const { store, panelKey, tabKey } = await renderTaskFormTab(FORMS[READ_TYPE], {
    taskKey: draft.key,
    forward: RULES,
    onStatuses: (next) => notified.push(...next),
  });
  if (shown)
    act(() => {
      store.dispatch(
        Session.Panel.internalSelectTab({ key: panelKey, tabKey, otherTabKeys: [] }),
      );
    });
  await awaitEditableForm();
  return { key: draft.key, name, notified };
};

/**
 * Waits until a problem of another task notifies. Its checks start after those of every
 * earlier problem, so the forwarder has acted on each of them.
 */
const settleProblems = async (notified: Status.NotificationSpec[]): Promise<void> => {
  const other = await createDraft(uniqueName("other task"));
  const { name } = await client.statuses.set({
    owner: task.resourceID(other.key),
    name: other.name,
    variant: "error",
    message: uniqueName("message"),
    time: TimeStamp.now(),
  });
  await waitFor(() =>
    expect(notified).toContainEqual(expect.objectContaining({ name })),
  );
};

describe("Task notification rule in a read task form", () => {
  it("should notify a problem that starts while the task's tab does not show", async () => {
    const { name, notified } = await renderRead(false);
    fireEvent.click(await findListButton("Add entry"));
    await waitFor(() =>
      expect(notified).toContainEqual(
        expect.objectContaining({ name, message: UNFIT }),
      ),
    );
  });

  it.each([
    ["New JSON message", "json"],
    ["New text message", "text"],
    ["New binary message", "binary"],
  ] as const)(
    "should not notify a problem while the task's tab shows, after %s",
    async (item, format: icd.Payload["format"]) => {
      const { key, name, notified } = await renderRead(true);
      fireEvent.click(await findListButton("Add entry"));
      const added = await waitFor(async () => {
        const [entry] = await retrieveEntries(key);
        if (entry == null) throw new Error("the task has no entry");
        return entry.messages[0].message;
      });
      await screen.findAllByText(UNFIT);
      await pickNewMessage("Message 1", item);
      await waitFor(async () => {
        const [entry] = await retrieveEntries(key);
        const { message } = entry.messages[0];
        expect(message).not.toBe(added);
        const { messages } = await client.icds.retrieve(entry.icd);
        expect(messages.find((m) => m.key === message)?.payload.format).toBe(format);
      });
      await settleProblems(notified);
      expect(notified).not.toContainEqual(expect.objectContaining({ name }));
    },
  );
});
