// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, task } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
} from "@synnaxlabs/client/testutil";
import { Errors, Flux } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, screen, waitFor } from "@testing-library/react";
import type { ComponentType, FC } from "react";
import { assert, describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import { createBusSlave, createMaster } from "@/feature/ethercat/testutil";
import { HTTP } from "@/feature/http";
import { createHTTPServer } from "@/feature/http/testutil";
import { Task } from "@/feature/task";
import { Panel } from "@/platform/panel";
import type { Task as PTask } from "@/platform/task";
import {
  createTaskStatus,
  findListButton,
  renderTaskFormTab,
} from "@/platform/task/testutil";
import { countEditableText } from "@/testutil";

const client = createTestClient();

// The mosaic renders tab content inside a boundary, and the content's read
// throws there once the task is deleted.
const renderContent = async (
  taskKey: task.Key,
  FallbackComponent?: ComponentType<Errors.FallbackProps>,
): Promise<void> => {
  const TabContent: FC<PTask.FormTabProps> = () => (
    <Errors.SuspenseBoundary FallbackComponent={FallbackComponent}>
      <Task.TAB.Content />
    </Errors.SuspenseBoundary>
  );
  TabContent.displayName = "TabContent";
  await renderTaskFormTab(TabContent, {
    client,
    taskKey,
    // A spec that passes a fallback expects the boundary to catch.
    onCaughtError: FallbackComponent == null ? undefined : () => {},
  });
};

const TabName: FC<PTask.FormTabProps> = () => <Task.TAB.Name />;

describe("task tab", () => {
  it("should render the form editor matching the task row's type", async () => {
    const server = await createHTTPServer(client);
    const draft = await client.tasks.create({
      name: uniqueName("http"),
      type: HTTP.Task.READ_TYPE,
      config: { ...HTTP.Task.READ_SCHEMAS.config.parse({}), device: server.key },
    });
    await renderContent(draft.key);
    await findListButton("Add endpoint");
  });

  it("should show an error for a task type with no registered editor", async () => {
    const created = await client.tasks.create({
      name: uniqueName("rack_status"),
      type: "rack_status",
      config: {},
    });
    await renderContent(created.key);
    await screen.findByText("No editor for task type rack_status");
  });

  it("should render the task's name in the tab", async () => {
    const name = uniqueName("named");
    const created = await client.tasks.create({
      name,
      type: "rack_status",
      config: {},
    });
    await renderTaskFormTab(TabName, { client, taskKey: created.key });
    await screen.findByText(name);
  });

  it("should fade a task name too long for the tab", async () => {
    const name = uniqueName("named");
    const created = await client.tasks.create({
      name,
      type: "rack_status",
      config: {},
    });
    await renderTaskFormTab(TabName, { client, taskKey: created.key });
    const text = await screen.findByText(name);
    expect(text.className).toContain("lyra-text--overflow-fade");
  });

  it("should render the task's name as static text for an operator", async () => {
    const name = uniqueName("named");
    const created = await client.tasks.create({
      name,
      type: "rack_status",
      config: {},
    });
    const operator = await createTestClientWithRole(client, "Operator");
    const { tabKey } = await renderTaskFormTab(TabName, {
      client,
      as: operator,
      taskKey: created.key,
    });
    await screen.findByText(name);
    await act(async () => {});
    expect(countEditableText(Panel.tabNameID(tabKey))).toEqual(0);
  });

  it("throws the deleted task to the tab's boundary while it is open", async () => {
    const name = uniqueName("doomed");
    const created = await client.tasks.create({
      name,
      type: "rack_status",
      config: {},
    });
    const DeletedProbe = ({ error }: Errors.FallbackProps) => (
      <div>{`deleted-${Flux.DeletedError.matches(error) ? error.corpseName : ""}`}</div>
    );
    DeletedProbe.displayName = "DeletedProbe";
    await renderContent(created.key, DeletedProbe);
    await screen.findByText("No editor for task type rack_status");
    await act(async () => {
      await client.tasks.delete(created.key);
    });
    expect(await screen.findByText(`deleted-${name}`)).toBeTruthy();
  });

  it("restores a deleted task under its original key", async () => {
    const { restore } = Task.TAB;
    assert(restore != null);
    const name = uniqueName("restorable");
    const created = await client.tasks.create({
      name,
      type: "rack_status",
      config: {},
    });
    await client.statuses.set(
      createTaskStatus({
        owner: task.resourceID(created.key),
        details: { running: true },
      }),
    );
    // Restore rebuilds from the corpse the cache holds, which exists only once
    // the client has seen the task live. The tab reads statuses, so the corpse
    // carries the running one the Driver last reported.
    await client.tasks.retrieve({ key: created.key, includeStatus: true });
    await client.tasks.delete(created.key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.tasks.watch(created.key).getCached())).toBe(
        true,
      ),
    );

    const project = await client.projects.create({
      name: uniqueName("proj"),
    });
    await restore({ client, project: project.key, resource: created.resourceID });

    // Read back through a second client: the restoring client write-throughs its own
    // cache, so retrieving on it would pass even if the Core never got it.
    const remote = createTestClient();
    const restored = await remote.tasks.retrieve({
      key: created.key,
      includeStatus: true,
    });
    expect(restored.name).toEqual(name);
    // The running instance died with the row, so core seeds the restored task as
    // never deployed instead of carrying the corpse's status forward.
    expect(restored.status?.variant).toEqual("disabled");
  });

  it("should number a restored task whose name another one took", async () => {
    const { restore } = Task.TAB;
    assert(restore != null);
    const draft = { name: uniqueName("taken"), type: "rack_status", config: {} };
    const { key, resourceID } = await client.tasks.create(draft);
    await client.tasks.retrieve({ key });
    await client.tasks.delete(key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.tasks.watch(key).getCached())).toBe(true),
    );
    await client.tasks.create(draft);
    const project = await client.projects.create({ name: uniqueName("proj") });
    await restore({ client, project: project.key, resource: resourceID });
    const restored = await createTestClient().tasks.retrieve({ key });
    expect(restored.name).toEqual(`${draft.name} (1)`);
  });

  describe("an EtherCAT task", () => {
    // Creates and deletes a read task that names a channel and a slave, then restores
    // it.
    const restoreReadTask = async (
      deleted: "none" | "channel" | "slave",
    ): Promise<task.Key> => {
      const { restore } = Task.TAB;
      assert(restore != null);
      const ch = await client.channels.create({
        name: uniqueName("owned"),
        dataType: "float32",
        virtual: true,
      });
      const rack = await client.racks.create({ name: uniqueName("ecat_rack") });
      const slave = await createBusSlave(client, await createMaster(client, rack.key));
      const created = await client.tasks.create({
        name: uniqueName("ethercat"),
        type: EtherCAT.Task.READ_TYPE,
        config: EtherCAT.Task.READ_SCHEMAS.config.parse({
          channels: [
            {
              ...EtherCAT.Task.createReadChannel([]),
              channel: ch.key,
              device: slave.key,
            },
          ],
        }),
      });
      await client.tasks.retrieve({ key: created.key });
      await client.tasks.delete(created.key);
      if (deleted === "channel") await client.channels.delete(ch.key);
      if (deleted === "slave") await client.ethercat.slaves.delete(slave.key);
      await waitFor(() =>
        expect(query.Deleted.matches(client.tasks.watch(created.key).getCached())).toBe(
          true,
        ),
      );
      const project = await client.projects.create({ name: uniqueName("proj") });
      await restore({ client, project: project.key, resource: created.resourceID });
      return created.key;
    };

    it("should restore a task whose channels and slaves exist", async () => {
      const key = await restoreReadTask("none");
      const restored = await createTestClient().tasks.retrieve({ key });
      expect(restored.type).toEqual(EtherCAT.Task.READ_TYPE);
    });

    it("should say why a task whose channels were deleted cannot restore", async () => {
      await expect(restoreReadTask("channel")).rejects.toThrow(
        "The task uses channels that were deleted. Create the task again.",
      );
    });

    it("should say why a task whose slave was deleted cannot restore", async () => {
      await expect(restoreReadTask("slave")).rejects.toThrow(
        "The task uses slaves that were deleted. Create the task again.",
      );
    });
  });
});
