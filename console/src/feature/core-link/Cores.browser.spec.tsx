// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { core, link, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, assert, describe, expect, it, vi } from "vitest";

import { CoreLink } from "@/feature/core-link";
import { createIdleLink, deleteMade } from "@/platform/core-link/testutil";
import { Modals } from "@/platform/modals";
import {
  awaitTextEditing,
  CaptureStatuses,
  clickAndSettle,
  commitTextEdit,
  createConsoleWrapper,
  createTestClientWithGrants,
  openContextMenu,
} from "@/testutil";

const client = createTestClient();

// The table lists every link of the Core, so each test removes what it made.
const names: string[] = [];

const createLink = async (name = uniqueName("Central")): Promise<link.Link> => {
  names.push(name);
  return await createIdleLink(client, name);
};

interface RenderOptions {
  as?: Synnax;
  coreName?: string;
}

const renderCores = async ({
  as = client,
  coreName = "Stand 1",
}: RenderOptions = {}) => {
  const status = await as.connect();
  assert(status.variant !== "error");
  const connectionStatus = { ...status, details: { ...status.details, coreName } };
  const { wrapper } = await createConsoleWrapper({ client: as, connectionStatus });
  let statuses: Status.NotificationSpec[] = [];
  render(
    <>
      <CoreLink.Cores />
      <Modals.Stack />
      <CaptureStatuses onStatuses={(s) => (statuses = s)} />
    </>,
    { wrapper },
  );
  return { statuses: () => statuses, version: status.details.nodeVersion };
};

const findLine = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("option", { name });

const rename = async (name: string, id: string, next: string): Promise<void> => {
  await openContextMenu(name);
  await clickAndSettle("Rename");
  commitTextEdit(await awaitTextEditing(id), next);
};

describe("CoreLink.Cores", () => {
  afterEach(async () => {
    // Unmount first, or the table would watch the deletions below.
    cleanup();
    vi.restoreAllMocks();
    await deleteMade(client, names.splice(0));
  });

  it("should list this Core first, with its version", async () => {
    // It sorts before this Core by name.
    const { name } = await createLink(uniqueName("A Core"));
    const { version } = await renderCores();
    await findLine(name);
    const [first] = screen.getAllByRole("option");
    expect(first).toBe(await findLine("Stand 1"));
    within(first).getByText("This Core");
    within(first).getByText("Connected");
    within(first).getByText(`v${version}`);
  });

  it("should say since when a link is not connected", async () => {
    const { name } = await createLink();
    await renderCores();
    const line = within(await findLine(name));
    await line.findByText("Not connected");
    line.getByText(/^since \d\d:\d\d/);
  });

  it("should list a Core that is connected while the table shows", async () => {
    await renderCores();
    await findLine("Stand 1");
    const { name } = await createLink();
    await findLine(name);
  });

  it("should rename a link", async () => {
    const { key, name } = await createLink();
    await renderCores();
    await findLine(name);
    const renamed = uniqueName("Renamed");
    names.push(renamed);
    await rename(name, `${key}-name`, renamed);
    await waitFor(async () =>
      expect((await client.links.retrieve({ key })).name).toBe(renamed),
    );
  });

  it("should say why a link does not take the name of another one", async () => {
    const taken = await createLink();
    const { key, name } = await createLink();
    const { statuses } = await renderCores();
    await findLine(name);
    await rename(name, `${key}-name`, taken.name);
    await waitFor(() =>
      expect(statuses().map(({ message }) => message)).toContain(
        "Failed to rename link",
      ),
    );
    expect((await client.links.retrieve({ key })).name).toBe(name);
  });

  it("should rename this Core", async () => {
    // Every spec file shares the Core, so its name stays as it is.
    const renameCore = vi.spyOn(client.core, "rename").mockResolvedValue();
    await renderCores();
    await findLine("Stand 1");
    await rename("Stand 1", "here-name", "Stand 2");
    await waitFor(() => expect(renameCore).toHaveBeenCalledWith("Stand 2"));
  });

  it("should open the dialog that connects a Core", async () => {
    await renderCores();
    fireEvent.click(await screen.findByRole("button", { name: "Connect a Core" }));
    await screen.findByRole("dialog");
  });

  it("should offer no change to a user who can only read", async () => {
    const { name } = await createLink();
    const reader = await createTestClientWithGrants(client, {
      retrieve: [link.TYPE_RESOURCE_ID],
    });
    await renderCores({ as: reader });
    await findLine(name);
    expect(screen.queryByRole("button", { name: "Connect a Core" })).toBeNull();
    await openContextMenu(name);
    await screen.findByText("Reload Console");
    expect(screen.queryByText("Rename")).toBeNull();
  });

  it("should let a user who can only update the Core rename nothing else", async () => {
    const { name } = await createLink();
    const as = await createTestClientWithGrants(client, {
      retrieve: [link.TYPE_RESOURCE_ID],
      update: [core.RESOURCE_ID],
    });
    await renderCores({ as });
    await findLine(name);
    await openContextMenu("Stand 1");
    await screen.findByText("Rename");
    await openContextMenu(name);
    await waitFor(() => expect(screen.queryByText("Rename")).toBeNull());
  });
});
