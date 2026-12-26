// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, NotFoundError, query, video } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id, uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { assert, beforeEach, describe, expect, it } from "vitest";

import {
  createAsyncSynnaxWrapper,
  expectMultiple,
  expectMultipleRename,
  renderHookSuspended,
} from "@/testutil";
import { Video } from "@/video";

const client = createTestClient();

describe("video queries", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  const createProject = async () =>
    await client.projects.create({ name: `video_${uuid.create()}` });

  const createVideo = async (overrides: Partial<video.New> = {}) => {
    const { key: project } = await createProject();
    return await client.videos.create({ project, name: "Pad", ...overrides });
  };

  const createChannel = async () =>
    await client.channels.create({
      name: id.create(),
      dataType: DataType.VIDEO,
      virtual: true,
    });

  it("should read the name and the channel of a view", async () => {
    const { key: channel } = await createChannel();
    const { key } = await createVideo({ channel });
    const { result } = await renderHookSuspended(
      () => ({ name: Video.useName({ key }), channel: Video.useChannel({ key }) }),
      { wrapper },
    );
    await waitFor(() => expect(result.current).toEqual({ name: "Pad", channel }));
  });

  it("should retrieve several views, and follow a rename of one", async () => {
    const [a, b] = await Promise.all([createVideo(), createVideo()]);
    await expectMultiple(Video.useMultiple, [a.key, b.key], wrapper);
    await expectMultipleRename(
      Video.useMultiple,
      [a.key, b.key],
      async (key, name) => await client.videos.rename(key, name),
      wrapper,
    );
  });

  it("should create a view", async () => {
    const { key: project } = await createProject();
    const { result } = renderHook(() => Video.useCreate(), { wrapper });
    const key = uuid.create();
    await act(
      async () => await result.current.updateAsync({ key, project, name: "Pad" }),
    );
    expect((await client.videos.retrieve(key)).name).toBe("Pad");
  });

  it("should number a taken name and cache the stored one", async () => {
    const { key: project } = await createProject();
    await client.videos.create({ name: "taken", project });
    const { result } = renderHook(() => Video.useCreate(), { wrapper });
    const key = uuid.create();
    await act(
      async () => await result.current.updateAsync({ key, project, name: "taken" }),
    );
    expect(result.current.data?.name).toEqual("taken (1)");
    const cached = client.videos.watch(key).getCached();
    assert(query.isLive(cached));
    expect(cached.name).toEqual("taken (1)");
  });

  it("should rename a view", async () => {
    const { key } = await createVideo();
    const { result } = renderHook(() => Video.useRename(), { wrapper });
    await act(async () => await result.current.updateAsync({ key, name: "Stand" }));
    expect((await client.videos.retrieve(key)).name).toBe("Stand");
  });

  it("should delete several views", async () => {
    const [a, b] = await Promise.all([createVideo(), createVideo()]);
    const { result } = renderHook(() => Video.useDelete(), { wrapper });
    await act(async () => await result.current.updateAsync([a.key, b.key]));
    await expect(client.videos.retrieve(a.key)).rejects.toThrow(NotFoundError);
    await expect(client.videos.retrieve(b.key)).rejects.toThrow(NotFoundError);
  });

  it("should change the channel of a view, undo it, and redo it", async () => {
    const { key: channel } = await createChannel();
    const { key } = await createVideo();
    const { result } = await renderHookSuspended(
      () => ({
        channel: Video.useChannel({ key }),
        dispatch: Video.useSingleDispatch({ key }),
        undo: Video.useUndo({ key }),
        redo: Video.useRedo({ key }),
      }),
      { wrapper },
    );
    await waitFor(() => expect(result.current).not.toBeNull());
    const before = result.current.channel;
    act(() =>
      result.current.dispatch(video.set({ path: ["channel"], value: channel })),
    );
    await waitFor(() => expect(result.current.channel).toBe(channel));
    await waitFor(async () =>
      expect((await client.videos.retrieve(key)).channel).toBe(channel),
    );
    act(() => result.current.undo.undo());
    await waitFor(() => expect(result.current.channel).toEqual(before));
    act(() => result.current.redo.redo());
    await waitFor(() => expect(result.current.channel).toBe(channel));
  });
});
