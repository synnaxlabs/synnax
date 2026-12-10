// Copyright 2026 Synnax Labs, Inc.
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

import { createTestDevice } from "@/platform/device/testutil";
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

// An OPC UA read config names a typed server, so the device shares its key with one.
const createServerDevice = async (opts: { make?: string } = {}) => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  const key = uuid.create();
  await client.opcua.servers.create({
    key,
    rack: rack.key,
    name: uniqueName("server"),
    connection: { endpoint: "opc.tcp://localhost:4840" },
  });
  return await createTestDevice(client, { ...opts, key, rack: rack.key });
};

const setup = async (useCreate: Task.UseCreate = useCreateTest) => {
  const store = await createTestStore();
  const { wrapper } = await createConsoleWrapper({ client, store });
  const created = await createSelectedPanel(store, client);
  const { result } = renderHook(() => useCreate(), { wrapper });
  return { created, result };
};

const createForMake = async (deviceMake: string, deviceKey?: string) => {
  const { created, result } = await setup(
    Task.createUseCreate({ getInitialValues, deviceMake }),
  );
  act(() => result.current({ deviceKey }));
  const key = await awaitTaskResourceTab(created);
  return await client.tasks.retrieve({ key, schemas });
};

describe("createUseCreate", () => {
  it("should create a draft row on the rack of its device and open its resource tab", async () => {
    const dev = await createServerDevice();
    const { created, result } = await setup();
    act(() => result.current({ deviceKey: dev.key }));
    const key = await awaitTaskResourceTab(created);
    const tsk = await client.tasks.retrieve({ key, schemas });
    expect(tsk.rack).toBe(dev.rack);
    expect(tsk.type).toBe(TYPE);
    expect(tsk.name).toBe("New Create Task");
    expect(tsk.config.device).toBe(dev.key);
  });

  it("should start on the only device of its make when no device is given", async () => {
    const make = uniqueName("make");
    const dev = await createServerDevice({ make });
    const tsk = await createForMake(make);
    expect(tsk.config.device).toBe(dev.key);
  });

  it("should leave the device empty when several devices share its make", async () => {
    const make = uniqueName("make");
    await createTestDevice(client, { make });
    await createTestDevice(client, { make });
    const tsk = await createForMake(make);
    expect(tsk.config.device).toBeUndefined();
  });

  it("should leave the device empty when the only device of its make is not configured", async () => {
    const make = uniqueName("make");
    await createTestDevice(client, { make, configured: false });
    const tsk = await createForMake(make);
    expect(tsk.config.device).toBeUndefined();
  });

  it("should keep a given device over the only device of its make", async () => {
    const make = uniqueName("make");
    await createTestDevice(client, { make });
    const given = await createServerDevice();
    const tsk = await createForMake(make, given.key);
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
    const dev = await createServerDevice();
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
