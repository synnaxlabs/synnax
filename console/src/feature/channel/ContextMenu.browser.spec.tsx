// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, NotFoundError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Menu } from "@synnaxlabs/lyra/menu";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Channel } from "@/feature/channel";
import { waitForDelete } from "@/feature/channel/testutil";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { findModalButton, renderResourceMenu } from "@/platform/tree/testutil";
import { createTestClientWithGrants } from "@/testutil";

const client = createTestClient();

const createChannel = async () =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.TIMESTAMP,
    isIndex: true,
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
      <Channel.ContextMenu keys={[builtin.key]} onRename={() => {}} />,
      { client },
    );
    expect(await screen.findByText("Copy link")).toBeTruthy();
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

  describe("description", () => {
    it("should save the description that Edit description takes", async () => {
      const ch = await createChannel();
      await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, { client });
      fireEvent.click(await screen.findByText("Edit description"));
      const input = await screen.findByRole("textbox", { name: "Description" });
      fireEvent.change(input, { target: { value: "Time of the inlet samples" } });
      fireEvent.click(findModalButton("Save"));
      await waitFor(async () =>
        expect((await client.channels.retrieve(ch.key)).description).toBe(
          "Time of the inlet samples",
        ),
      );
    });

    it("should leave Edit description out for a user who may not update the channel", async () => {
      const ch = await createChannel();
      const subject = await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
        delete: [channel.resourceID(ch.key)],
      });
      await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, {
        client: subject,
      });
      // Delete proves the grants answered, so the missing update grant is the gate.
      expect(await screen.findByText("Delete")).toBeTruthy();
      expect(screen.queryByText("Edit description")).toBeNull();
    });

    it("should leave Edit description out for a built-in channel", async () => {
      const [builtin] = await client.channels.retrieve({ builtin: true, limit: 1 });
      assertDefined(builtin);
      await renderResourceMenu(
        <Channel.ContextMenu
          keys={[builtin.key]}
          editMenuItems={<Menu.Item itemKey="control">Update granted</Menu.Item>}
        />,
        { client },
      );
      // The surface's item proves the update grant answered, so built-in is the gate.
      expect(await screen.findByText("Update granted")).toBeTruthy();
      expect(screen.queryByText("Edit description")).toBeNull();
    });

    it("should leave Edit description out for two channels", async () => {
      const [a, b] = await Promise.all([createChannel(), createChannel()]);
      await renderResourceMenu(
        <Channel.ContextMenu
          keys={[a.key, b.key]}
          editMenuItems={<Menu.Item itemKey="control">Update granted</Menu.Item>}
        />,
        { client },
      );
      // The surface's item proves the update grant answered, so the count is the gate.
      expect(await screen.findByText("Update granted")).toBeTruthy();
      expect(screen.queryByText("Edit description")).toBeNull();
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
