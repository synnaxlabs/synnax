// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import { createMaster, createSlave } from "@/feature/ethercat/testutil";
import { CaptureStatuses, createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const Listener = (): null => {
  EtherCAT.Slave.useListenForChanges();
  return null;
};

const renderListener = async (): Promise<{
  statuses: () => Status.NotificationSpec[];
}> => {
  const { wrapper } = await createConsoleWrapper({ client });
  let latest: Status.NotificationSpec[] = [];
  render(
    <>
      <Listener />
      <CaptureStatuses onStatuses={(s) => (latest = s)} />
    </>,
    { wrapper },
  );
  return { statuses: () => latest };
};

const setIdentifier = async (key: ethercat.slave.Key, identifier: string) =>
  await client.ethercat.slaves.dispatch(
    key,
    ethercat.slave.set({ path: ["identifier"], value: identifier }),
  );

describe("EtherCAT.Slave.useListenForChanges", async () => {
  const rack = await client.racks.create({ name: uniqueName("ethercat_rack") });
  const master = await createMaster(client, rack.key);
  const named = (name: string) => (s: Status.NotificationSpec) => s.name === name;

  it("should notify once when an unconfigured slave connects", async () => {
    const { statuses } = await renderListener();
    const slave = await createSlave(client, master);
    await waitFor(() => expect(statuses().find(named(slave.name))).toBeDefined());
    await client.ethercat.slaves.dispatch(
      slave.key,
      ethercat.slave.set({ path: ["disabled"], value: true }),
    );
    const other = await createSlave(client, master);
    await waitFor(() => expect(statuses().find(named(other.name))).toBeDefined());
    const first = statuses().find(named(slave.name));
    expect(first?.count).toBe(1);
    expect(first?.message).toBe("EtherCAT slave connected");
  });

  it("should not notify for a slave that has an identifier", async () => {
    const configured = await createSlave(client, master);
    await setIdentifier(configured.key, "dev1");
    const { statuses } = await renderListener();
    await client.ethercat.slaves.dispatch(
      configured.key,
      ethercat.slave.set({ path: ["disabled"], value: true }),
    );
    const slave = await createSlave(client, master);
    await waitFor(() => expect(statuses().find(named(slave.name))).toBeDefined());
    expect(statuses().find(named(configured.name))).toBeUndefined();
  });

  describe("NOTIFICATION_RULE.inUse", () => {
    const inUse = async (key: string) =>
      await EtherCAT.Slave.NOTIFICATION_RULE.inUse?.({ client, key });

    it("should count a slave with an identifier as in use", async () => {
      const slave = await createSlave(client, master);
      await setIdentifier(slave.key, "dev1");
      expect(await inUse(slave.key)).toBe(true);
    });

    it("should not count a slave without an identifier as in use", async () => {
      const slave = await createSlave(client, master);
      expect(await inUse(slave.key)).toBe(false);
    });

    it("should not count a missing slave as in use", async () => {
      expect(await inUse(uuid.create())).toBe(false);
    });
  });
});
