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
import { createMaster, createSlave } from "@/feature/ethercat/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("EtherCAT master queries", async () => {
  const rack = await client.racks.create({ name: uniqueName("ethercat_rack") });

  it("should retrieve the master with its status", async () => {
    const master = await createMaster(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () => EtherCAT.Master.useRetrieve({ key: master.key }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.data?.name).toBe(master.name));
    expect(result.current.data?.status?.owner).toEqual(
      ethercat.master.resourceID(master.key),
    );
  });

  it("should rename the master and keep its other fields", async () => {
    const master = await createMaster(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => EtherCAT.Master.useRename(), { wrapper });
    const name = uniqueName("renamed");
    await act(async () => {
      await result.current.updateAsync({ key: master.key, name });
    });
    const got = await client.ethercat.masters.retrieve({ key: master.key });
    expect(got.name).toBe(name);
    expect(got.interface).toBe(master.interface);
  });

  it("should delete the master and the slaves on its bus", async () => {
    const master = await createMaster(client, rack.key);
    const slave = await createSlave(client, master);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => EtherCAT.Master.useDelete(), { wrapper });
    await act(async () => {
      await result.current.updateAsync(master.key);
    });
    await expect(
      client.ethercat.masters.retrieve({ where: { key: { eq: master.key } } }),
    ).resolves.toEqual([]);
    await expect(
      client.ethercat.slaves.retrieve({ where: { key: { eq: slave.key } } }),
    ).resolves.toEqual([]);
  });
});
