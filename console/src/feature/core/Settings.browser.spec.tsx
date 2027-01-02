// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, core as clientCore } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { Core } from "@/feature/core";
import { CoreLink } from "@/platform/core-link";
import { createBackup, deleteMade } from "@/platform/core-link/testutil";
import { Modals } from "@/platform/modals";
import {
  CONNECTION_PARAMS,
  createCore,
  createCoreState,
} from "@/session/core/testutil";
import {
  captureBrowserDownloads,
  clickAndSettle,
  createConnectedConsoleWrapper,
  createStatusConsoleWrapper,
  renderWithConsole,
  UNLICENSED_STATUS,
} from "@/testutil";

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};

describe("Core.Settings", () => {
  afterEach(() => vi.restoreAllMocks());

  it("should show the selected Core's address, status, and version", async () => {
    const core = createCore("Local");
    const { wrapper } = await createConnectedConsoleWrapper({
      client: null,
      connParams: CONNECTION_PARAMS,
      preloadedState: createCoreState([core], core.key),
    });
    render(<Core.Settings />, { wrapper });
    expect(treatment(await screen.findByText(`${core.host}:${core.port}`))).toBe(
      "prose",
    );
    expect(await screen.findByText("Connected")).toBeTruthy();
    expect(await screen.findByText(/^(v\d+\.\d+|dev)/)).toBeTruthy();
  });

  it("should show the address of an IPv6 Core with brackets", async () => {
    const core = createCore("Local", { host: "::1" });
    const { wrapper } = await createConnectedConsoleWrapper({
      client: null,
      connParams: CONNECTION_PARAMS,
      preloadedState: createCoreState([core], core.key),
    });
    render(<Core.Settings />, { wrapper });
    expect(await screen.findByText(`[::1]:${core.port}`)).toBeTruthy();
  });

  it("should label the status of a Core that answers without a license", async () => {
    const core = createCore("Local");
    const { wrapper } = await createStatusConsoleWrapper({
      client: null,
      status: UNLICENSED_STATUS,
      preloadedState: createCoreState([core], core.key),
    });
    render(<Core.Settings />, { wrapper });
    expect(await screen.findByText("Unlicensed")).toBeTruthy();
  });

  it("should save a backup of the Core", async () => {
    const { anchors, blobs } = captureBrowserDownloads();
    const core = createCore("Local");
    const { wrapper } = await createStatusConsoleWrapper({
      client: createTestClient(),
      status: CONNECTED,
      preloadedState: createCoreState([core], core.key),
    });
    render(<Core.Settings />, { wrapper });
    fireEvent.click(await screen.findByRole("button", { name: "Save backup" }));
    await waitFor(() => expect(blobs).toHaveLength(1));
    expect(anchors[0].download).toMatch(/^synnax-backup-\d{4}-\d\d-\d\d\.tar$/);
    // The first field of a tar archive is the name of its first entry.
    expect(await blobs[0].slice(0, 3).text()).toBe("kv/");
  });

  it("should lead to the backups of other Cores", async () => {
    const client = createTestClient();
    const name = uniqueName("Hall");
    onTestFinished(async () => await deleteMade(client, [name]));
    const { all } = await createBackup(client, name);
    const core = createCore("Local");
    const { wrapper } = await createStatusConsoleWrapper({
      client,
      status: CONNECTED,
      preloadedState: createCoreState([core], core.key),
    });
    render(
      <>
        <Core.Settings />
        <Modals.Stack />
      </>,
      { wrapper },
    );
    await screen.findByText("Backups of other Cores");
    await clickAndSettle(CoreLink.showBackupsLabel(all.length));
    await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(all.length));
  });

  it("should show no backup to a user who may not create one", async () => {
    const core = createCore("Local");
    const client = await createTestClientWithPolicy(createTestClient(), {
      name: "test",
      objects: [clientCore.BACKUP_RESOURCE_ID],
      actions: ["retrieve"],
    });
    const { wrapper } = await createStatusConsoleWrapper({
      client,
      status: CONNECTED,
      preloadedState: createCoreState([core], core.key),
    });
    render(<Core.Settings />, { wrapper });
    expect(await screen.findByText("Connected")).toBeTruthy();
    const user = await client.users.current.retrieve();
    await client.access.granted.retrieve(user, {
      objects: clientCore.BACKUP_RESOURCE_ID,
      action: "create",
    });
    expect(screen.queryByRole("button", { name: "Save backup" })).toBeNull();
  });

  it("should show nothing when no Core is selected", async () => {
    const { container } = await renderWithConsole(<Core.Settings />);
    expect(container.textContent).toBe("");
  });
});
