// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, type project, status } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { NI } from "@/feature/ni";
import type { Device } from "@/platform/device";
import { renderSelectInForm } from "@/platform/device/testutil";
import { createInEachScope, expectScopedOptions } from "@/platform/project/testutil";
import { findDialogTrigger, pickOption } from "@/testutil";

const client = createTestClient();

const renderSelect = async (
  onConfigure: (key: string) => void,
  variant?: Device.SelectProps["variant"],
  project?: project.Key,
) =>
  await renderSelectInForm(
    {
      icon: NI.Device.HARDWARE.icon,
      onConfigure,
      variant,
      source: NI.Device.TYPED_SOURCE,
    },
    { client, project },
  );

describe("NI.Device.TYPED_SOURCE", async () => {
  const rack = await client.racks.create({ name: uniqueName("ni_rack") });
  const create = async (identifier?: string) =>
    await client.ni.devices.create({
      rack: rack.key,
      name: uniqueName("ni_dev"),
      resourceName: id.create(),
      model: "PXIe-4300",
      identifier,
    });

  it("should set the rack and open the configure form for a device without an identifier", async () => {
    const dev = await create();
    const onConfigure = vi.fn();
    await renderSelect(onConfigure);
    fireEvent.click(await findDialogTrigger());
    await pickOption(dev.name, "Search NI devices...");
    await waitFor(() => expect(screen.getByText(`rack:${rack.key}`)).toBeTruthy());
    await waitFor(() => expect(onConfigure).toHaveBeenCalledWith(dev.key));
  });

  it("should set the rack and skip the configure form for a configured device", async () => {
    const dev = await create("dev1");
    const onConfigure = vi.fn();
    await renderSelect(onConfigure);
    fireEvent.click(await findDialogTrigger());
    await pickOption(dev.name, "Search NI devices...");
    await waitFor(() => expect(screen.getByText(`rack:${rack.key}`)).toBeTruthy());
    expect((await findDialogTrigger()).textContent).toContain(dev.name);
    expect(onConfigure).not.toHaveBeenCalled();
  });

  it("should offer the devices of the edited record's project and the global ones", async () => {
    const own = await client.projects.create({ name: uniqueName("project") });
    const prefix = await createInEachScope(
      client,
      own.key,
      async (name, project) =>
        await client.ni.devices.create({
          rack: rack.key,
          name,
          resourceName: id.create(),
          model: "PXIe-4300",
          project,
        }),
    );
    await renderSelect(vi.fn(), undefined, own.key);
    fireEvent.click(await findDialogTrigger());
    await expectScopedOptions(prefix, "Search NI devices...");
  });

  it("should give the trigger the variant and keep its status badge", async () => {
    const dev = await create("dev3");
    await renderSelect(vi.fn(), "shadow");
    fireEvent.click(await findDialogTrigger());
    await pickOption(dev.name, "Search NI devices...");
    const trigger = await findDialogTrigger();
    expect(trigger.className).toContain("--shadow");
    await waitFor(() => expect(trigger.textContent).toContain("Disconnected"));
  });

  it("should badge the selected device from its connected flag", async () => {
    const dev = await create("dev2");
    await renderSelect(vi.fn());
    fireEvent.click(await findDialogTrigger());
    await pickOption(dev.name, "Search NI devices...");
    await waitFor(async () =>
      expect((await findDialogTrigger()).textContent).toContain("Disconnected"),
    );
    await client.statuses.set(
      status.create<typeof ni.device.statusDetailsZ>({
        owner: ni.device.resourceID(dev.key),
        variant: "warning",
        message: "Device connected",
        details: { rack: rack.key, device: dev.key, connected: true },
      }),
    );
    await waitFor(async () =>
      expect((await findDialogTrigger()).textContent).toContain("Connected"),
    );
    expect((await findDialogTrigger()).textContent).not.toContain("Disconnected");
  });
});
