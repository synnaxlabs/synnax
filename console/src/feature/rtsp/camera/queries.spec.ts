// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rtsp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { RTSP } from "@/feature/rtsp";
import { createCamera, createRack } from "@/feature/rtsp/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("RTSP camera queries", async () => {
  const rack = await createRack(client);

  describe("useRetrieve", () => {
    it("should retrieve the camera with its status", async () => {
      const camera = await createCamera(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(
        () => RTSP.Camera.useRetrieve({ key: camera.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(result.current.data?.name).toBe(camera.name));
      expect(result.current.data?.status?.owner).toEqual(
        rtsp.camera.resourceID(camera.key),
      );
    });
  });

  describe("useRename", () => {
    it("should rename the camera", async () => {
      const camera = await createCamera(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => RTSP.Camera.useRename(), { wrapper });
      const name = uniqueName("renamed");
      await act(async () => {
        await result.current.updateAsync({ key: camera.key, name });
      });
      expect((await client.rtsp.cameras.retrieve({ key: camera.key })).name).toBe(name);
    });
  });

  describe("useDelete", () => {
    it("should delete the camera", async () => {
      const camera = await createCamera(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => RTSP.Camera.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(camera.key);
      });
      await expect(
        client.rtsp.cameras.retrieve({ where: { key: { eq: camera.key } } }),
      ).resolves.toEqual([]);
    });
  });

  describe("useForm", () => {
    it("should keep one key across a retried create", async () => {
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const name = uniqueName("camera");
      const missingRack = 4_000_000;
      const { result } = renderHook(
        () =>
          RTSP.Camera.useForm({
            query: null,
            initialValues: {
              ...RTSP.Camera.ZERO_FORM_VALUES,
              name,
              rack: missingRack,
              address: { host: "10.0.0.7", port: 8554 },
            },
          }),
        { wrapper },
      );
      const { formPath } = RTSP.Camera;
      expect(await act(async () => await result.current.saveAsync())).toBe(false);
      const key = result.current.form.get(formPath.key).value;
      expect(key).not.toBe("");
      act(() => result.current.form.set(formPath.rack, rack.key));
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      expect(result.current.form.get(formPath.key).value).toBe(key);
      const cameras = await client.rtsp.cameras.retrieve({
        where: { name: { eq: name } },
      });
      expect(cameras.map((s) => s.key)).toEqual([key]);
    });

    it("should remove a stream on a retry after a refused save", async () => {
      const channel = await client.channels.create({
        name: uniqueName("video"),
        dataType: "video",
        virtual: true,
      });
      const camera = await createCamera(client, rack.key, {
        reads: [{ key: "old", path: "/old", channel: channel.key }],
      });
      const readStored = async () =>
        (await client.rtsp.cameras.retrieve({ key: camera.key })).reads;
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(
        () => RTSP.Camera.useForm({ query: { key: camera.key } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toBe("success"));
      const { formPath } = RTSP.Camera;
      const missingRack = 4_000_000;
      act(() => {
        result.current.form.set(formPath.removedReads, ["old"]);
        result.current.form.set(formPath.rack, missingRack);
      });
      expect(await act(async () => await result.current.saveAsync())).toBe(false);
      expect(await readStored()).toEqual(camera.reads);
      act(() => result.current.form.set(formPath.rack, rack.key));
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      expect(await readStored()).toEqual([]);
    });

    it("should move a stored camera to another rack", async () => {
      const camera = await createCamera(client, rack.key);
      const other = await createRack(client);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(
        () => RTSP.Camera.useForm({ query: { key: camera.key } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toBe("success"));
      act(() => result.current.form.set(RTSP.Camera.formPath.rack, other.key));
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      const stored = await client.rtsp.cameras.retrieve({ key: camera.key });
      expect(stored.rack).toBe(other.key);
    });

    it("should update a camera whose create committed before a lost reply", async () => {
      const camera = await createCamera(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const name = uniqueName("renamed");
      const { result } = renderHook(
        () =>
          RTSP.Camera.useForm({
            query: null,
            initialValues: RTSP.Camera.formSchema.parse({
              ...camera,
              name,
              removedReads: [],
            }),
          }),
        { wrapper },
      );
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      const stored = await client.rtsp.cameras.retrieve({ key: camera.key });
      expect(stored.name).toBe(name);
      expect(stored.address).toEqual(camera.address);
    });
  });
});
