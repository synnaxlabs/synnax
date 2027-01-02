// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  type connection,
  framer,
  link,
  secret,
  status,
  type Synnax,
  user,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { assert, describe, expect, it, onTestFinished } from "vitest";

import { CoreLink } from "@/feature/core-link";
import {
  awaitConnected,
  createLinkToItself,
  deleteMade,
} from "@/platform/core-link/testutil";
import { Modals } from "@/platform/modals";
import { findButton } from "@/platform/modals/testutil";
import {
  clickAndSettle,
  createConsoleWrapper,
  createTestClientWithGrants,
  openContextMenu,
} from "@/testutil";

const client = createTestClient();

const BACKUPS: link.Backups = { interval: TimeSpan.days(1), keep: 100 };

/** Links the Core to itself, and keeps backups of it over that link. */
const createKeeper = async (): Promise<link.Link> => {
  const name = uniqueName("Hall");
  onTestFinished(async () => await deleteMade(client, [name]));
  const { key } = await createLinkToItself(client, name, "Viewer with backups");
  const live = await awaitConnected(client, key);
  await client.links.dispatch(key, link.set({ path: ["backups"], value: BACKUPS }));
  await waitFor(async () =>
    expect(await client.links.backups.retrieve()).not.toHaveLength(0),
  );
  return live;
};

const openDelete = async (name: string, as: Synnax = client): Promise<HTMLElement> => {
  const connected = await as.connect();
  assert(connected.variant !== "error");
  const connectionStatus: connection.Status = {
    ...connected,
    details: { ...connected.details, coreName: "Engine" },
  };
  const { wrapper } = await createConsoleWrapper({ client: as, connectionStatus });
  render(
    <>
      <CoreLink.Cores />
      <Modals.Stack />
    </>,
    { wrapper },
  );
  await openContextMenu(name);
  await clickAndSettle("Delete");
  const dialog = await screen.findByRole("dialog");
  await within(dialog).findByText(new RegExp(`^The user of this Core on ${name}`));
  return dialog;
};

const BOX = { name: /^Also delete its \d+ backups?$/ };

describe("the backups of a Core whose link is deleted", () => {
  it("should go only when the box is ticked", async () => {
    const { key, name } = await createKeeper();
    const dialog = await openDelete(name);
    within(dialog).getByText(new RegExp(`Engine makes no more backups of ${name}\\.`));
    const box = await within(dialog).findByRole<HTMLInputElement>("checkbox", BOX);
    expect(box.checked).toBe(false);
    fireEvent.click(box);
    fireEvent.click(findButton("Delete"));
    await waitFor(async () =>
      expect(await client.links.backups.retrieve()).toHaveLength(0),
    );
    expect(await client.links.retrieve({ where: { key: { in: [key] } } })).toEqual([]);
  });

  it("should stay while another link to that Core keeps them", async () => {
    const { name } = await createKeeper();
    const { name: other } = await createKeeper();
    const dialog = await openDelete(name);
    within(dialog).getByText(
      new RegExp(`Engine still keeps backups of ${name} over the link ${other}\\.`),
    );
    expect(within(dialog).queryByRole("checkbox", BOX)).toBeNull();
  });

  it("should not be offered to a user who may not delete them", async () => {
    const { name } = await createKeeper();
    const as = await createTestClientWithGrants(client, {
      retrieve: [
        access.role.TYPE_RESOURCE_ID,
        access.policy.TYPE_RESOURCE_ID,
        framer.TYPE_RESOURCE_ID,
        link.TYPE_RESOURCE_ID,
        link.backup.RESOURCE_ID,
        secret.TYPE_RESOURCE_ID,
        status.TYPE_RESOURCE_ID,
        user.TYPE_RESOURCE_ID,
      ],
      delete: [link.TYPE_RESOURCE_ID, secret.TYPE_RESOURCE_ID],
    });
    const dialog = await openDelete(name, as);
    await as.access.granted.retrieve(await as.users.current.retrieve(), {
      objects: link.backup.RESOURCE_ID,
      action: "delete",
    });
    expect(await as.links.backups.retrieve()).not.toHaveLength(0);
    expect(within(dialog).queryByRole("checkbox", BOX)).toBeNull();
  });
});
