// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { findButton, findDismissButton, openModal } from "@/platform/modals/testutil";
import { Rack } from "@/platform/rack";

describe("useCreateModal", () => {
  it("should create a rack with a key and show the key once", async () => {
    const client = createTestClient();
    await openModal(Rack.useCreateModal, { client });
    const name = uniqueName("rack");
    fireEvent.change(screen.getByLabelText("Name *"), {
      target: { value: name },
    });
    fireEvent.click(findButton("Create"));
    const shown = await screen.findByText(/^syk_/);
    const created = await client.racks.retrieve({ name });
    const keys = await client.auth.apiKeys.retrieve([rack.resourceID(created.key)]);
    expect(keys).toHaveLength(1);
    expect(shown.textContent?.startsWith("syk_")).toBe(true);
    expect(screen.queryByLabelText("Name *")).toBeNull();
    fireEvent.click(findButton("Done"));
    await waitFor(() => expect(screen.queryByText(/^syk_/)).toBeNull());
  });

  it("should block closing while the key is being created", async () => {
    const client = createTestClient();
    const create = client.auth.apiKeys.create.bind(client.auth.apiKeys);
    let release = (): void => {};
    const gate = new Promise<void>((resolve) => (release = resolve));
    const createKey = vi
      .spyOn(client.auth.apiKeys, "create")
      .mockImplementation(async (params) => {
        await gate;
        return await create(params);
      });
    await openModal(Rack.useCreateModal, { client });
    fireEvent.change(screen.getByLabelText("Name *"), {
      target: { value: uniqueName("rack") },
    });
    fireEvent.click(findButton("Create"));
    await expect.poll(() => createKey.mock.calls.length).toBe(1);
    fireEvent.click(findDismissButton());
    fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
    fireEvent.keyUp(document.body, { key: "Escape", code: "Escape" });
    expect(screen.queryByLabelText("Name *")).not.toBeNull();
    release();
    await screen.findByText(/^syk_/);
    fireEvent.click(findDismissButton());
    await waitFor(() => expect(screen.queryByLabelText("Name *")).toBeNull());
  });

  it("should delete the key when the modal unmounts before showing it", async () => {
    const client = createTestClient();
    const create = client.auth.apiKeys.create.bind(client.auth.apiKeys);
    let release = (): void => {};
    const gate = new Promise<void>((resolve) => (release = resolve));
    const createKey = vi
      .spyOn(client.auth.apiKeys, "create")
      .mockImplementation(async (params) => {
        await gate;
        return await create(params);
      });
    const { unmount } = await openModal(Rack.useCreateModal, { client });
    const name = uniqueName("rack");
    fireEvent.change(screen.getByLabelText("Name *"), {
      target: { value: name },
    });
    fireEvent.click(findButton("Create"));
    await expect.poll(() => createKey.mock.calls.length).toBe(1);
    unmount();
    release();
    await createKey.mock.results[0].value;
    const created = await client.racks.retrieve({ name });
    const subject = rack.resourceID(created.key);
    await expect
      .poll(async () => await client.auth.apiKeys.retrieve([subject]))
      .toHaveLength(0);
  });

  it("should show an error and create no rack when the name is blank", async () => {
    const client = createTestClient();
    const create = vi.spyOn(client.racks, "create");
    await openModal(Rack.useCreateModal, { client });
    const name = screen.getByLabelText("Name *");
    fireEvent.change(name, { target: { value: "   " } });
    fireEvent.click(findButton("Create"));
    await screen.findByText("Name is required");
    expect(name).toHaveAccessibleDescription("Name is required");
    expect(create).not.toHaveBeenCalled();
    fireEvent.change(name, { target: { value: "a" } });
    await waitFor(() => expect(screen.queryByText("Name is required")).toBeNull());
  });
});
