// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("typed devices", async () => {
  const rack = await client.racks.create({ name: uniqueName("ni_rack") });
  const port = await client.channels.create({
    name: uniqueName("ni_port"),
    dataType: "float32",
    virtual: true,
  });
  const createTyped = async (): Promise<ni.device.Device> =>
    await client.ni.devices.create({
      rack: rack.key,
      name: uniqueName("ni_dev"),
      resourceName: id.create(),
      model: "PXIe-4300",
      analogInput: { channels: { 0: port.key } },
    });

  describe("useRetrieve", () => {
    it("should retrieve the device with its status", async () => {
      const dev = await createTyped();
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => NI.Device.useRetrieve({ key: dev.key }), {
        wrapper,
      });
      await waitFor(() => expect(result.current.data?.name).toBe(dev.name));
      expect(result.current.data?.status?.owner).toEqual(ni.device.resourceID(dev.key));
    });
  });

  describe("useRename", () => {
    it("should rename the device and keep its configuration", async () => {
      const dev = await createTyped();
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => NI.Device.useRename(), { wrapper });
      const name = uniqueName("renamed");
      await act(async () => {
        await result.current.updateAsync({ key: dev.key, name });
      });
      const stored = await client.ni.devices.retrieve({ key: dev.key });
      expect(stored.name).toBe(name);
      expect(stored.analogInput.channels).toEqual({ 0: port.key });
    });
  });

  describe("useSave", () => {
    it("should name the device, set its identifier, and keep its ports", async () => {
      const dev = await createTyped();
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => NI.Device.useSave(), { wrapper });
      const name = uniqueName("configured");
      await act(async () => {
        await result.current.updateAsync({ key: dev.key, name, identifier: "dev1" });
      });
      const stored = await client.ni.devices.retrieve({ key: dev.key });
      expect(stored.name).toBe(name);
      expect(stored.identifier).toBe("dev1");
      expect(stored.analogInput.channels).toEqual({ 0: port.key });
    });
  });

  describe("useChangeIdentifier", () => {
    it("should change the identifier and keep the name", async () => {
      const dev = await createTyped();
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => NI.Device.useChangeIdentifier(), {
        wrapper,
      });
      await act(async () => {
        await result.current.updateAsync({ key: dev.key, identifier: "dev2" });
      });
      const stored = await client.ni.devices.retrieve({ key: dev.key });
      expect(stored.identifier).toBe("dev2");
      expect(stored.name).toBe(dev.name);
    });
  });

  describe("useConfigureMany", () => {
    it("should not give a device the identifier of a LabJack device", async () => {
      const letters = Array.from({ length: 4 }, () =>
        String.fromCharCode(97 + Math.floor(Math.random() * 26)),
      ).join("");
      const digits = String(10 + Math.floor(Math.random() * 90));
      const full = `${letters}${digits}`;
      const dev = await client.ni.devices.create({
        rack: rack.key,
        name: uniqueName("ni_dev"),
        resourceName: id.create(),
        model: "USB-6000",
        alias: full,
      });
      await client.labjack.devices.create({
        rack: rack.key,
        name: uniqueName("t7"),
        serial: Math.floor(Math.random() * 400_000) * 10_000 + 7,
        connection: "LJM_ctUSB",
        model: "t7",
        ports: { model: "t7" },
        identifier: full,
      });
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => NI.Device.useConfigureMany(), { wrapper });
      await act(async () => {
        await result.current.updateAsync([dev.key]);
      });
      const stored = await client.ni.devices.retrieve({ key: dev.key });
      expect(stored.identifier).toBe(`${letters[0]}${digits}`);
    });
  });

  describe("useDelete", () => {
    it("should delete the device", async () => {
      const dev = await createTyped();
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => NI.Device.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(dev.key);
      });
      await expect(
        client.ni.devices.retrieve({ where: { key: { eq: dev.key } } }),
      ).resolves.toEqual([]);
    });
  });
});
