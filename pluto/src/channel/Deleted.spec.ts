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
  type Synnax,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { id, sleep, TimeSpan } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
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

const renderDeleted = async (as: Synnax, key: channel.Key) => {
  const wrapper = await createAsyncSynnaxWrapper({ client: as });
  return renderHook(() => Channel.useDeleted(key), { wrapper });
};

const createViewer = async (readable: channel.Key): Promise<Synnax> =>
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

const renderDeletedKeys = async (as: Synnax, keys: channel.Key[]) => {
  const wrapper = await createAsyncSynnaxWrapper({ client: as });
  return renderHook(({ keys }) => [...Channel.useDeletedKeys(keys)], {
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

  it("should not render again when a user edits the channel", async () => {
    const ch = await createChannel();
    const wrapper = await createAsyncSynnaxWrapper({ client });
    let renders = 0;
    const { result } = renderHook(
      () => {
        renders++;
        return Channel.useDeleted(ch.key);
      },
      { wrapper },
    );
    const before = renders;
    const description = "Tank pressure";
    await act(
      async () =>
        await client.channels.dispatch(
          ch.key,
          channel.set({ path: ["description"], value: description }),
        ),
    );
    expect(client.channels.watch(ch.key).getCached()).toMatchObject({ description });
    expect(result.current).toBe(false);
    expect(renders).toEqual(before);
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
    const keys = [0, kept.key, gone.key, later.key];
    const { result } = await renderDeletedKeys(client, keys);
    await waitFor(() => expect(result.current).toEqual([gone.key]));
    await client.channels.delete(later.key);
    await waitFor(() =>
      expect(new Set(result.current)).toEqual(new Set([gone.key, later.key])),
    );
  });

  it("should follow a change in the channels", async () => {
    const [kept, gone] = await Promise.all([createChannel(), createChannel()]);
    await client.channels.delete(gone.key);
    const { result, rerender } = await renderDeletedKeys(client, [kept.key]);
    await sleep.sleep(TimeSpan.milliseconds(300));
    expect(result.current).toEqual([]);
    rerender({ keys: [kept.key, gone.key] });
    await waitFor(() => expect(result.current).toEqual([gone.key]));
    rerender({ keys: [kept.key] });
    expect(result.current).toEqual([]);
  });
});

describe("Channel.useDeleted and Channel.useDeletedKeys without an answer", () => {
  it("should not report the zero key", async () => {
    const one = await renderDeleted(client, 0);
    const many = await renderDeletedKeys(client, [0]);
    await sleep.sleep(TimeSpan.milliseconds(300));
    expect(one.result.current).toBe(false);
    expect(many.result.current).toEqual([]);
  });

  it("should not report a channel the user cannot read", async () => {
    const [readable, hidden] = await Promise.all([createChannel(), createChannel()]);
    const viewer = await createViewer(readable.key);
    const one = await renderDeleted(viewer, hidden.key);
    const many = await renderDeletedKeys(viewer, [readable.key, hidden.key]);
    await sleep.sleep(TimeSpan.milliseconds(300));
    expect(one.result.current).toBe(false);
    expect(many.result.current).toEqual([]);
  });
});
