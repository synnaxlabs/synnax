// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat, status } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Haul } from "@synnaxlabs/lyra/haul";
import { dropHighlight } from "@synnaxlabs/lyra/styletest";
import { fireDragEvent } from "@synnaxlabs/lyra/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import { createMaster, createSlave } from "@/feature/ethercat/testutil";
import { renderSelectInForm, startDrag } from "@/platform/device/testutil";
import { Tree } from "@/platform/tree";
import { findDialogTrigger, pickOption } from "@/testutil";

const client = createTestClient();

const renderSelect = async (
  onConfigure: (key: string) => void,
  channels: unknown[] = [],
  dragged: Haul.Item[] = [],
) =>
  await renderSelectInForm(
    {
      icon: EtherCAT.Device.HARDWARE.icon,
      onConfigure,
      source: EtherCAT.Slave.SELECT_SOURCE,
    },
    { client, channels, dragged },
  );

const haulItems = (slave: ethercat.slave.Slave): Haul.Item[] =>
  EtherCAT.Slave.TREE_ITEMS.ethercat_slave.haulItems(
    Tree.toResource("ethercat_slave")(slave),
    client,
  );

const CURSOR = { x: 1, y: 1 };

describe("EtherCAT.Slave.SELECT_SOURCE", async () => {
  const rack = await client.racks.create({ name: uniqueName("ethercat_rack") });
  const master = await createMaster(client, rack.key);

  it("should set the rack and open the configure form for an unconfigured slave", async () => {
    const slave = await createSlave(client, master);
    const onConfigure = vi.fn();
    await renderSelect(onConfigure);
    fireEvent.click(await findDialogTrigger());
    await pickOption(slave.name, "Search EtherCAT slaves...");
    await waitFor(() => expect(screen.getByText(`rack:${rack.key}`)).toBeTruthy());
    await waitFor(() => expect(onConfigure).toHaveBeenCalledWith(slave.key));
  });

  it("should keep the slaves on the bus of the first channel's slave", async () => {
    const prefix = uniqueName("bus");
    const first = await createSlave(client, master, `${prefix}_first`);
    const sibling = await createSlave(client, master, `${prefix}_sibling`);
    const otherMaster = await createMaster(client, rack.key);
    const other = await createSlave(client, otherMaster, `${prefix}_other`);
    await renderSelect(vi.fn(), [{ device: first.key }]);
    fireEvent.click(await findDialogTrigger());
    fireEvent.change(await screen.findByPlaceholderText("Search EtherCAT slaves..."), {
      target: { value: prefix },
    });
    await waitFor(() => {
      expect(screen.getByText(sibling.name)).toBeTruthy();
      expect(screen.queryByText(other.name)).toBeNull();
    });
  });

  it("should show the bus slot of each slave", async () => {
    const busMaster = await createMaster(client, rack.key);
    const slave = await createSlave(client, busMaster);
    await client.ethercat.masters.dispatch(
      busMaster.key,
      ethercat.master.set({ path: ["slaves"], value: [slave.key] }),
    );
    await renderSelect(vi.fn());
    fireEvent.click(await findDialogTrigger());
    fireEvent.change(await screen.findByPlaceholderText("Search EtherCAT slaves..."), {
      target: { value: slave.name },
    });
    await screen.findByText(`${busMaster.interface}, slot 1`);
  });

  it("should badge the selected slave from its connected flag", async () => {
    const slave = await createSlave(client, master);
    await renderSelect(vi.fn());
    fireEvent.click(await findDialogTrigger());
    await pickOption(slave.name, "Search EtherCAT slaves...");
    await waitFor(async () =>
      expect((await findDialogTrigger()).textContent).toContain("Disconnected"),
    );
    await client.statuses.set(
      status.create<typeof ethercat.slave.statusDetailsZ>({
        owner: ethercat.slave.resourceID(slave.key),
        variant: "success",
        message: "Slave connected",
        details: { rack: rack.key, slave: slave.key, connected: true },
      }),
    );
    await waitFor(async () => {
      const text = (await findDialogTrigger()).textContent;
      expect(text).toContain("Connected");
      expect(text).not.toContain("Disconnected");
    });
  });

  describe("drop", () => {
    it("should select a slave on the bus of the first channel's slave", async () => {
      const first = await createSlave(client, master);
      const sibling = await createSlave(client, master);
      await renderSelect(vi.fn(), [{ device: first.key }], haulItems(sibling));
      await startDrag();
      const trigger = await findDialogTrigger();
      await waitFor(() => expect(dropHighlight(trigger)).toBe("light"));
      await act(async () => fireDragEvent(trigger, "drop", CURSOR));
      await waitFor(async () =>
        expect((await findDialogTrigger()).textContent).toContain(sibling.name),
      );
    });

    it("should refuse a slave of another master", async () => {
      const first = await createSlave(client, master);
      const sibling = await createSlave(client, master);
      const otherMaster = await createMaster(client, rack.key);
      const other = await createSlave(client, otherMaster);
      // The other slave leads, so only its refusal lets the sibling through.
      const dragged = [...haulItems(other), ...haulItems(sibling)];
      await renderSelect(vi.fn(), [{ device: first.key }], dragged);
      await startDrag();
      const trigger = await findDialogTrigger();
      await waitFor(() => expect(dropHighlight(trigger)).toBe("light"));
      await act(async () => fireDragEvent(trigger, "drop", CURSOR));
      await waitFor(async () =>
        expect((await findDialogTrigger()).textContent).toContain(sibling.name),
      );
      expect((await findDialogTrigger()).textContent).not.toContain(other.name);
    });

    it("should not highlight or change for a slave of another master alone", async () => {
      const first = await createSlave(client, master);
      const other = await createSlave(client, await createMaster(client, rack.key));
      await renderSelect(vi.fn(), [{ device: first.key }], haulItems(other));
      const before = (await findDialogTrigger()).textContent;
      await startDrag();
      const trigger = await findDialogTrigger();
      // The highlight probe changes the DOM, so waitFor would check again without end.
      await expect.poll(() => dropHighlight(trigger)).toBe("none");
      await act(async () => fireDragEvent(trigger, "drop", CURSOR));
      expect((await findDialogTrigger()).textContent).toBe(before);
    });
  });
});
