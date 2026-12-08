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
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import {
  createIdentifier,
  createMaster,
  createSlave,
} from "@/feature/ethercat/testutil";
import { Device } from "@/platform/device";
import { createTestDevice, renderMenuItem } from "@/platform/device/testutil";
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
    await screen.findByText("s2,slot2,e2_s2");
  });

  it("should save the name and identifier and keep the other fields", async () => {
    const identifier = createIdentifier();
    const slave = await createSlave(client, await createMaster(client, rack.key));
    let save: ReturnType<typeof EtherCAT.Slave.ADAPTER.useSave> | undefined;
    const Save = () => {
      save = EtherCAT.Slave.ADAPTER.useSave();
      return null;
    };
    await renderMenuItem(<Save />, { client });
    await act(async () => {
      await save?.updateAsync({ key: slave.key, name: "Inlet", identifier });
    });
    await waitFor(async () => {
      const got = await client.ethercat.slaves.retrieve({ key: slave.key });
      expect(got.name).toBe("Inlet");
      expect(got.identifier).toBe(identifier);
      expect(got.serial).toBe(slave.serial);
    });
  });

  it("should suggest nothing for a slave that is not in bus order", async () => {
    const slave = await createSlave(client, await createMaster(client, rack.key));
    const Location = () => {
      const { location, suggestIdentifiers } = EtherCAT.Slave.ADAPTER.use(slave.key);
      return (
        <span>{`location:${location};ideas:${suggestIdentifiers("").length}`}</span>
      );
    };
    await renderMenuItem(<Location />, { client });
    await screen.findByText("location:;ideas:0");
  });

  it("should change the identifier and keep the name", async () => {
    const identifier = createIdentifier();
    const slave = await createSlave(client, await createMaster(client, rack.key));
    let change:
      ReturnType<typeof EtherCAT.Slave.ADAPTER.useChangeIdentifier> | undefined;
    const Change = () => {
      change = EtherCAT.Slave.ADAPTER.useChangeIdentifier();
      return null;
    };
    await renderMenuItem(<Change />, { client });
    await act(async () => {
      await change?.updateAsync({ key: slave.key, identifier });
    });
    await waitFor(async () => {
      const got = await client.ethercat.slaves.retrieve({ key: slave.key });
      expect(got.identifier).toBe(identifier);
      expect(got.name).toBe(slave.name);
    });
  });

  describe("identifier clash", () => {
    const createTaken = async (): Promise<string> => {
      const identifier = createIdentifier();
      const slave = await createSlave(client, await createMaster(client, rack.key));
      await client.ethercat.slaves.dispatch(
        slave.key,
        ethercat.slave.set({ path: ["identifier"], value: identifier }),
      );
      return identifier;
    };

    it("should reject a save with an identifier that another slave has", async () => {
      const identifier = await createTaken();
      const slave = await createSlave(client, await createMaster(client, rack.key));
      let save: ReturnType<typeof EtherCAT.Slave.ADAPTER.useSave> | undefined;
      const Save = () => {
        save = EtherCAT.Slave.ADAPTER.useSave();
        return null;
      };
      await renderMenuItem(<Save />, { client });
      await act(async () => {
        expect(
          await save?.updateAsync({ key: slave.key, name: "Inlet", identifier }),
        ).toBe(false);
      });
      expect(save?.status.description).toMatch(/same channel names/);
      expect(
        (await client.ethercat.slaves.retrieve({ key: slave.key })).identifier,
      ).toBe("");
    });

    it("should reject an identifier that a device of another make has", async () => {
      const identifier = createIdentifier();
      await createTestDevice(client, { properties: { identifier } });
      const slave = await createSlave(client, await createMaster(client, rack.key));
      let change:
        ReturnType<typeof EtherCAT.Slave.ADAPTER.useChangeIdentifier> | undefined;
      const Change = () => {
        change = EtherCAT.Slave.ADAPTER.useChangeIdentifier();
        return null;
      };
      await renderMenuItem(<Change />, { client });
      await act(async () => {
        expect(await change?.updateAsync({ key: slave.key, identifier })).toBe(false);
      });
      expect(change?.status.description).toMatch(/same channel names/);
    });

    it("should reject an identifier that a typed NI device has", async () => {
      const identifier = createIdentifier();
      await client.ni.devices.create({
        rack: rack.key,
        name: uniqueName("ni_dev"),
        resourceName: id.create(),
        model: "PXIe-4300",
        identifier,
      });
      const slave = await createSlave(client, await createMaster(client, rack.key));
      let change:
        ReturnType<typeof EtherCAT.Slave.ADAPTER.useChangeIdentifier> | undefined;
      const Change = () => {
        change = EtherCAT.Slave.ADAPTER.useChangeIdentifier();
        return null;
      };
      await renderMenuItem(<Change />, { client });
      await act(async () => {
        expect(await change?.updateAsync({ key: slave.key, identifier })).toBe(false);
      });
      expect(change?.status.description).toMatch(/same channel names/);
    });

    it("should reject an identifier change that another slave has", async () => {
      const identifier = await createTaken();
      const slave = await createSlave(client, await createMaster(client, rack.key));
      let change:
        ReturnType<typeof EtherCAT.Slave.ADAPTER.useChangeIdentifier> | undefined;
      const Change = () => {
        change = EtherCAT.Slave.ADAPTER.useChangeIdentifier();
        return null;
      };
      await renderMenuItem(<Change />, { client });
      await act(async () => {
        expect(await change?.updateAsync({ key: slave.key, identifier })).toBe(false);
      });
      expect(change?.status.description).toMatch(/same channel names/);
      expect(
        (await client.ethercat.slaves.retrieve({ key: slave.key })).identifier,
      ).toBe("");
    });
  });
});
