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
import { act, renderHook, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import { createNIDevice } from "@/feature/ni/task/testutil";
import { renderWithDeviceForm } from "@/platform/device/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const DeviceName = () => (
  <span>{NI.Device.useViewFromConfig()?.name ?? "no device"}</span>
);

const MappedPortCount = () => {
  const dev = NI.Device.useTargetFromConfig("analogOutput");
  return (
    <span>
      {dev == null ? "no device" : `ports:${Object.keys(dev.channels.channels).length}`}
    </span>
  );
};

describe("useViewFromConfig and useTargetFromConfig", () => {
  it("should return the device the form's config names", async () => {
    const dev = await createNIDevice(client);
    await renderWithDeviceForm(<DeviceName />, { deviceKey: dev.key, client });
    await screen.findByText(dev.name);
  });

  // A device stored by another client carries only what that client wrote, and the
  // device tree caches it untyped before the form reads it.
  it("should fill the property groups a device was stored without", async () => {
    const rack = await client.racks.create({ name: uniqueName("ni_rack") });
    const dev = await client.devices.create({
      key: id.create(),
      name: uniqueName("ni_dev"),
      rack: rack.key,
      location: "Dev1",
      make: NI.Device.MAKE,
      model: "TEST-MODEL",
      configured: true,
      properties: { identifier: "dev1" },
    });
    await client.devices.retrieve(dev.key);
    await renderWithDeviceForm(<MappedPortCount />, { deviceKey: dev.key, client });
    await screen.findByText("ports:0");
  });
});

describe("useByKeys", () => {
  it("should retrieve the devices the keys name once there are keys", async () => {
    const first = await createNIDevice(client);
    const second = await createNIDevice(client);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const none: string[] = [];
    const { result, rerender } = renderHook(
      ({ keys }: { keys: string[] }) => NI.Device.useByKeys(keys),
      { wrapper, initialProps: { keys: none } },
    );
    await act(async () => {});
    expect(result.current).toBeUndefined();
    rerender({ keys: [first.key, second.key] });
    await waitFor(() =>
      expect(result.current?.map(({ key }) => key).sort()).toEqual(
        [first.key, second.key].sort(),
      ),
    );
  });
});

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
