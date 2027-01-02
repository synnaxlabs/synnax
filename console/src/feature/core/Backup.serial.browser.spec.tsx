// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, core as clientCore, link, type Synnax } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Core } from "@/feature/core";
import { CoreLink } from "@/platform/core-link";
import { createBackup, deleteMade } from "@/platform/core-link/testutil";
import { Modals } from "@/platform/modals";
import { createCore, createCoreState } from "@/session/core/testutil";
import { clickAndSettle, createStatusConsoleWrapper } from "@/testutil";

const client = createTestClient();

const create = async () => {
  const name = uniqueName("Hall");
  onTestFinished(async () => await deleteMade(client, [name]));
  return await createBackup(client, name);
};

const renderSettings = async (as: Synnax): Promise<void> => {
  const core = createCore("Local");
  const { wrapper } = await createStatusConsoleWrapper({
    client: as,
    status: {
      ...connection.DEFAULT_STATUS,
      variant: "success",
      message: "Connected",
    },
    preloadedState: createCoreState([core], core.key),
  });
  render(
    <>
      <Core.Settings />
      <Modals.Stack />
    </>,
    { wrapper },
  );
};

describe("the backups of other Cores in Core.Settings", () => {
  it("should open the list of them", async () => {
    const { all } = await create();
    await renderSettings(client);
    await screen.findByText("Backups of other Cores");
    await clickAndSettle(CoreLink.showBackupsLabel(all.length));
    await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(all.length));
  });

  it("should stay hidden from a user who may not list them", async () => {
    await create();
    const as = await createTestClientWithPolicy(client, {
      name: "test",
      objects: [clientCore.BACKUP_RESOURCE_ID],
      actions: ["retrieve", "create"],
    });
    await renderSettings(as);
    await screen.findByRole("button", { name: "Save backup" });
    await as.access.granted.retrieve(await as.users.current.retrieve(), {
      objects: link.backup.RESOURCE_ID,
      action: "retrieve",
    });
    expect(screen.queryByText("Backups of other Cores")).toBeNull();
  });
});
