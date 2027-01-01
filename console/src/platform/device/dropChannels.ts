// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";

import { useChangeSource } from "@/platform/device/ChangeSource";
import { sourceLinesOf } from "@/platform/device/sourceLines";
import type { Tree } from "@/platform/tree";

/** Lets the channels of a device drop on another device of the same type. */
export const canDropChannels: Tree.CanDrop = ({ destination, moved }) =>
  moved.every(
    ({ id, ancestors: [parent] }) =>
      id.type === "channel" && parent.type === destination.id.type,
  );

/**
 * Returns the drop of channels on a device. It opens the dialog that changes their
 * source, with the device picked, and changes nothing on its own.
 */
export const useDropChannels = (): Tree.Drop => {
  const changeSource = useChangeSource();
  const addStatus = Status.useAdder();
  return async ({ client, destination: { id, name }, items }) => {
    const channels = await client.channels.retrieve({
      where: { key: { in: items.map((item) => Number(item.id.key)) } },
      includeUses: true,
    });
    // Tasks can use a channel on several devices, and only the one it left changes.
    const left = new Set(
      items.map((item) => `${item.id.key}/${resource.idToString(item.ancestors[0])}`),
    );
    const lines = sourceLinesOf(channels).filter(
      ({ channels, device }) =>
        device.key !== id.key &&
        channels.some(({ key }) => left.has(`${key}/${resource.idToString(device)}`)),
    );
    if (lines.length > 0) {
      changeSource({ lines, device: id.key });
      return;
    }
    addStatus({
      variant: "warning",
      name,
      message: "No source to change",
      description:
        "A channel can only go to a device of the kind that its task reads or writes.",
    });
  };
};
