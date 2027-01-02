// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sift, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Sift } from "@/feature/sift";
import {
  createEnvironment,
  createRack,
  createSiftEnvironment,
} from "@/feature/sift/testutil";
import { Device } from "@/platform/device";
import { renderWithDeviceForm } from "@/platform/device/testutil";
import { Modals } from "@/platform/modals";
import { createInEachScope, expectScopedOptions } from "@/platform/project/testutil";
import {
  awaitGranted,
  createTestClientWithGrants,
  findDialogTrigger,
} from "@/testutil";

const client = createTestClient();

const renderSelect = async (deviceKey: string, c: Synnax = client) =>
  await renderWithDeviceForm(
    <>
      <Sift.Environment.Select />
      <Modals.Stack />
    </>,
    { deviceKey, client: c },
  );

describe("Sift.Environment.Select", () => {
  it("should show the selected environment and its status in the trigger", async () => {
    const env = await createSiftEnvironment(client);
    await renderSelect(env.key);
    expect(screen.getByText("Sift environment")).toBeTruthy();
    const trigger = await findDialogTrigger();
    await waitFor(() => {
      expect(trigger.textContent).toContain(env.name);
      expect(trigger.textContent).toMatch(/Unknown|Connected|Disconnected/);
    });
  });

  it("should offer the environments of the edited record's project and the global ones", async () => {
    const own = await client.projects.create({ name: uniqueName("project") });
    const rack = await createRack(client);
    const prefix = await createInEachScope(
      client,
      own.key,
      async (name, project) =>
        await createEnvironment(client, rack.key, { name, project }),
    );
    await renderWithDeviceForm(<Sift.Environment.Select />, {
      deviceKey: "",
      client,
      project: own.key,
    });
    fireEvent.click(await findDialogTrigger());
    await expectScopedOptions(prefix, "Search Sift environments...");
  });

  it("should bracket an IPv6 host before the port", async () => {
    const rack = await createRack(client);
    const env = await createEnvironment(client, rack.key, {
      address: { host: "fe80::1", port: 443 },
    });
    await renderSelect("");
    fireEvent.click(await findDialogTrigger());
    fireEvent.change(await screen.findByPlaceholderText(/Search/), {
      target: { value: env.name },
    });
    const name = await screen.findByText(env.name);
    const item = name.closest("[class*='sift-environment-select__item']");
    expect(item?.textContent).toContain("[fe80::1]:443");
  });

  it("should open the connect form from the footer", async () => {
    await renderSelect("");
    fireEvent.click(await findDialogTrigger());
    fireEvent.click(await screen.findByText("Connect Sift"));
    expect(await screen.findByPlaceholderText("Environment name")).toBeTruthy();
  });

  it("should offer the connect form to a user who may create only environments", async () => {
    const restricted = await createTestClientWithGrants(client, {
      retrieve: [sift.environment.TYPE_RESOURCE_ID],
      create: [sift.environment.TYPE_RESOURCE_ID],
    });
    await awaitGranted(restricted, sift.environment.TYPE_RESOURCE_ID);
    await renderSelect("", restricted);
    fireEvent.click(await findDialogTrigger());
    expect(await screen.findByText("Connect Sift")).toBeTruthy();
  });

  it("should not offer the connect form to a user who may create only devices", async () => {
    const restricted = await createTestClientWithGrants(client, {
      retrieve: [sift.environment.TYPE_RESOURCE_ID],
      create: [Device.SCOPE_RESOURCE_ID],
    });
    await awaitGranted(restricted, Device.SCOPE_RESOURCE_ID);
    await renderSelect("", restricted);
    fireEvent.click(await findDialogTrigger());
    expect(await screen.findByPlaceholderText("Search environments...")).toBeTruthy();
    expect(screen.queryByText("Connect Sift")).toBeNull();
  });
});
