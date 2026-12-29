// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type link, status, type task, TimeStamp, user } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestUser,
  newStoredChannel,
  testCoreAddress,
} from "@synnaxlabs/client/testutil";
import { TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { assert, beforeAll, describe, expect, it } from "vitest";

import { CoreLink } from "@/feature/core-link";
import {
  awaitEditableForm,
  clickDeploy,
  deployAndAwaitTask,
  preloadForms,
  renderTaskFormTab,
} from "@/platform/task/testutil";
import { Session } from "@/session";
import { createCore } from "@/session/core/testutil";
import { findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

await preloadForms(CoreLink.Task.FORMS);

/** Links the test Core to itself, so it is also the Core that gets the copy. */
const linkToItself = async (): Promise<link.Link> => {
  const [role] = await client.access.roles.retrieve({
    where: { name: { eq: "Engineer" } },
  });
  const { user: visitor } = await createTestUser(client, { role: role.key });
  const { token } = await client.auth.apiKeys.create({
    name: "Link",
    subject: user.resourceID(visitor.key),
  });
  const { key: secret } = await client.secrets.create({
    name: uniqueName("API key"),
    source: "stored",
    value: token,
  });
  return await client.links.create({
    name: uniqueName("Central"),
    route: {
      type: "dial",
      address: testCoreAddress(),
      transport: { type: "plaintext" },
    },
    secret,
  });
};

describe("Copy form", () => {
  let target: link.Link;

  beforeAll(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
    target = await linkToItself();
  });

  const createTask = async (
    sources: link.copy.Source[],
    to: link.Key = target.key,
    from: TimeStamp = TimeStamp.ZERO,
  ): Promise<task.Task<CoreLink.Task.CopySchemas>> =>
    await client.tasks.create(
      {
        name: "Copy to another Core",
        type: CoreLink.Task.COPY_TYPE,
        config: CoreLink.Task.COPY_SCHEMAS.config.parse({ link: to, sources, from }),
      },
      CoreLink.Task.COPY_SCHEMAS,
      { renameIfTaken: true },
    );

  const renderCopy = async (taskKey: task.Key) => {
    const rendered = await renderTaskFormTab(
      CoreLink.Task.FORMS[CoreLink.Task.COPY_TYPE],
      { client, taskKey },
    );
    await awaitEditableForm();
    return rendered;
  };

  it("should show the Core that gets the copy, what to copy, and the start", async () => {
    const { key } = await createTask([{ every: 1, excluded: false }]);
    await renderCopy(key);
    expect(await findDialogTriggerByText(target.name)).toBeTruthy();
    expect(await screen.findByRole("tree", { name: "What to copy" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "All stored data" })).toBeTruthy();
    expect(screen.queryByText("Progress")).toBeNull();
  });

  it("should store the choices and start", async () => {
    const ch = await newStoredChannel(client);
    const { key } = await createTask([
      { item: { type: "channel", channel: ch.key }, every: 10, excluded: false },
    ]);
    const { container } = await renderCopy(key);
    const before = TimeStamp.now();
    fireEvent.click(await screen.findByRole("button", { name: "A time" }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Deleted samples/ }));
    const { config, rack } = await deployAndAwaitTask(
      client,
      container,
      key,
      CoreLink.Task.COPY_SCHEMAS,
    );
    // The Core places the task on its own rack.
    const [own] = await client.racks.retrieve({ where: { embedded: { eq: true } } });
    expect(rack).toEqual(own.key);
    expect(config.keepsDeleted).toBe(true);
    expect(config.from.span(before).lessThan(TimeSpan.minutes(1))).toBe(true);
    expect(config.sources).toEqual([
      { item: { type: "channel", channel: ch.key }, every: 10, excluded: false },
    ]);
  });

  it("should show the stored start time", async () => {
    const from = new TimeStamp([2026, 3, 14], "UTC").add(TimeSpan.hours(12));
    const { key } = await createTask([{ every: 1, excluded: false }], target.key, from);
    await renderCopy(key);
    expect(await screen.findByText(/Mar 14/)).toBeTruthy();
  });

  it("should not start while nothing is selected", async () => {
    const { key } = await createTask([{ every: 1, excluded: true }]);
    const { container } = await renderCopy(key);
    await clickDeploy(container);
    expect(await screen.findByText("Choose something to copy")).toBeTruthy();
  });

  describe("progress", () => {
    const report = async (
      taskKey: task.Key,
      sent: TimeStamp,
      start: TimeStamp = TimeStamp.ZERO,
    ): Promise<void> => {
      const { clusterKey } = client.connection.status.details;
      await client.statuses.set(
        status.create<typeof link.copy.detailsZ>({
          key: `${CoreLink.Task.PROGRESS_KEY_PREFIX}${clusterKey}`,
          variant: "success",
          name: target.name,
          message: "Copying",
          description: "The other Core has a copy of 3 channels.",
          details: {
            task: taskKey,
            link: target.key,
            start,
            positions: [
              { sent: start, channels: [1] },
              { sent, channels: [2, 3] },
            ],
            fills: [],
            deleted: [],
            deletes: [],
          },
        }),
      );
    };

    it("should show how far the copy is", async () => {
      const { key } = await createTask([{ every: 1, excluded: false }]);
      await report(key, TimeStamp.now().sub(TimeSpan.minutes(5)));
      await renderCopy(key);
      expect(
        await screen.findByText("The other Core has a copy of 3 channels."),
      ).toBeTruthy();
      await waitFor(() =>
        expect(screen.getByText(/Newest value copied/).textContent).toMatch(/5 ?m/),
      );
    });

    it("should name no newest value while nothing is copied from the start on", async () => {
      const { key } = await createTask([{ every: 1, excluded: false }]);
      const start = TimeStamp.now().sub(TimeSpan.minutes(5));
      await report(key, start, start);
      await renderCopy(key);
      await screen.findByText("The other Core has a copy of 3 channels.");
      expect(screen.queryByText(/Newest value copied/)).toBeNull();
    });

    it("should open the other Core in the browser when it is not in the list", async () => {
      const { key } = await createTask([{ every: 1, excluded: false }]);
      await report(key, TimeStamp.now());
      await renderCopy(key);
      const open = await screen.findByRole("link", { name: `Open ${target.name}` });
      const { host, port } = testCoreAddress();
      expect(open.getAttribute("href")).toEqual(`http://${host}:${port}`);
    });

    it("should open the other Core here when it is in the list", async () => {
      const { key } = await createTask([{ every: 1, excluded: false }]);
      await report(key, TimeStamp.now());
      const { store } = await renderCopy(key);
      const there = createCore("Central");
      const { clusterKey } = client.connection.status.details;
      act(() => {
        store.dispatch(Session.Core.set(there));
        // A saved Core learns its cluster when it connects.
        store.dispatch(Session.Core.setClusterKey({ key: there.key, clusterKey }));
      });
      fireEvent.click(
        await screen.findByRole("button", { name: `Open ${target.name}` }),
      );
      expect(Session.Core.selectSelectedKey(store.getState())).toEqual(there.key);
    });

    it("should show how far the copy is while the link is down", async () => {
      const own = await linkToItself();
      const { key } = await createTask([{ every: 1, excluded: false }], own.key);
      await report(key, TimeStamp.now());
      await renderCopy(key);
      const name = `Open ${own.name}`;
      await screen.findByRole("link", { name });
      const { status: up } = await client.links.retrieve({
        key: own.key,
        includeStatus: true,
      });
      assert(up != null);
      await client.statuses.set({
        ...up,
        variant: "disabled",
        message: "Shut down",
        details: { ...up.details, state: "shut_down" },
      });
      await waitFor(() => expect(screen.queryByRole("link", { name })).toBeNull());
      screen.getByText("The other Core has a copy of 3 channels.");
    });

    it("should not show how far another task was", async () => {
      const other = await createTask([{ every: 1, excluded: false }]);
      const { key } = await createTask([{ every: 1, excluded: false }]);
      await report(other.key, TimeStamp.now());
      await renderCopy(key);
      await screen.findByRole("tree", { name: "What to copy" });
      expect(screen.queryByText("Progress")).toBeNull();
    });
  });
});
