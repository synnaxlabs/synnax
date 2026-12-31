// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, NotFoundError, type task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import type { Device } from "@/platform/device";
import { ADAPTER, createTestDevice } from "@/platform/device/testutil";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

describe("createUseReplace", () => {
  const replace = async (
    key: string,
    replacement: string,
    ports?: task.NewPort[],
  ): Promise<Device.ReplaceResult[]> => {
    const { wrapper } = await createConsoleWrapper({ client });
    const results: Device.ReplaceResult[] = [];
    const { result } = renderHook(
      () =>
        ADAPTER.useReplace({
          afterSuccess: ({ data }) => {
            results.push(data);
          },
        }),
      { wrapper },
    );
    await act(async () => {
      await result.current.updateAsync({ key, replacement, ports });
    });
    return results;
  };

  it("should replace the hardware and need no restart without tasks", async () => {
    const old = await createTestDevice(client);
    const next = await createTestDevice(client, { configured: false, rack: old.rack });
    expect(await replace(old.key, next.key)).toEqual([
      { key: old.key, replacement: next.key, restart: false },
    ]);
    const { name, resourceName } = await client.ni.devices.retrieve(old.key);
    expect({ name, resourceName }).toEqual({
      name: old.name,
      resourceName: next.resourceName,
    });
    await expect(client.ni.devices.retrieve(next.key)).rejects.toThrow(NotFoundError);
  });

  it("should need a restart when a task uses the device", async () => {
    const old = await createTestDevice(client);
    const next = await createTestDevice(client, { configured: false, rack: old.rack });
    const rack = await client.racks.retrieve({ key: old.rack });
    await rack.createTask({
      name: uniqueName("read"),
      type: "ni_analog_read",
      config: {
        channels: [{ type: "ai_voltage", key: "a", device: old.key, port: 0 }],
      },
    });
    const [{ restart }] = await replace(old.key, next.key);
    expect(restart).toBe(true);
  });

  it("should need no restart when the replace leaves no channel on", async () => {
    const old = await createTestDevice(client);
    const next = await client.ni.devices.create({
      rack: old.rack,
      name: uniqueName("no_ports"),
      resourceName: uniqueName("no_ports"),
      model: "NO PORTS",
      hardware: ni.device.hardwareZ.parse({}),
    });
    const channel = await client.channels.create({
      name: uniqueName("input").replaceAll("-", "_"),
      dataType: "float32",
      virtual: true,
    });
    const rack = await client.racks.retrieve({ key: old.rack });
    await rack.createTask({
      name: uniqueName("read"),
      type: "ni_analog_read",
      config: {
        channels: [
          {
            type: "ai_voltage",
            key: "a",
            device: old.key,
            port: 0,
            channel: channel.key,
          },
        ],
      },
    });
    const [{ restart }] = await replace(old.key, next.key, [{ channel: channel.key }]);
    expect(restart).toBe(false);
  });
});
