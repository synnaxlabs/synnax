// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, NotFoundError } from "@synnaxlabs/client";
import { createPanelProject, createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Channel } from "@/feature/channel";
import { createVirtualChannel, waitForDelete } from "@/feature/channel/testutil";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { Panel } from "@/platform/panel";
import { findModalButton, renderResourceMenu } from "@/platform/tree/testutil";
import {
  createTestClientWithGrants,
  resolveFocusedTab,
  resolvePendingOpen,
  selectTestProject,
} from "@/testutil";

const client = createTestClient();

const createChannel = async () =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.TIMESTAMP,
  });

describe("Channel.ContextMenu", () => {
  it("should act on the channel from its key alone", async () => {
    const ch = await createChannel();
    const onRename = vi.fn();
    await renderResourceMenu(
      <Channel.ContextMenu keys={[ch.key]} onRename={onRename} />,
      {
        client,
      },
    );
    fireEvent.click(await screen.findByText("Rename"));
    expect(onRename).toHaveBeenCalledWith(expect.objectContaining({ key: ch.key }));
    for (const item of ["Copy", "Copy link", "Copy as JSON", "Delete"])
      expect(screen.getByText(item)).toBeTruthy();
  });

  it("should leave Rename out for a built-in channel", async () => {
    // Clients cannot create built-in channels, so this reads one the Core made.
    const [builtin] = await client.channels.retrieve({ builtin: true, limit: 1 });
    assertDefined(builtin);
    await renderResourceMenu(
      <Channel.ContextMenu
        keys={[builtin.key]}
        onRename={() => {}}
        editMenuItems="Edit items"
      />,
      { client },
    );
    // The edit items wait for the update grant too, so the grant does not hide Rename.
    expect(await screen.findByText("Edit items")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
  });

  it("should delete the channel from the Core through the impact dialog", async () => {
    const ch = await createChannel();
    await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, { client });
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText(`Delete channel ${ch.name}`);
    await waitForDelete();
    fireEvent.click(findModalButton("Delete"));
    await waitFor(async () => {
      await expect(client.channels.retrieve(ch.key)).rejects.toSatisfy((e) =>
        NotFoundError.matches(e),
      );
    });
  });

  describe("Open", () => {
    it("should open the page of the channel", async () => {
      const ch = await createChannel();
      const { store } = await renderResourceMenu(
        <Channel.ContextMenu keys={[ch.key]} />,
        { client },
      );
      await selectTestProject(store, client);
      fireEvent.click(await screen.findByText("Open"));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource).toEqual(channel.resourceID(ch.key));
    });

    it("should open the page of a channel of another project in that project", async () => {
      const project = await createPanelProject(client);
      const ch = await createVirtualChannel(client, project);
      const { store } = await renderResourceMenu(
        <Channel.ContextMenu keys={[ch.key]} />,
        { client },
      );
      await selectTestProject(store, client);
      fireEvent.click(await screen.findByText("Open"));
      expect(await resolvePendingOpen(store)).toEqual({
        project,
        resource: channel.resourceID(ch.key),
      });
    });

    it("should leave Open out for two channels", async () => {
      const [a, b] = await Promise.all([createChannel(), createChannel()]);
      const { store } = await renderResourceMenu(
        <>
          <Channel.ContextMenu keys={[a.key, b.key]} />
          <Channel.ContextMenu keys={[a.key]} />
        </>,
        { client },
      );
      await selectTestProject(store, client);
      // The menu of one channel proves that the user may open tabs.
      expect(await screen.findAllByText("Open")).toHaveLength(1);
    });

    it("should leave Open out for a user who may not open tabs", async () => {
      const ch = await createChannel();
      const subject = await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
        delete: [channel.resourceID(ch.key)],
      });
      const TabGrant = () => `Can open a tab: ${Panel.useCanOpenTab()}`;
      await renderResourceMenu(
        <>
          <Channel.ContextMenu keys={[ch.key]} />
          <TabGrant />
        </>,
        { client: subject },
      );
      // Delete and Open wait for separate grants, so the spec waits for both answers.
      expect(await screen.findByText("Can open a tab: false")).toBeTruthy();
      expect(await screen.findByText("Delete")).toBeTruthy();
      expect(screen.queryByText("Open")).toBeNull();
    });
  });

  describe("replaced items", () => {
    it("should offer Edit calculation for a calculated channel", async () => {
      const ch = await createTestCalculatedChannel(client);
      await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, { client });
      expect(await screen.findByText("Edit calculation")).toBeTruthy();
    });

    it("should leave out Edit calculation when the surface replaces it", async () => {
      const ch = await createTestCalculatedChannel(client);
      await renderResourceMenu(
        <Channel.ContextMenu
          keys={[ch.key]}
          onRename={() => {}}
          replacedItems={["openCalculated"]}
        />,
        { client },
      );
      // Rename needs the same grant as Edit calculation.
      expect(await screen.findByText("Rename")).toBeTruthy();
      expect(screen.queryByText("Edit calculation")).toBeNull();
    });

    it("should leave out Edit calculation when the user cannot retrieve it", async () => {
      const ch = await createTestCalculatedChannel(client);
      const user = await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
        update: [channel.TYPE_RESOURCE_ID],
      });
      await renderResourceMenu(
        <Channel.ContextMenu keys={[ch.key]} onRename={() => {}} />,
        { client: user },
      );
      expect(await screen.findByText("Rename")).toBeTruthy();
      expect(screen.queryByText("Edit calculation")).toBeNull();
    });
  });
});
