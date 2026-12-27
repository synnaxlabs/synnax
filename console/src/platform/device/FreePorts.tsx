// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/device/FreePorts.css";

import type { resource, task } from "@synnaxlabs/client";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { stopPropagation } from "@synnaxlabs/lyra/util";
import { Channel, Task } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { channelsOn, pointsOn } from "@/platform/device/listChannels";
import { countPorts, formatBank, freePorts, type Ports } from "@/platform/device/ports";

const B = "free-ports";

export interface FreePortsProps {
  device: resource.ID;
  /**
   * Returns the ports of the device and the ones that its tasks use, or null when they
   * are unknown.
   */
  portsOf: (tasks: task.Task[]) => Ports | null;
}

/**
 * How many ports of a device its tasks use, such as "4/16". It opens the list of the
 * free ones. Hidden while the answer is unknown.
 */
export const FreePorts = ({ device, portsOf }: FreePortsProps): ReactElement | null => {
  const { data: tasks } = Task.useResultMultiple({ where: { devices: [device] } });
  const { data: channels } = Channel.useResultMultiple(channelsOn(device));
  if (tasks == null || channels == null) return null;
  // A channel with no point here belongs to a task that the user cannot see, whose
  // ports would show as free.
  if (channels.some(({ uses }) => pointsOn(device, uses ?? []).length === 0))
    return null;
  const ports = portsOf(tasks);
  if (ports == null) return null;
  const { used, total } = countPorts(ports);
  if (total === 0) return null;
  const free = freePorts(ports);
  return (
    <span
      className={CSS.B(B)}
      onClick={stopPropagation}
      onDoubleClick={stopPropagation}
    >
      <Dialog.Frame>
        <Dialog.Trigger
          variant="text"
          size="small"
          textColor={9}
          hideCaret
          aria-label={`${used} of ${total} ports used`}
          tooltip={`${used} of ${total} ports used`}
        >
          {`${used}/${total}`}
        </Dialog.Trigger>
        <Dialog.Dialog background={1} rounded="medium" className={CSS.BE(B, "dialog")}>
          <Text.Text level="small" color={9}>
            {free.length === 0 ? "No free ports" : "Free ports"}
          </Text.Text>
          {free.map((bank) => (
            <Flex.Box
              key={`${bank.connector ?? ""}/${bank.prefix}`}
              x
              justify="between"
              gap="large"
            >
              <Text.Text variant="numeric">{formatBank(bank)}</Text.Text>
              {bank.connector != null && (
                <Text.Text color={9}>{bank.connector}</Text.Text>
              )}
            </Flex.Box>
          ))}
        </Dialog.Dialog>
      </Dialog.Frame>
    </span>
  );
};
