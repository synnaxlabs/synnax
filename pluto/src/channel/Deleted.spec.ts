// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  channel,
  DataType,
  framer,
  type Synnax as Client,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { id, sleep, TimeSpan } from "@synnaxlabs/x";
import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/channel";
import { createAsyncSynnaxWrapper } from "@/testutil/Synnax";

const client = createTestClient();

const createChannel = async (): Promise<channel.Channel> =>
  await client.channels.create({
    name: `deleted_${id.create()}`,
    dataType: DataType.FLOAT32,
    virtual: true,
  });

const renderDeleted = async (as: Client, key: channel.Key) => {
  const wrapper = await createAsyncSynnaxWrapper({ client: as });
  return renderHook(() => Channel.useDeleted(key), { wrapper });
};

const createViewer = async (readable: channel.Key): Promise<Client> =>
  await createTestClientWithPolicy(client, {
    name: id.create(),
    objects: [
      channel.resourceID(readable),
      framer.TYPE_RESOURCE_ID,
      user.TYPE_RESOURCE_ID,
      access.role.TYPE_RESOURCE_ID,
      access.policy.TYPE_RESOURCE_ID,
    ],
    actions: ["retrieve"],
  });

const renderAnyDeleted = async (as: Client, keys: channel.Key[]) => {
  const wrapper = await createAsyncSynnaxWrapper({ client: as });
  return renderHook(({ keys }) => Channel.useAnyDeleted(keys), {
    wrapper,
    initialProps: { keys },
  });
};

describe("Channel.useDeleted", () => {
  it("should report a channel the Core deleted", async () => {
    const ch = await createChannel();
    await client.channels.delete(ch.key);
    const { result } = await renderDeleted(client, ch.key);
    await waitFor(() => expect(result.current).toBe(true));
  });

  it("should not report a channel that exists", async () => {
    const ch = await createChannel();
    const { result } = await renderDeleted(client, ch.key);
    await sleep.sleep(TimeSpan.milliseconds(300));
    expect(result.current).toBe(false);
  });

  it("should not report the zero key", async () => {
    const { result } = await renderDeleted(client, 0);
    expect(result.current).toBe(false);
  });

  it("should not report a channel the user cannot read", async () => {
    const [readable, hidden] = await Promise.all([createChannel(), createChannel()]);
    const viewer = await createViewer(readable.key);
    const { result } = await renderDeleted(viewer, hidden.key);
    await sleep.sleep(TimeSpan.milliseconds(300));
    expect(result.current).toBe(false);
  });
});

describe("Channel.useDeletedKeys", () => {
  it("should return only the deleted channels, and follow a delete", async () => {
    const [kept, gone, later] = await Promise.all([
      createChannel(),
      createChannel(),
      createChannel(),
    ]);
    await client.channels.delete(gone.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const keys = [0, kept.key, gone.key, later.key];
    const { result } = renderHook(() => Channel.useDeletedKeys(keys), { wrapper });
    await waitFor(() => expect([...result.current]).toEqual([gone.key]));
    await client.channels.delete(later.key);
    await waitFor(() =>
      expect(new Set(result.current)).toEqual(new Set([gone.key, later.key])),
    );
  });
});

describe("Channel.useAnyDeleted", () => {
  it("should report a deleted channel among several", async () => {
    const [kept, gone] = await Promise.all([createChannel(), createChannel()]);
    await client.channels.delete(gone.key);
    const { result } = await renderAnyDeleted(client, [kept.key, gone.key]);
    await waitFor(() => expect(result.current).toBe(true));
  });

  it("should report a channel that the Core deletes after the hook mounts", async () => {
    const ch = await createChannel();
    const { result } = await renderAnyDeleted(client, [ch.key]);
    await sleep.sleep(TimeSpan.milliseconds(300));
    expect(result.current).toBe(false);
    await client.channels.delete(ch.key);
    await waitFor(() => expect(result.current).toBe(true));
  });

  it("should not report channels that exist", async () => {
    const [a, b] = await Promise.all([createChannel(), createChannel()]);
    const { result } = await renderAnyDeleted(client, [a.key, b.key]);
    await sleep.sleep(TimeSpan.milliseconds(300));
    expect(result.current).toBe(false);
  });

  it("should follow a change in the channels", async () => {
    const [kept, gone] = await Promise.all([createChannel(), createChannel()]);
    await client.channels.delete(gone.key);
    const { result, rerender } = await renderAnyDeleted(client, [kept.key]);
    await sleep.sleep(TimeSpan.milliseconds(300));
    expect(result.current).toBe(false);
    rerender({ keys: [kept.key, gone.key] });
    await waitFor(() => expect(result.current).toBe(true));
    rerender({ keys: [kept.key] });
    await waitFor(() => expect(result.current).toBe(false));
  });

  it("should not report the zero key", async () => {
    const { result } = await renderAnyDeleted(client, [0]);
    expect(result.current).toBe(false);
  });

  it("should not report a channel the user cannot read", async () => {
    const [readable, hidden] = await Promise.all([createChannel(), createChannel()]);
    const viewer = await createViewer(readable.key);
    const { result } = await renderAnyDeleted(viewer, [readable.key, hidden.key]);
    await sleep.sleep(TimeSpan.milliseconds(300));
    expect(result.current).toBe(false);
  });
});
