// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, Synnax } from "@synnaxlabs/client";
import { deep } from "@synnaxlabs/x";

import { Device } from "@/feature/ni/device";
import { exists } from "@/feature/ni/task/configureRead";
import { Task } from "@/platform/task";

type Kind = "analogOutput" | "digitalOutput";

type Role = "command" | "state";

/** How a write task stores the command and state channels of its kind on a device. */
export interface WriteSpec<C extends Task.Channel> {
  kind: Kind;
  dataType: channel.New["dataType"];
  /** The role whose channels to create first. A failed create then creates no other. */
  first: Role;
  /** The key of a channel's port or line among the channels of its device. */
  keyOf: (channel: C) => string;
  names: Record<Role, (channel: C, device: Device.View) => string>;
}

/**
 * Creates the command and state channels that the channels of a write task need on the
 * device, and stores them on the device.
 */
export const configureWriteDevice = async <C extends Task.Channel>(
  client: Synnax,
  dev: Device.Target<Kind>,
  channels: C[],
  spec: WriteSpec<C>,
): Promise<void> => {
  const stored = dev.channels;
  const before = deep.copy(stored);
  const toCreate: Record<Role, C[]> = { command: [], state: [] };
  for (const c of Task.firstPerPort(channels, spec.keyOf)) {
    const pair = stored.channels[spec.keyOf(c)];
    if (pair == null || !(await exists(client, pair.state))) toCreate.state.push(c);
    if (pair == null || !(await exists(client, pair.command))) toCreate.command.push(c);
  }
  const roles: Role[] =
    spec.first === "state" ? ["state", "command"] : ["command", "state"];
  let modified = false;
  try {
    for (const role of roles) {
      const pending = toCreate[role];
      if (pending.length === 0) continue;
      modified = true;
      const created = await client.channels.create(
        pending.map((c) => ({
          name: spec.names[role](c, dev),
          dataType: spec.dataType,
        })),
      );
      created.forEach(({ key }, i) => {
        const port = spec.keyOf(pending[i]);
        const pair = stored.channels[port] ?? { state: 0, command: 0 };
        stored.channels[port] = { ...pair, [role]: key };
      });
    }
  } finally {
    if (modified)
      await Device.writeChannels(client, dev.key, spec.kind, before, stored);
  }
};
