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
import { act, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import { createMaster, createSlave } from "@/feature/ethercat/testutil";
import { Device } from "@/platform/device";
import { renderMenuItem } from "@/platform/device/testutil";
import { createResource, createSelection } from "@/platform/tree/testutil";

const client = createTestClient();

const ConfigureMenuItem = Device.createConfigureMenuItem(EtherCAT.Slave.ADAPTER);
const ChangeIdentifierMenuItem = Device.createChangeIdentifierMenuItem({
  adapter: EtherCAT.Slave.ADAPTER,
  icon: "Logo.EtherCAT",
});

describe("EtherCAT.Slave.ADAPTER", async () => {
  const rack = await client.racks.create({ name: uniqueName("ethercat_rack") });

  const renderItems = async (identifier: string): Promise<void> => {
    const slave = await createSlave(client, await createMaster(client, rack.key));
    if (identifier !== "")
      await client.ethercat.slaves.dispatch(
        slave.key,
        ethercat.slave.set({ path: ["identifier"], value: identifier }),
      );
    const selection = createSelection({
      ids: [createResource(ethercat.slave.resourceID(slave.key), slave.name).id],
    });
    await renderMenuItem(
      <>
        <ConfigureMenuItem onConfigure={vi.fn()} selection={selection} />
        <ChangeIdentifierMenuItem selection={selection} handleError={() => {}} />
      </>,
      { client },
    );
  };

  it("should offer to configure a slave without an identifier", async () => {
    await renderItems("");
    await screen.findByText("Configure");
    expect(screen.queryByText("Change identifier")).toBeNull();
  });

  it("should offer to change the identifier of a configured slave", async () => {
    await renderItems("dev1");
    await screen.findByText("Change identifier");
    expect(screen.queryByText("Configure")).toBeNull();
  });

  it("should suggest identifiers from the bus position of the slave", async () => {
    const master = await createMaster(client, rack.key);
    const first = await createSlave(client, master);
    const second = await createSlave(client, master);
    await client.ethercat.masters.dispatch(master.key, [
      ethercat.master.set({ path: ["slaves"], value: [first.key, second.key] }),
      ethercat.master.set({ path: ["network_name"], value: "Ethernet 2" }),
    ]);
    const Suggestions = () => {
      const slave = EtherCAT.Slave.ADAPTER.use(second.key);
      return <span>{slave.suggestIdentifiers("").join(",")}</span>;
    };
    await renderMenuItem(<Suggestions />, { client });
    await screen.findByText("s1,slot1,e2_s1");
  });

  it("should save the name and identifier and keep the other fields", async () => {
    const slave = await createSlave(client, await createMaster(client, rack.key));
    let save: ReturnType<typeof EtherCAT.Slave.ADAPTER.useSave> | undefined;
    const Save = () => {
      save = EtherCAT.Slave.ADAPTER.useSave();
      return null;
    };
    await renderMenuItem(<Save />, { client });
    await act(async () => {
      await save?.updateAsync({ key: slave.key, name: "Inlet", identifier: "inlet" });
    });
    await waitFor(async () => {
      const got = await client.ethercat.slaves.retrieve({ key: slave.key });
      expect(got.name).toBe("Inlet");
      expect(got.identifier).toBe("inlet");
      expect(got.serial).toBe(slave.serial);
    });
  });
});
