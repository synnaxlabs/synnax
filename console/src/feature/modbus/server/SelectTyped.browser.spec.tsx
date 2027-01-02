// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { modbus } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Project } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Modbus } from "@/feature/modbus";
import { Device } from "@/platform/device";
import { RackProbe, renderWithDeviceForm } from "@/platform/device/testutil";
import { createInEachScope, expectScopedOptions } from "@/platform/project/testutil";
import { findDialogTrigger } from "@/testutil";

const client = createTestClient();

const renderSelect = async (onConfigure: (key: string) => void) =>
  await renderWithDeviceForm(
    <>
      <Device.Select
        icon={Modbus.Server.NETWORK.icon}
        onConfigure={onConfigure}
        source={Modbus.Server.TYPED_SOURCE}
      />
      <RackProbe />
    </>,
    { deviceKey: "", client },
  );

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

  it("should offer the servers of the edited record's project and the global ones", async () => {
    const own = await client.projects.create({ name: uniqueName("project") });
    const prefix = await createInEachScope(client, own.key, async (name, project) =>
      client.modbus.servers.create({
        rack: rack.key,
        name,
        connection: tcp("127.0.0.1"),
        project,
      }),
    );
    await renderWithDeviceForm(
      <Project.DocumentProvider value={own.key}>
        <Device.Select
          icon={Modbus.Server.NETWORK.icon}
          onConfigure={vi.fn()}
          source={Modbus.Server.TYPED_SOURCE}
        />
      </Project.DocumentProvider>,
      { deviceKey: "", client },
    );
    fireEvent.click(await findDialogTrigger());
    await expectScopedOptions(prefix, "Search Modbus servers...");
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
});
