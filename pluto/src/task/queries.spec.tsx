// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { access, framer, type rack, status, task, user } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  holdRequests,
} from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { deep, id, map } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, render, renderHook, screen, waitFor } from "@testing-library/react";
import { type PropsWithChildren, type ReactElement, useEffect } from "react";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

import { Task } from "@/task";
import {
  createAsyncSynnaxWrapper,
  expectRename,
  renderHookSuspended,
} from "@/testutil";

const client = createTestClient();

// A routing key is the key of a secret, which must exist when a config names it.
const createRoutingKey = async (): Promise<string> =>
  (
    await client.secrets.create({
      name: `Routing key ${id.create()}`,
      source: "stored",
      value: "rk",
    })
  ).key;
const ROUTING_KEY = await createRoutingKey();
const OTHER_ROUTING_KEY = await createRoutingKey();

describe("queries", () => {
  let wrapper: React.FC<PropsWithChildren>;

  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  describe("useList", () => {
    const setStatus = async (key: task.Key) =>
      await client.statuses.set(
        status.create<task.StatusDetailsZodObject>({
          owner: task.resourceID(key),
          variant: "error",
          message: "Task failed",
          details: { running: false, cmd: "", configHash: "", data: {} },
        }),
      );

    it("should render again only the item whose task status changed", async () => {
      const rack = await client.racks.create({ name: "renderRack" });
      const [a, b] = await Promise.all([
        rack.createTask({
          name: `a ${id.create()}`,
          type: "pagerduty_alert",
          config: {},
        }),
        rack.createTask({
          name: `b ${id.create()}`,
          type: "pagerduty_alert",
          config: {},
        }),
      ]);
      const renders = new Map<task.Key, number>();
      const Item = ({ itemKey }: { itemKey: task.Key }): ReactElement => {
        const t = List.useItem<task.Key, task.Task>(itemKey);
        map.increment(renders, itemKey);
        return <span>{`${t?.name} ${t?.status?.variant ?? "none"}`}</span>;
      };
      const renderItem = ({ key }: { key: task.Key }) => (
        <Item key={key} itemKey={key} />
      );
      const Tasks = (): ReactElement => {
        const { data, getItem, subscribe, more } = Task.useList({
          query: { where: { rack: { eq: rack.key } } },
        });
        useEffect(more, [more]);
        return (
          <List.Frame data={data} getItem={getItem} subscribe={subscribe}>
            <List.Scroll>
              <List.Items<task.Key>>{renderItem}</List.Items>
            </List.Scroll>
          </List.Frame>
        );
      };
      render(<Tasks />, { wrapper });
      await screen.findByText(/^b /);
      const rendersOfB = renders.get(b.key);
      await setStatus(a.key);
      await screen.findByText(`${a.name} error`);
      expect(renders.get(b.key)).toBe(rendersOfB);
    });

    it("should read the shown records while a search has no answer", async () => {
      const rack = await client.racks.create({ name: "searchRack" });
      const name = `shown ${id.create()}`;
      const t = await rack.createTask({
        name,
        type: "pagerduty_alert",
        config: {},
      });
      await setStatus(t.key);
      const { result } = renderHook(
        () =>
          Task.useList({
            query: { where: { rack: { eq: rack.key } } },
            searchDebounce: 0,
          }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => expect(result.current.data).toEqual([t.key]));
      const shown = result.current.getItem(t.key);
      expect(shown?.status?.variant).toEqual("error");
      holdRequests(client, "/task/retrieve");
      act(() => result.current.search(name));
      await waitFor(() => expect(result.current.variant).toEqual("loading"));
      expect(result.current.data).toEqual([t.key]);
      expect(result.current.getItem(t.key)).toBe(shown);
    });

    it("should leave out internal tasks unless the query sets where.internal", async () => {
      const rack = await client.racks.create({ name: "testRack" });
      const [visible, internal] = await Promise.all([
        rack.createTask({
          name: `visible ${id.create()}`,
          type: "pagerduty_alert",
          config: {},
        }),
        rack.createTask({
          name: "internal",
          type: "pagerduty_alert",
          config: {},
          internal: true,
        }),
      ]);
      const { result } = renderHook(
        () => ({
          visible: Task.useList({ query: { where: { rack: { eq: rack.key } } } }),
          internal: Task.useList({
            query: { where: { rack: { eq: rack.key }, internal: { eq: true } } },
          }),
        }),
        { wrapper },
      );
      act(() => {
        result.current.visible.more();
        result.current.internal.more();
      });
      await waitFor(() => {
        expect(result.current.visible.data).toEqual([visible.key]);
        expect(result.current.internal.data).toEqual([internal.key]);
      });
    });

    it("should update the status of a task in the list", async () => {
      const rack = await client.racks.create({ name: "testRack" });
      const t = await rack.createTask({
        name: `statusTask ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });
      const { result } = renderHook(
        () => Task.useList({ query: { where: { rack: { eq: rack.key } } } }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => expect(result.current.data).toEqual([t.key]));
      await setStatus(t.key);
      await waitFor(() =>
        expect(result.current.getItem(t.key)?.status?.variant).toEqual("error"),
      );
    });

    it("should read the status of a task outside the list", async () => {
      const rack = await client.racks.create({ name: "testRack" });
      const t = await rack.createTask({
        name: `statusTask ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });
      await setStatus(t.key);
      const missing = id.create();
      const { result } = renderHook(
        () => Task.useList({ query: { where: { name: { eq: missing } } } }),
        { wrapper },
      );
      const callback = vi.fn();
      const release = result.current.subscribe(callback, t.key);
      await waitFor(() => expect(callback).toHaveBeenCalled());
      expect(result.current.getItem(t.key)?.status?.variant).toEqual("error");
      release();
    });
  });

  describe("use", () => {
    it("should retrieve a task by key", async () => {
      const rack = await client.racks.create({
        name: "retrieveRack",
      });
      const testTask = await rack.createTask({
        name: `retrieve_test ${id.create()}`,
        type: "pagerduty_alert",
        config: { routingKey: ROUTING_KEY },
      });

      const { result } = await renderHookSuspended(
        () => Task.use({ key: testTask.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(result.current).not.toBeNull());
      expect(result.current?.key).toEqual(testTask.key);
      expect(result.current?.name).toEqual(testTask.name);
      expect(result.current?.type).toEqual("pagerduty_alert");
      expect(result.current?.config).toMatchObject({ routingKey: ROUTING_KEY });
    });

    it("should retrieve task with status", async () => {
      const rack = await client.racks.create({
        name: "statusRack",
      });
      const testTask = await rack.createTask({
        name: `status_task ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });

      const taskStatus: task.Status = status.create<task.StatusDetailsZodObject>({
        owner: task.resourceID(testTask.key),
        variant: "success",
        message: "Task running",
        details: {
          running: true,
          cmd: "",
          configHash: "",
          data: {},
        },
      });

      await act(async () => {
        await client.statuses.set(taskStatus);
      });

      const { result } = await renderHookSuspended(
        () => Task.use({ key: testTask.key, includeStatus: true }),
        { wrapper },
      );
      await waitFor(() => {
        expect(result.current).not.toBeNull();
        expect(result.current?.status?.variant).toEqual("success");
        expect(result.current?.status?.message).toEqual("Task running");
      });
    });

    it("should update when task is renamed", async () => {
      const rack = await client.racks.create({
        name: "renameRack",
      });
      const testTask = await rack.createTask({
        name: `original_retrieve ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });

      await expectRename(
        Task,
        wrapper,
        testTask.key,
        testTask.name,
        `renamed_retrieve ${id.create()}`,
      );
    });

    it("should update when task status changes", async () => {
      const rack = await client.racks.create({
        name: "statusUpdateRack",
      });
      const testTask = await rack.createTask({
        name: `status_update_task ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });

      const { result } = await renderHookSuspended(
        () => Task.use({ key: testTask.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(result.current).not.toBeNull());

      const _errorStatusDetailsZ = task.statusDetailsZ(z.object({ error: z.string() }));
      const newStatus = status.create<typeof _errorStatusDetailsZ>({
        owner: task.resourceID(testTask.key),
        variant: "error",
        message: "Task failed",
        details: {
          running: false,
          cmd: "",
          configHash: "",
          data: { error: "Test error" },
        },
      });

      await act(async () => {
        await client.statuses.set(newStatus);
      });

      await waitFor(() => {
        expect(result.current?.status?.variant).toEqual("error");
        expect(result.current?.status?.message).toEqual("Task failed");
        expect(result.current?.status?.details.data).toEqual({
          error: "Test error",
        });
      });
    });

    it("should handle retrieval with schemas", async () => {
      const rack = await client.racks.create({
        name: "schemaRack",
      });
      const testTask = await rack.createTask({
        name: `schema_task ${id.create()}`,
        type: "pagerduty_alert",
        config: { routingKey: ROUTING_KEY, autoStart: true },
      });

      const schemas = {
        type: z.literal("pagerduty_alert"),
        config: z.object({
          routingKey: z.string(),
          autoStart: z.boolean(),
        }),
        statusData: z.any().optional(),
      };

      const { use } = Task.createRetrieve(schemas);

      const { result } = await renderHookSuspended(() => use({ key: testTask.key }), {
        wrapper,
      });
      await waitFor(() => expect(result.current).not.toBeNull());
      expect(result.current?.type).toEqual("pagerduty_alert");
      expect(result.current?.config.routingKey).toEqual(ROUTING_KEY);
      expect(result.current?.config.autoStart).toEqual(true);
    });
  });

  // Other consumers write untyped tasks into the client cache. A typed hook must parse
  // them, or a field the schema defaults and the Core does not store reads undefined.
  describe("untyped tasks in the cache", () => {
    const schemas = {
      type: z.literal("pagerduty_alert"),
      config: z.object({
        routingKey: z.string(),
        autoStart: z.boolean(),
        severity: z.string().default("critical"),
      }),
      statusData: z.any().optional(),
    };
    const createUntyped = async () => {
      const rack = await client.racks.create({ name: "untypedRack" });
      const created = await rack.createTask({
        name: `untyped_task ${id.create()}`,
        type: "pagerduty_alert",
        config: { routingKey: ROUTING_KEY, autoStart: true },
      });
      await client.tasks.retrieve(created.key);
      return created;
    };

    it("should fill schema defaults on a task cached untyped", async () => {
      const created = await createUntyped();
      const { use } = Task.createRetrieve(schemas);
      const { result } = await renderHookSuspended(() => use({ key: created.key }), {
        wrapper,
      });
      await waitFor(() => expect(result.current?.config.severity).toBe("critical"));
      expect(result.current?.config.routingKey).toBe(ROUTING_KEY);
    });

    it("should keep schema defaults across an untyped streamed update", async () => {
      const created = await createUntyped();
      const { use } = Task.createRetrieve(schemas);
      const { result } = await renderHookSuspended(() => use({ key: created.key }), {
        wrapper,
      });
      await waitFor(() => expect(result.current?.config.severity).toBe("critical"));
      const name = `renamed_task ${id.create()}`;
      await act(async () => {
        await client.tasks.rename(created.key, name);
      });
      await waitFor(() => expect(result.current?.name).toBe(name));
      expect(result.current?.config.severity).toBe("critical");
    });
  });

  describe("useMultiple", () => {
    it("should add a task on the rack created after the query resolves", async () => {
      const rack = await client.racks.create({ name: "testRack" });
      const type = "pagerduty_alert";
      const first = await rack.createTask({
        name: `first ${id.create()}`,
        type,
        config: {},
      });
      const { result } = await renderHookSuspended(
        () =>
          Task.useMultiple({ where: { rack: { eq: rack.key }, type: { in: [type] } } }),
        { wrapper },
      );
      await waitFor(() =>
        expect(result.current?.map((t) => t.key)).toEqual([first.key]),
      );
      const second = await rack.createTask({
        name: `second ${id.create()}`,
        type,
        config: {},
      });
      await waitFor(() =>
        expect(result.current?.map((t) => t.key).sort()).toEqual(
          [first.key, second.key].sort(),
        ),
      );
    });
  });

  describe("useUpdateGranted", () => {
    const TYPE = "opc_scan";

    const createScanner = async () => {
      const rack = await client.racks.create({ name: "grantedRack" });
      const { key } = await rack.createTask({
        name: uniqueName("scanner"),
        type: TYPE,
        config: {},
      });
      return { key, rack: rack.key };
    };

    const renderGranted = async (rack: rack.Key, updatable?: task.Key) => {
      const limited = await createTestClientWithPolicy(client, [
        {
          name: "read",
          objects: [
            access.role.TYPE_RESOURCE_ID,
            access.policy.TYPE_RESOURCE_ID,
            framer.TYPE_RESOURCE_ID,
            status.TYPE_RESOURCE_ID,
            task.TYPE_RESOURCE_ID,
            user.TYPE_RESOURCE_ID,
          ],
          actions: ["retrieve"],
        },
        ...(updatable == null
          ? []
          : [
              {
                name: "update",
                objects: [task.resourceID(updatable)],
                actions: ["update" as const],
              },
            ]),
      ]);
      onTestFinished(async () => await limited.close());
      return renderHook(
        () => ({
          granted: Task.useUpdateGranted({ rack, type: TYPE }),
          tasks: Task.useResultMultiple({
            where: { rack: { eq: rack }, type: { eq: TYPE } },
          }).data,
        }),
        { wrapper: await createAsyncSynnaxWrapper({ client: limited }) },
      );
    };

    it("should allow a user who can update only the task of the rack", async () => {
      const scanner = await createScanner();
      const { result } = await renderGranted(scanner.rack, scanner.key);
      await waitFor(() => expect(result.current?.granted).toBe(true));
    });

    it("should refuse a user who can update only a task of another rack", async () => {
      const [scanner, other] = await Promise.all([createScanner(), createScanner()]);
      const { result } = await renderGranted(scanner.rack, other.key);
      await waitFor(() => expect(result.current?.tasks).toHaveLength(1));
      expect(result.current.granted).toBe(false);
    });

    it("should allow a user who can update all tasks when the rack has no such task", async () => {
      const { key } = await client.racks.create({ name: "emptyRack" });
      const { result } = renderHook(
        () => Task.useUpdateGranted({ rack: key, type: TYPE }),
        { wrapper },
      );
      await waitFor(() => expect(result.current).toBe(true));
    });
  });

  describe("useDelete", () => {
    /** Renders the task list of a rack next to a delete hook, and loads the list. */
    const renderListAndDelete = (rackKey: rack.Key) => {
      const { result } = renderHook(
        () => {
          const list = Task.useList({ query: { where: { rack: { eq: rackKey } } } });
          const del = Task.useDelete();
          return { list, del };
        },
        { wrapper },
      );
      act(() => result.current.list.more());
      return result;
    };

    it("should delete a single task", async () => {
      const rack = await client.racks.create({
        name: "deleteRack",
      });
      const testTask = await rack.createTask({
        name: `delete_single ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });

      const result = renderListAndDelete(rack.key);
      await waitFor(() => expect(result.current.list.data).toEqual([testTask.key]));

      await act(async () => {
        await result.current.del.updateAsync(testTask.key);
      });
      await waitFor(() => {
        expect(result.current.list.data).not.toContain(testTask.key);
      });
    });

    it("should delete multiple tasks", async () => {
      const rack = await client.racks.create({
        name: "deleteMultiRack",
      });
      const task1 = await rack.createTask({
        name: `delete_multi_1 ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });
      const task2 = await rack.createTask({
        name: `delete_multi_2 ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });

      const result = renderListAndDelete(rack.key);
      await waitFor(() => expect(result.current.list.data).toHaveLength(2));

      await act(async () => {
        await result.current.del.updateAsync([task1.key, task2.key]);
      });
      await waitFor(() => {
        expect(result.current.list.data).not.toContain(task1.key);
        expect(result.current.list.data).not.toContain(task2.key);
      });
    });
  });

  describe("createForm", async () => {
    const testRack = await client.racks.create({ name: "testRack" });
    const statusData = z.object({ errorCode: z.number().optional() });
    const schemas = {
      type: z.literal("pagerduty_alert"),
      config: z.object({ routingKey: z.string() }),
      statusData: statusData.nullish(),
    };
    const useForm = Task.createForm({ schemas });
    const path = deep.path<z.infer<Task.FormSchema<typeof schemas>>>();

    const createTask = async (): Promise<task.Task> =>
      await testRack.createTask({
        name: `form-${id.create()}`,
        type: "pagerduty_alert",
        config: { routingKey: ROUTING_KEY },
      });

    const renderForm = async (key: task.Key) =>
      await renderHookSuspended(() => useForm({ query: { key } }), { wrapper });

    it("should show the cached task", async () => {
      const t = await createTask();
      const { result } = await renderForm(t.key);
      expect(result.current.form.value()).toMatchObject({
        key: t.key,
        name: t.name,
        rack: testRack.key,
        type: "pagerduty_alert",
        config: { routingKey: ROUTING_KEY },
        configHash: t.configHash,
      });
    });

    it("should show the config hash of an edit once the Core applies it", async () => {
      const t = await createTask();
      const { result } = await renderForm(t.key);
      act(() => result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY));
      await act(async () => {
        expect(await result.current.flush()).toBe(true);
        await client.tasks.settled(t.key);
      });
      const stored = await createTestClient().tasks.retrieve(t.key);
      expect(stored.config).toMatchObject({ routingKey: OTHER_ROUTING_KEY });
      expect(stored.configHash).not.toBe(t.configHash);
      expect(result.current.form.get(path.configHash).value).toBe(stored.configHash);
    });

    it("should show a status update without touching a field", async () => {
      const t = await createTask();
      const { result } = await renderForm(t.key);
      const _errorStatusDetailsZ = task.statusDetailsZ(statusData);
      const taskStatus: task.Status = status.create<typeof _errorStatusDetailsZ>({
        owner: task.resourceID(t.key),
        variant: "error",
        message: "Task error",
        details: {
          running: false,
          cmd: "",
          configHash: "",
          data: { errorCode: 500 },
        },
      });
      await act(async () => {
        await client.statuses.set(taskStatus);
      });
      await waitFor(() => {
        const s = result.current.form.get(path.status).value;
        expect(s?.variant).toEqual("error");
        expect(s?.message).toEqual("Task error");
        expect(s?.details.data?.errorCode).toEqual(500);
      });
      expect(result.current.form.get(path.status).touched).toBe(false);
    });

    it("should show a name and config that another client sets", async () => {
      const t = await createTask();
      const { result } = await renderForm(t.key);
      const remote = createTestClient();
      await remote.tasks.retrieve(t.key);
      await act(async () => {
        await remote.tasks.dispatch(t.key, [
          task.set({ path: ["name"], value: "written" }),
          task.set({ path: ["config"], value: { routingKey: OTHER_ROUTING_KEY } }),
        ]);
      });
      await waitFor(() => {
        expect(result.current.form.get(path.name).value).toEqual("written");
        expect(result.current.form.get(path.config.routingKey).value).toEqual(
          OTHER_ROUTING_KEY,
        );
      });
      expect(result.current.form.get(path.name).touched).toBe(false);
    });

    it("should keep a local edit over a rename from another client", async () => {
      const t = await createTask();
      const { result } = await renderForm(t.key);
      // The edit sends once its coalesce window ends, which can come before the remote
      // write on a slow machine. The hold keeps the Core from applying it first.
      const { release } = holdRequests(client, "/task/dispatch");
      act(() => result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY));
      const name = `renamed ${id.create()}`;
      await act(async () => {
        await createTestClient().tasks.rename(t.key, name);
      });
      await waitFor(() =>
        expect(result.current.form.get(path.name).value).toEqual(name),
      );
      expect(result.current.form.get(path.config.routingKey).value).toEqual(
        OTHER_ROUTING_KEY,
      );
      release();
      await act(async () => expect(await result.current.flush()).toBe(true));
      const stored = await createTestClient().tasks.retrieve(t.key);
      expect(stored.name).toEqual(name);
      expect(stored.config).toMatchObject({ routingKey: OTHER_ROUTING_KEY });
    });
  });

  describe("useCommand", () => {
    it("should execute a command on a task", async () => {
      const type = "start";
      const args = { a: "dog" };
      const testRack = await client.racks.create({ name: "test" });
      const t = await testRack.createTask({
        name: `test ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);

      const { result } = renderHook(() => Task.useCommand(), { wrapper });

      await act(async () => {
        result.current.update([{ task: t.key, type, args }]);
      });

      await waitFor(async () => {
        const fr = await streamer.read();
        const sample = fr.at(-1)[task.COMMAND_CHANNEL_NAME];
        const parsed = task.commandZ.parse(sample);
        const stat: task.Status = status.create<task.StatusDetailsZodObject>({
          key: parsed.key,
          name: "Task Status",
          variant: "success",
          message: "Command executed successfully",
          details: {
            running: true,
            cmd: "",
            configHash: "",
            data: {},
          },
        });
        await client.statuses.set(stat);
      });
      streamer.close();
      await waitFor(async () => {
        expect(result.current.variant).toEqual("success");
        expect(result.current.status.message).toEqual("Sent task commands");
        expect(result.current.data).toHaveLength(1);
      });
    });
  });
});
