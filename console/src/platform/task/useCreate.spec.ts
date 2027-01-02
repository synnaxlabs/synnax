// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { panel } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Task } from "@/platform/task";
import { awaitTaskResourceTab, createSelectedPanel } from "@/platform/task/testutil";
import { createConsoleWrapper, createTestStore } from "@/testutil";

const client = createTestClient();

const TYPE = "opc_read";

const schemas = {
  type: z.literal(TYPE),
  config: z.object({ device: z.string().optional() }),
  statusData: z.unknown(),
};

const getInitialValues: Task.GetInitialValues<typeof schemas> = ({ deviceKey }) => ({
  name: "New Create Task",
  type: TYPE,
  config: { device: deviceKey },
});

const useCreateTest = Task.createUseCreate({ getInitialValues });

// An OPC UA read config names a typed server, so the device is one.
const createServer = async () => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  return await client.opcua.servers.create({
    key: uuid.create(),
    rack: rack.key,
    name: uniqueName("server"),
    connection: { endpoint: "opc.tcp://localhost:4840" },
  });
};

const setup = async (useCreate: Task.UseCreate = useCreateTest) => {
  const store = await createTestStore();
  const { wrapper } = await createConsoleWrapper({ client, store });
  const created = await createSelectedPanel(store, client);
  const { result } = renderHook(() => useCreate(), { wrapper });
  return { created, result };
};

const createFromList = async (
  devices: Array<{ key: string; project?: string; configured: boolean }>,
  deviceKey?: string,
) => {
  const { created, result } = await setup(
    Task.createUseCreate({
      getInitialValues,
      retrieveDevices: async () => await Promise.resolve(devices),
    }),
  );
  act(() => result.current({ deviceKey }));
  const key = await awaitTaskResourceTab(created);
  return await client.tasks.retrieve({ key, schemas });
};

describe("createUseCreate", () => {
  it("should create a draft row on the rack of its device and open its resource tab", async () => {
    const dev = await createServer();
    const { created, result } = await setup();
    act(() => result.current({ deviceKey: dev.key }));
    const key = await awaitTaskResourceTab(created);
    const tsk = await client.tasks.retrieve({ key, schemas });
    expect(tsk.rack).toBe(dev.rack);
    expect(tsk.type).toBe(TYPE);
    expect(tsk.name).toMatch(/^New Create Task( \(\d+\))?$/);
    expect(tsk.config.device).toBe(dev.key);
  });

  it("should start on the only device it lists when no device is given", async () => {
    const server = await createServer();
    const tsk = await createFromList([{ key: server.key, configured: true }]);
    expect(tsk.config.device).toBe(server.key);
  });

  it("should start on the only global device, since the task is global", async () => {
    const server = await createServer();
    const tsk = await createFromList([
      { key: uuid.create(), project: uuid.create(), configured: true },
      { key: server.key, configured: true },
    ]);
    expect(tsk.config.device).toBe(server.key);
  });

  it("should leave the device empty when a project holds the only one", async () => {
    const tsk = await createFromList([
      { key: uuid.create(), project: uuid.create(), configured: true },
    ]);
    expect(tsk.config.device).toBeUndefined();
  });

  it("should leave the device empty when it lists several devices", async () => {
    const tsk = await createFromList([
      { key: uuid.create(), configured: true },
      { key: uuid.create(), configured: true },
    ]);
    expect(tsk.config.device).toBeUndefined();
  });

  it("should leave the device empty when the only device it lists is not configured", async () => {
    const tsk = await createFromList([{ key: uuid.create(), configured: false }]);
    expect(tsk.config.device).toBeUndefined();
  });

  it("should keep a given device over the only device it lists", async () => {
    const given = await createServer();
    const tsk = await createFromList(
      [{ key: uuid.create(), configured: true }],
      given.key,
    );
    expect(tsk.config.device).toBe(given.key);
  });

  it("should honor an explicit rack", async () => {
    const rack = await client.racks.create({ name: uniqueName("rack") });
    const { created, result } = await setup();
    act(() => result.current({ rackKey: rack.key }));
    const key = await awaitTaskResourceTab(created);
    const tsk = await client.tasks.retrieve({ key, schemas });
    expect(tsk.rack).toBe(rack.key);
  });

  it("should pass an explicit config through to getInitialValues", async () => {
    const useCreateFromConfig = Task.createUseCreate<typeof schemas>({
      getInitialValues: ({ config }) => ({
        name: "Config Create Task",
        type: TYPE,
        config: config as z.infer<(typeof schemas)["config"]>,
      }),
    });
    const dev = await createServer();
    const store = await createTestStore();
    const { wrapper } = await createConsoleWrapper({ client, store });
    const created = await createSelectedPanel(store, client);
    const { result } = renderHook(() => useCreateFromConfig(), { wrapper });
    act(() => result.current({ config: { device: dev.key } }));
    const key = await awaitTaskResourceTab(created);
    const tsk = await client.tasks.retrieve({ key, schemas });
    expect(tsk.config.device).toBe(dev.key);
  });

  it("should replace the tab whose key it is given instead of opening a new one", async () => {
    const seedTab: panel.Tab = {
      variant: "view",
      key: uuid.create(),
      type: "seed",
    };
    const store = await createTestStore();
    const { wrapper } = await createConsoleWrapper({ client, store });
    const created = await createSelectedPanel(store, client, [seedTab]);
    const { result } = renderHook(() => useCreateTest({ tabKey: seedTab.key }), {
      wrapper,
    });
    act(() => result.current());
    await awaitTaskResourceTab(created);
    const doc = await client.panels.retrieve(created.panelKey);
    if (doc.root.variant !== "leaf") throw new Error("expected a single-leaf root");
    expect(doc.root.tabs).toHaveLength(1);
    expect(doc.root.tabs[0].key).toBe(seedTab.key);
    expect(doc.root.tabs[0].variant).toBe("resource");
  });

  it("should bind each minted hook to its own task type", async () => {
    const otherType = "opc_write";
    const useCreateOther = Task.createUseCreate({
      getInitialValues: () => ({
        name: "Other Create Task",
        type: otherType,
        config: {},
      }),
    });
    const store = await createTestStore();
    const { wrapper } = await createConsoleWrapper({ client, store });
    const created = await createSelectedPanel(store, client);
    const { result } = renderHook(() => useCreateOther(), { wrapper });
    act(() => result.current());
    const key = await awaitTaskResourceTab(created);
    const tsk = await client.tasks.retrieve({ key });
    expect(tsk.type).toBe(otherType);
  });
});
