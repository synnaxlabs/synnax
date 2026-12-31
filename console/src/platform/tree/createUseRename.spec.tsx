// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, renderHook, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Tree } from "@/platform/tree";
import { createResource } from "@/platform/tree/testutil";
import {
  awaitTextEditing,
  commitTextEdit,
  createConsoleWrapper,
  findEditableText,
} from "@/testutil";

const client = createTestClient();

const useRename = Tree.createUseRename({
  useUpdate: Channel.useRename,
  convertKey: Number,
});

const createChannel = async () =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.TIMESTAMP,
  });

interface Harness {
  /** ID of the tree item the rename puts into edit mode. */
  itemID: string;
  rename: () => Promise<void>;
}

const setup = async (
  ch: channel.Channel,
  nodeKey = resource.idToString(channel.resourceID(ch.key)),
): Promise<Harness> => {
  const itemID = List.itemNameID(nodeKey);
  const target = {
    ...createResource(channel.resourceID(ch.key), ch.name),
    key: nodeKey,
  };
  const { wrapper: Console } = await createConsoleWrapper({ client });
  // The editable item is the surface the rename drives, so it mounts alongside the
  // hook exactly as the tree mounts it in production.
  const wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      {children}
      <Text.MaybeEditable id={itemID} value={ch.name} onChange={() => {}} />
    </Console>
  );
  const { result } = renderHook(() => useRename(), { wrapper });
  return {
    itemID,
    rename: async () => {
      await act(async () => {
        result.current(target);
      });
    },
  };
};

describe("createUseRename", () => {
  it("should start editing the resource's tree item when invoked", async () => {
    const ch = await createChannel();
    const { itemID, rename } = await setup(ch);
    await rename();
    await awaitTextEditing(itemID);
  });

  it("should rename the resource on the Core once the edit is committed", async () => {
    const ch = await createChannel();
    const { itemID, rename } = await setup(ch);
    const newName = uniqueName("renamed");
    await rename();
    const el = await awaitTextEditing(itemID);
    await act(async () => {
      commitTextEdit(el, newName);
    });
    await waitFor(async () => {
      const renamed = await client.channels.retrieve(ch.key);
      expect(renamed.name).toBe(newName);
    });
  });

  it("should not rename when the edit is escaped", async () => {
    const ch = await createChannel();
    const { itemID, rename } = await setup(ch);
    await rename();
    const el = await awaitTextEditing(itemID);
    await act(async () => {
      el.textContent = "should-not-apply";
      fireEvent.keyDown(el, { key: "Escape" });
    });
    await waitFor(() =>
      expect(findEditableText(itemID).getAttribute("contenteditable")).toBe("false"),
    );
    const unchanged = await client.channels.retrieve(ch.key);
    expect(unchanged.name).toBe(ch.name);
  });

  it("should show the old name again when the Core refuses the new one", async () => {
    const ch = await createChannel();
    const { itemID, rename } = await setup(ch);
    await rename();
    const el = await awaitTextEditing(itemID);
    await act(async () => {
      commitTextEdit(el, "a".repeat(1025));
    });
    await waitFor(() => expect(findEditableText(itemID).textContent).toBe(ch.name));
    expect((await client.channels.retrieve(ch.key)).name).toBe(ch.name);
  });

  it("should edit the item of the node, not of another node of the same record", async () => {
    const ch = await createChannel();
    const { itemID, rename } = await setup(ch, "under_device");
    await rename();
    expect(itemID).toBe(List.itemNameID("under_device"));
    await awaitTextEditing(itemID);
  });
});
