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
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Modbus } from "@/feature/modbus";
import { Device } from "@/platform/device";
import { renderWithDeviceForm } from "@/platform/device/testutil";
import { findDialogTrigger } from "@/testutil";

const path = deep.path<{ rack: number }>();

const client = createTestClient();

const RackProbe = (): ReactElement => {
  const value = Form.useFieldValue(path.rack, { optional: true });
  return <div>{`rack:${value ?? "none"}`}</div>;
};
RackProbe.displayName = "RackProbe";

const renderSelect = async (onConfigure: (key: string) => void) =>
  await renderWithDeviceForm(
    <>
      <Device.Select
        make={Modbus.Server.NETWORK.make}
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
