// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";
import { createTestClient, newStoredChannel } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Device } from "@/platform/device";

const client = createTestClient();

describe("Device.listChannels", () => {
  it("should keep the resource of a channel when another on a wide port changes", async () => {
    const rack = await client.racks.create({ name: uniqueName("rack") });
    const device = await client.ni.devices.create({
      rack: rack.key,
      name: uniqueName("ni"),
      resourceName: uniqueName("resource"),
      model: "PXIe-6509",
    });
    const channels = [await newStoredChannel(client), await newStoredChannel(client)];
    await rack.createTask({
      name: uniqueName("read"),
      type: "ni_digital_read",
      config: {
        channels: channels.map((ch, line) => ({
          key: `${line}`,
          device: device.key,
          channel: ch.key,
          port: 0,
          line,
        })),
      },
    });
    const id = ni.device.resourceID(device.key);
    const [source] = Device.listChannels({ client, id, root: id });
    onTestFinished(source.onChange(() => {}));
    const { resources: before } = await source.retrieve();
    expect(before.map(({ place }) => place?.wide)).toEqual([true, true]);
    const [changed, still] = channels;
    const renamed = uniqueName("renamed");
    await client.channels.rename(changed.key, renamed);
    await vi.waitFor(() =>
      expect(source.getCached()?.resources.map(({ name }) => name)).toContain(renamed),
    );
    const find = (resources = before) =>
      resources.find(({ id: { key } }) => key === String(still.key));
    expect(find(source.getCached()?.resources)).toBe(find());
  });
});
