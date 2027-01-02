// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { CoreLink } from "@/platform/core-link";
import { createBackup, deleteMade } from "@/platform/core-link/testutil";
import { findLastButton, renderModalOpener } from "@/platform/modals/testutil";
import { clickAndSettle } from "@/testutil";

const client = createTestClient();

const create = async () => {
  const name = uniqueName("Hall");
  onTestFinished(async () => await deleteMade(client, [name]));
  return { name, ...(await createBackup(client, name)) };
};

const open = async (
  of?: { cluster: string; name: string },
  caller = client,
): Promise<void> => {
  await renderModalOpener(CoreLink.useBackupsModal, [{ of }], { client: caller });
  await screen.findByRole("dialog");
};

describe("CoreLink.useBackupsModal", () => {
  it("should list the backups of a Core and delete one", async () => {
    const { name, cluster, all } = await create();
    await open({ cluster, name });
    await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(all.length));
    const [first] = screen.getAllByRole("option");
    fireEvent.contextMenu(first);
    await screen.findByText("Save backup");
    await clickAndSettle("Delete");
    await screen.findByText(/Are you sure you want to delete/);
    fireEvent.click(findLastButton("Delete"));
    await waitFor(async () =>
      expect(await client.links.backups.retrieve()).toHaveLength(all.length - 1),
    );
    await waitFor(() =>
      expect(screen.queryAllByRole("option")).toHaveLength(all.length - 1),
    );
  });

  it.each([
    { action: "create", shown: "Save backup", hidden: "Delete" },
    { action: "delete", shown: "Delete", hidden: "Save backup" },
  ] as const)(
    "should offer only $shown to a user with the right to $action",
    async ({ action, shown, hidden }) => {
      const { name, cluster } = await create();
      const caller = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [link.backup.RESOURCE_ID],
        actions: ["retrieve", action],
      });
      await open({ cluster, name }, caller);
      const [first] = await screen.findAllByRole("option");
      fireEvent.contextMenu(first);
      await screen.findByText(shown);
      expect(screen.queryByText(hidden)).toBeNull();
    },
  );

  it("should leave out the backups of other Cores", async () => {
    await create();
    await open({ cluster: uuid.create(), name: "Office" });
    await screen.findByText(/no backups/i);
    expect(screen.queryAllByRole("option")).toHaveLength(0);
  });
});
