// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ni, Synnax } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import {
  ChangeIdentifierMenuItem,
  ConfigureMenuItem,
  createDeviceResource,
  createTestDevice,
  renderMenuItem,
} from "@/platform/device/testutil";
import { createSelection } from "@/platform/tree/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

// Runs the async callback the menu item hands to handleError, as the real handler does.
const runHandler: Status.ErrorHandler = (funcOrExc) => {
  if (typeof funcOrExc === "function") void funcOrExc();
};

const renderItem = async (devices: ni.device.Device[], itemClient: Synnax) => {
  const resources = devices.map(createDeviceResource);
  return await renderMenuItem(
    <ChangeIdentifierMenuItem
      selection={createSelection({ ids: resources.map((r) => r.id) })}
      handleError={runHandler}
    />,
    { client: itemClient },
  );
};

describe("ChangeIdentifierMenuItem", () => {
  it("should render nothing without update permission", async () => {
    const dev = await createTestDevice(client);
    await renderItem([dev], await roles.get("Viewer"));
    expect(screen.queryByText("Change identifier")).toBeNull();
  });

  it("should render nothing when more than one device is selected", async () => {
    const a = await createTestDevice(client);
    const b = await createTestDevice(client);
    const resources = [a, b].map(createDeviceResource);
    await renderMenuItem(
      <>
        <ChangeIdentifierMenuItem
          selection={createSelection({ ids: [resources[0].id] })}
          handleError={runHandler}
        />
        <ChangeIdentifierMenuItem
          selection={createSelection({ ids: resources.map((r) => r.id) })}
          handleError={runHandler}
        />
      </>,
      { client },
    );
    await screen.findByText("Change identifier");
    expect(screen.getAllByText("Change identifier")).toHaveLength(1);
  });

  it("should render nothing when the device is not configured", async () => {
    const dev = await createTestDevice(client, { configured: false });
    const resource = createDeviceResource(dev);
    const selection = createSelection({ ids: [resource.id] });
    await renderMenuItem(
      <>
        <ConfigureMenuItem onConfigure={() => {}} selection={selection} />
        <ChangeIdentifierMenuItem selection={selection} handleError={runHandler} />
      </>,
      { client },
    );
    await screen.findByText("Configure");
    expect(screen.queryByText("Change identifier")).toBeNull();
  });

  it("should update the device identifier through the rename modal, prefilled with the current one", async () => {
    const dev = await createTestDevice(client, { identifier: "old_id" });
    await renderItem([dev], client);
    await waitFor(() => expect(screen.getByText("Change identifier")).toBeTruthy());
    fireEvent.click(screen.getByText("Change identifier"));
    const input = await screen.findByRole("textbox");
    await waitFor(() => expect((input as HTMLInputElement).value).toEqual("old_id"));
    fireEvent.change(input, { target: { value: "new_id" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(async () => {
      const updated = await client.ni.devices.retrieve(dev.key);
      expect(updated.identifier).toEqual("new_id");
    });
  });

  it("should keep the identifier and report an error when the new one is invalid", async () => {
    const dev = await createTestDevice(client, { identifier: "old_id" });
    const errors: unknown[] = [];
    const captureHandler: Status.ErrorHandler = (funcOrExc) => {
      if (typeof funcOrExc === "function")
        funcOrExc().catch((e: unknown) => errors.push(e));
    };
    await renderMenuItem(
      <ChangeIdentifierMenuItem
        selection={createSelection({ ids: [createDeviceResource(dev).id] })}
        handleError={captureHandler}
      />,
      { client },
    );
    fireEvent.click(await screen.findByText("Change identifier"));
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: "1 bad id" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(errors).toHaveLength(1));
    expect(String(errors[0])).toContain("Identifier must start with a letter");
    const unchanged = await client.ni.devices.retrieve(dev.key);
    expect(unchanged.identifier).toEqual("old_id");
  });

  it("should leave the identifier unchanged when the rename prompt is dismissed", async () => {
    const dev = await createTestDevice(client, { identifier: "old_id" });
    const { modals } = await renderItem([dev], client);
    await waitFor(() => expect(screen.getByText("Change identifier")).toBeTruthy());
    fireEvent.click(screen.getByText("Change identifier"));
    await screen.findByRole("textbox");
    await act(async () => {
      await modals.getState()[0].dismiss();
    });
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    const unchanged = await client.ni.devices.retrieve(dev.key);
    expect(unchanged.identifier).toEqual("old_id");
  });
});
