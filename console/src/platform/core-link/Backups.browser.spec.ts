// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeSpan, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { assert, describe, expect, it, onTestFinished } from "vitest";

import { CoreLink } from "@/platform/core-link";
import {
  awaitConnected,
  createLinkToItself,
  deleteMade,
} from "@/platform/core-link/testutil";
import { findLastButton, renderModalOpener } from "@/platform/modals/testutil";
import { clickAndSettle, openContextMenu } from "@/testutil";

const client = createTestClient();

/** Lets the Core make one backup of itself over a link, and then no more. */
const createBackup = async () => {
  const name = uniqueName("Hall");
  onTestFinished(async () => await deleteMade(client, [name]));
  const { key } = await createLinkToItself(client, name, "Viewer with backups");
  const { status } = await awaitConnected(client, key);
  const cluster = status?.details.cluster;
  assert(cluster != null);
  const before = await client.links.backups.retrieve();
  await client.links.dispatch(
    key,
    link.set({
      path: ["backups"],
      value: { interval: TimeSpan.days(1), keep: before.length + 5 },
    }),
  );
  const all = await waitFor(async () => {
    const backups = await client.links.backups.retrieve();
    if (backups.length === 0) throw new Error("no backup yet");
    return backups;
  });
  await client.links.dispatch(key, link.set({ path: ["backups"], value: null }));
  return { name, cluster, all };
};

const open = async (of?: { cluster: string; name: string }): Promise<void> => {
  await renderModalOpener(CoreLink.useBackupsModal, [{ of }], { client });
  await screen.findByRole("dialog");
};

describe("CoreLink.useBackupsModal", () => {
  it("should list the backups of a Core and delete one", async () => {
    const { name, cluster, all } = await createBackup();
    await open({ cluster, name });
    await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(all.length));
    const [first] = screen.getAllByRole("option");
    const label = first.getAttribute("aria-label");
    assert(label != null);
    await openContextMenu(label);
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

  it("should leave out the backups of other Cores", async () => {
    await createBackup();
    await open({ cluster: uuid.create(), name: "Office" });
    await screen.findByText(/no backups/i);
    expect(screen.queryAllByRole("option")).toHaveLength(0);
  });
});
