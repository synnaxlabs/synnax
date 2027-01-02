// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { modbus } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Form } from "@synnaxlabs/lyra/form";
import type { Haul } from "@synnaxlabs/lyra/haul";
import { dropHighlight } from "@synnaxlabs/lyra/styletest";
import { fireDragEvent } from "@synnaxlabs/lyra/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Modbus } from "@/feature/modbus";
import { TCP } from "@/feature/tcp";
import { renderSelectInForm, startDrag } from "@/platform/device/testutil";
import { Tree } from "@/platform/tree";
import { findDialogTrigger } from "@/testutil";

const client = createTestClient();

const renderSelect = async (
  onConfigure: (key: string) => void,
  dragged: Haul.Item[] = [],
  mode?: Form.Mode,
) =>
  await renderSelectInForm(
    {
      icon: Modbus.Server.NETWORK.icon,
      onConfigure,
      source: Modbus.Server.TYPED_SOURCE,
    },
    { client, dragged, mode },
  );

const CURSOR = { x: 1, y: 1 };

// Other specs share the Core, so the first page of the list can leave the server out.
const search = async (name: string): Promise<HTMLElement> => {
  fireEvent.click(await findDialogTrigger());
  const field = await screen.findByPlaceholderText("Search Modbus servers...");
  fireEvent.change(field, { target: { value: name } });
  await waitFor(() => {
    const options = within(screen.getByRole("listbox")).queryAllByRole("option");
    if (options.length === 0 || options.some((o) => !o.textContent?.includes(name)))
      throw new Error(`the search for ${name} has not answered`);
  });
  const option = (await screen.findByText(name)).closest("[role=option]");
  if (!(option instanceof HTMLElement)) throw new Error(`no option for ${name}`);
  return option;
};

describe("Modbus.Server.TYPED_SOURCE", async () => {
  const rack = await client.racks.create({ name: uniqueName("modbus_rack") });
  const create = async (connection: modbus.server.New["connection"]) =>
    await client.modbus.servers.create({
      rack: rack.key,
      name: uniqueName("modbus_server"),
      connection,
    });
  const tcp = (host: string, port?: number): modbus.server.New["connection"] => ({
    transport: "tcp",
    address: { host, port },
  });

  it("should set the rack and skip the configure form", async () => {
    const server = await create(tcp("127.0.0.1"));
    const onConfigure = vi.fn();
    await renderSelect(onConfigure);
    fireEvent.click(await search(server.name));
    await waitFor(() => expect(screen.getByText(`rack:${rack.key}`)).toBeTruthy());
    expect((await findDialogTrigger()).textContent).toContain(server.name);
    expect(onConfigure).not.toHaveBeenCalled();
  });

  it("should show the address with the default port", async () => {
    const server = await create(tcp("plc.local"));
    await renderSelect(vi.fn());
    expect((await search(server.name)).textContent).toContain("plc.local:502");
  });

  it("should put an IPv6 host in brackets", async () => {
    const server = await create(tcp("fe80::1", 5020));
    await renderSelect(vi.fn());
    expect((await search(server.name)).textContent).toContain("[fe80::1]:5020");
  });

  describe("drop", () => {
    it("should select a Modbus server dropped from the tree", async () => {
      const server = await create(tcp("127.0.0.1"));
      const res = Tree.toResource("modbus_server")(server);
      const items = Modbus.TREE_ITEMS.modbus_server.haulItems(res, client);
      await renderSelect(vi.fn(), items);
      await startDrag();
      const trigger = await findDialogTrigger();
      expect(dropHighlight(trigger)).toBe("light");
      fireEvent.dragEnter(trigger);
      await waitFor(() => expect(dropHighlight(trigger)).toBe("strong"));
      await act(async () => fireDragEvent(trigger, "drop", CURSOR));
      await waitFor(() => expect(screen.getByText(`rack:${rack.key}`)).toBeTruthy());
      expect((await findDialogTrigger()).textContent).toContain(server.name);
    });

    it("should refuse a device of another integration", async () => {
      const other = await client.tcp.servers.create({
        rack: rack.key,
        name: uniqueName("tcp_server"),
        address: { host: "127.0.0.1", port: 5030 },
      });
      const res = Tree.toResource("tcp_server")(other);
      const items = TCP.TREE_ITEMS.tcp_server.haulItems(res, client);
      await renderSelect(vi.fn(), items);
      await startDrag();
      const trigger = await findDialogTrigger();
      expect(dropHighlight(trigger)).toBe("none");
      await act(async () => fireDragEvent(trigger, "drop", CURSOR));
      expect(screen.queryByText(`rack:${rack.key}`)).toBeNull();
      expect(trigger.textContent).not.toContain(other.name);
    });

    it("should show the type name when the selected device is dragged", async () => {
      const server = await create(tcp("127.0.0.1"));
      await renderSelect(vi.fn());
      fireEvent.click(await search(server.name));
      await waitFor(() => expect(screen.getByText(`rack:${rack.key}`)).toBeTruthy());
      const trigger = await findDialogTrigger();
      await waitFor(() => expect(trigger.getAttribute("draggable")).toBe("true"));
      // The preview leaves the haul layer on the next frame, so read it at once.
      fireEvent.dragStart(trigger, { dataTransfer: new DataTransfer() });
      const text = document.querySelector(".lyra-haul__layer")?.textContent;
      expect(text).toContain("Modbus server");
      expect(text).toContain(server.name);
    });

    it("should refuse a device in a read-only form", async () => {
      const server = await create(tcp("127.0.0.1"));
      const res = Tree.toResource("modbus_server")(server);
      const items = Modbus.TREE_ITEMS.modbus_server.haulItems(res, client);
      await renderSelect(vi.fn(), items, "preview");
      await startDrag();
      const trigger = await findDialogTrigger();
      expect(dropHighlight(trigger)).toBe("none");
      await act(async () => fireDragEvent(trigger, "drop", CURSOR));
      expect(trigger.textContent).not.toContain(server.name);
    });
  });
});
