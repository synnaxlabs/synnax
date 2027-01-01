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
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import {
  createBusSlave,
  createMaster,
  createSlave,
  STATUS_ENTRY,
} from "@/feature/ethercat/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("EtherCAT slave queries", async () => {
  const rack = await client.racks.create({ name: uniqueName("ethercat_rack") });
  const master = await createMaster(client, rack.key);

  it("should retrieve the slave with its status", async () => {
    const slave = await createSlave(client, master);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () => EtherCAT.Slave.useRetrieve({ key: slave.key }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.data?.name).toBe(slave.name));
    expect(result.current.data?.status?.owner).toEqual(
      ethercat.slave.resourceID(slave.key),
    );
  });

  it("should rename the slave and keep its other fields", async () => {
    const slave = await createSlave(client, master);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => EtherCAT.Slave.useRename(), { wrapper });
    const name = uniqueName("renamed");
    await act(async () => {
      await result.current.updateAsync({ key: slave.key, name });
    });
    const got = await client.ethercat.slaves.retrieve({ key: slave.key });
    expect(got.name).toBe(name);
    expect(got.serial).toBe(slave.serial);
  });

  it("should delete the slave and keep its master", async () => {
    const slave = await createSlave(client, master);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => EtherCAT.Slave.useDelete(), { wrapper });
    await act(async () => {
      await result.current.updateAsync(slave.key);
    });
    await expect(
      client.ethercat.slaves.retrieve({ where: { key: { eq: slave.key } } }),
    ).resolves.toEqual([]);
    expect((await client.ethercat.masters.retrieve({ key: master.key })).key).toBe(
      master.key,
    );
  });

  it("should replace the slave and need a restart of a task on its bus", async () => {
    const old = await createBusSlave(client, master);
    const next = await createBusSlave(client, master, { identifier: "", serial: 7 });
    const neighbor = await createBusSlave(client, master, {
      pdos: { inputs: [STATUS_ENTRY], outputs: [] },
    });
    const config = EtherCAT.Task.READ_SCHEMAS.config.parse({
      channels: [EtherCAT.Task.createEntryReadChannel(neighbor.key, STATUS_ENTRY)],
    });
    const name = uniqueName("ethercat_read");
    await rack.createTask({ name, type: EtherCAT.Task.READ_TYPE, config });
    const wrapper = await createAsyncSynnaxWrapper({ client });
    let restart: boolean | undefined;
    const { result } = renderHook(
      () =>
        EtherCAT.Slave.useReplace({
          afterSuccess: ({ data }) => {
            restart = data.restart;
          },
        }),
      { wrapper },
    );
    await act(async () => {
      await result.current.updateAsync({ key: old.key, replacement: next.key });
    });
    expect(restart).toBe(true);
    const got = await client.ethercat.slaves.retrieve({ key: old.key });
    expect({ name: got.name, serial: got.serial }).toEqual({
      name: old.name,
      serial: next.serial,
    });
  });
});
