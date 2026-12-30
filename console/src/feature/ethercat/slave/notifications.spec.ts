// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import {
  createIdentifier,
  createMaster,
  createReachedStatus,
  createSlave,
} from "@/feature/ethercat/testutil";
import { renderListener as renderDeviceListener } from "@/platform/device/testutil";

const client = createTestClient();
// Writes slaves as the Driver does, so the client under test receives them from the
// change stream.
const driver = createTestClient();

const renderListener = async (listening: Synnax = createTestClient()) =>
  await renderDeviceListener(
    EtherCAT.Slave.useListenForChanges,
    EtherCAT.Slave.ADAPTER.useFound,
    listening,
  );

const setIdentifier = async (key: ethercat.slave.Key, identifier: string) =>
  await driver.ethercat.slaves.dispatch(
    key,
    ethercat.slave.set({ path: ["identifier"], value: identifier }),
  );

describe("EtherCAT.Slave.useListenForChanges", async () => {
  const rack = await driver.racks.create({ name: uniqueName("ethercat_rack") });
  const master = await createMaster(driver, rack.key);
  const named = (name: string) => (s: Status.NotificationSpec) => s.name === name;

  it("should notify once when an unconfigured slave connects", async () => {
    const { statuses } = await renderListener();
    const slave = await createSlave(driver, master);
    await waitFor(() => expect(statuses().find(named(slave.name))).toBeDefined());
    await driver.ethercat.slaves.dispatch(
      slave.key,
      ethercat.slave.set({ path: ["disabled"], value: true }),
    );
    const other = await createSlave(driver, master);
    await waitFor(() => expect(statuses().find(named(other.name))).toBeDefined());
    const first = statuses().find(named(slave.name));
    expect(first?.count).toBe(1);
    expect(first?.message).toBe("EtherCAT slave connected");
  });

  it("should not notify for a slave that a fetch reads into the cache", async () => {
    const slave = await createSlave(driver, master);
    const fresh = createTestClient();
    const { statuses } = await renderListener(fresh);
    await fresh.ethercat.slaves.retrieve({ key: slave.key });
    const other = await createSlave(driver, master);
    await waitFor(() => expect(statuses().find(named(other.name))).toBeDefined());
    expect(statuses().find(named(slave.name))).toBeUndefined();
  });

  it("should not notify for a stream edit of a slave that a fetch read", async () => {
    const slave = await createSlave(driver, master);
    const fresh = createTestClient();
    const { statuses } = await renderListener(fresh);
    await fresh.ethercat.slaves.retrieve({ key: slave.key });
    await driver.ethercat.slaves.dispatch(
      slave.key,
      ethercat.slave.set({ path: ["disabled"], value: true }),
    );
    const other = await createSlave(driver, master);
    await waitFor(() => expect(statuses().find(named(other.name))).toBeDefined());
    expect(statuses().find(named(slave.name))).toBeUndefined();
  });

  it("should not notify for a slave that this client writes", async () => {
    const { statuses } = await renderListener(client);
    const own = await createSlave(client, master);
    const other = await createSlave(driver, master);
    await waitFor(() => expect(statuses().find(named(other.name))).toBeDefined());
    expect(statuses().find(named(own.name))).toBeUndefined();
  });

  it("should not notify for a slave that has an identifier", async () => {
    const configured = await createSlave(driver, master);
    await setIdentifier(configured.key, "dev1");
    const { statuses } = await renderListener();
    await driver.ethercat.slaves.dispatch(
      configured.key,
      ethercat.slave.set({ path: ["disabled"], value: true }),
    );
    const slave = await createSlave(driver, master);
    await waitFor(() => expect(statuses().find(named(slave.name))).toBeDefined());
    expect(statuses().find(named(configured.name))).toBeUndefined();
  });

  it("should not notify for a slave that could replace only a disabled one", async () => {
    const createPair = async () => {
      const bus = await createMaster(driver, rack.key);
      const old = await createSlave(driver, bus);
      await setIdentifier(old.key, createIdentifier());
      const next = await createSlave(driver, bus);
      await createReachedStatus(driver, next);
      return { old, next };
    };
    const off = await createPair();
    await driver.ethercat.slaves.dispatch(
      off.old.key,
      ethercat.slave.set({ path: ["disabled"], value: true }),
    );
    const on = await createPair();
    const { statuses } = await renderListener();
    await waitFor(() => expect(statuses().find(named(on.next.name))).toBeDefined());
    expect(statuses().find(named(off.next.name))).toBeUndefined();
  });

  describe("NOTIFICATION_RULE.inUse", () => {
    const inUse = async (key: string) =>
      await EtherCAT.Slave.NOTIFICATION_RULE.inUse?.({ client: driver, key });

    it("should count a slave with an identifier as in use", async () => {
      const slave = await createSlave(driver, master);
      await setIdentifier(slave.key, "dev1");
      expect(await inUse(slave.key)).toBe(true);
    });

    it("should not count a slave without an identifier as in use", async () => {
      const slave = await createSlave(driver, master);
      expect(await inUse(slave.key)).toBe(false);
    });

    it("should not count a missing slave as in use", async () => {
      expect(await inUse(uuid.create())).toBe(false);
    });
  });
});
