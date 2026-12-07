// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua, status } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { OPCUA } from "@/feature/opcua";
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

const renderSelect = async (
  onConfigure: (key: string) => void,
  variant?: Device.SelectProps["variant"],
) =>
  await renderWithDeviceForm(
    <>
      <Device.Select
        make={OPCUA.Device.MAKE}
        icon={OPCUA.Device.NETWORK.icon}
        onConfigure={onConfigure}
        variant={variant}
        source={OPCUA.Server.TYPED_SOURCE}
      />
      <RackProbe />
    </>,
    { deviceKey: "", client },
  );

// Other specs share the Core, so the first page of the list can leave the server out.
// The search answer replaces the rows of the first page, so a row found before it lands
// can be detached and miss a click.
const search = async (name: string): Promise<void> => {
  fireEvent.click(await findDialogTrigger());
  const field = await screen.findByPlaceholderText("Search OPC UA servers...");
  fireEvent.change(field, { target: { value: name } });
  await waitFor(() => {
    const options = within(screen.getByRole("listbox")).queryAllByRole("option");
    if (options.length === 0 || options.some((o) => !o.textContent?.includes(name)))
      throw new Error(`the search for ${name} has not answered`);
  });
};

describe("OPCUA.Server.TYPED_SOURCE", async () => {
  const rack = await client.racks.create({ name: uniqueName("opcua_rack") });
  const create = async () =>
    await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("opcua_server"),
      connection: { endpoint: "opc.tcp://localhost:4840" },
    });
  // The first page then holds a server that no search matches, so search can tell the
  // first page from the answer.
  await create();

  it("should set the rack and skip the configure form", async () => {
    const server = await create();
    const onConfigure = vi.fn();
    await renderSelect(onConfigure);
    await search(server.name);
    fireEvent.click(await screen.findByText(server.name));
    await waitFor(() => expect(screen.getByText(`rack:${rack.key}`)).toBeTruthy());
    expect((await findDialogTrigger()).textContent).toContain(server.name);
    expect(onConfigure).not.toHaveBeenCalled();
  });

  it("should show the endpoint of a server without its scheme", async () => {
    const server = await create();
    await renderSelect(vi.fn());
    await search(server.name);
    const option = (await screen.findByText(server.name)).closest("[role=option]");
    if (!(option instanceof HTMLElement)) throw new Error("no option for the server");
    expect(option.textContent).toContain("localhost:4840");
    expect(option.textContent).not.toContain("opc.tcp://");
  });

  it("should give the trigger the variant and keep its status badge", async () => {
    const server = await create();
    await renderSelect(vi.fn(), "shadow");
    await search(server.name);
    fireEvent.click(await screen.findByText(server.name));
    const trigger = await findDialogTrigger();
    expect(trigger.className).toContain("--shadow");
    await waitFor(() => expect(trigger.textContent).toContain("Disconnected"));
  });

  it("should prompt to select a server when a typed server exists", async () => {
    await create();
    await renderWithDeviceForm(
      <Device.NoneSelected
        make={OPCUA.Device.MAKE}
        emptyContent="No OPC UA servers connected"
        connect={{ title: "OPC UA", open: vi.fn() }}
        source={OPCUA.Server.TYPED_NONE_SELECTED_SOURCE}
        onConfigure={vi.fn()}
      />,
      { deviceKey: "", client },
    );
    await screen.findByText("No device selected");
  });

  it("should badge the selected server from its connected flag", async () => {
    const server = await create();
    await renderSelect(vi.fn());
    await search(server.name);
    fireEvent.click(await screen.findByText(server.name));
    await waitFor(async () =>
      expect((await findDialogTrigger()).textContent).toContain("Disconnected"),
    );
    await client.statuses.set(
      status.create<typeof opcua.server.statusDetailsZ>({
        owner: opcua.server.resourceID(server.key),
        variant: "success",
        message: "Server connected",
        details: { rack: rack.key, server: server.key, connected: true },
      }),
    );
    await waitFor(async () =>
      expect((await findDialogTrigger()).textContent).toContain("Connected"),
    );
    expect((await findDialogTrigger()).textContent).not.toContain("Disconnected");
  });
});
