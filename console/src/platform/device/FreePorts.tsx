// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/device/FreePorts.css";

import { type resource, task } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Text } from "@synnaxlabs/lyra/text";
import { stopPropagation } from "@synnaxlabs/lyra/util";
import { Access, Task } from "@synnaxlabs/pluto";
import { type ReactElement, useId } from "react";

import { CSS } from "@/platform/css";
import {
  countPorts,
  freePorts,
  type PortBank,
  type Ports,
} from "@/platform/device/ports";
import type { PortUse } from "@/platform/device/portUse";
import { useUsePort } from "@/platform/device/UsePort";

const B = "free-ports";

export interface FreePortsProps {
  device: resource.ID;
  /**
   * Returns the ports of the device and the ones that its tasks use, or null when they
   * are unknown.
   */
  portsOf: (tasks: task.Task[]) => Ports | null;
  /** The name of the device. */
  name: string;
  /** Returns the ways that a task can use the port with the name. */
  usesOf: (port: string) => PortUse[];
}

interface BankProps extends Pick<FreePortsProps, "device" | "name" | "usesOf"> {
  bank: PortBank;
}

/** The free ports of a bank. A click on one opens the dialog that uses it. */
const Bank = ({ bank, device, name, usesOf }: BankProps): ReactElement => {
  const { prefix, numbers, connector } = bank;
  const { close } = Dialog.useContext();
  const open = useUsePort();
  const canUse = Access.useUpdateGranted(task.TYPE_RESOURCE_ID);
  return (
    <div className={CSS.BE(B, "bank")}>
      <Text.Text color={9}>{prefix}</Text.Text>
      <div className={CSS.BE(B, "ports")}>
        {numbers.map((number) => {
          const port = `${prefix}${number}`;
          return canUse ? (
            <Button.Button
              key={number}
              variant="text"
              size="small"
              className={CSS.BE(B, "port")}
              aria-label={`Use ${port}`}
              tooltip={`Use ${port}`}
              onClick={() => {
                close();
                open({ device, deviceName: name, port, uses: usesOf(port) });
              }}
            >
              {number}
            </Button.Button>
          ) : (
            <Text.Text key={number} variant="numeric" className={CSS.BE(B, "port")}>
              {number}
            </Text.Text>
          );
        })}
      </div>
      {connector != null && <Text.Text color={9}>{connector}</Text.Text>}
    </div>
  );
};

/**
 * How many ports of a device its tasks use, such as "4/16". It opens the list of the
 * free ones. Hidden while the answer is unknown.
 */
export const FreePorts = ({
  device,
  portsOf,
  name,
  usesOf,
}: FreePortsProps): ReactElement | null => {
  const titleID = useId();
  // The Core leaves out the tasks that the user cannot see, whose ports would show as
  // free.
  const seesTasks = Access.useRetrieveGranted(task.TYPE_RESOURCE_ID);
  const { data: tasks } = Task.useResultMultiple(
    seesTasks ? { where: { devices: [device] } } : null,
  );
  if (tasks == null) return null;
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
          className={CSS.BE(B, "trigger")}
          aria-label={`${used} of ${total} ports used`}
          tooltip={`${used} of ${total} ports used`}
        >
          {`${used}/${total}`}
        </Dialog.Trigger>
        <Dialog.Dialog
          aria-labelledby={titleID}
          background={1}
          rounded="medium"
          className={CSS.BE(B, "dialog")}
        >
          <Text.Text
            id={titleID}
            level="small"
            color={9}
            className={CSS.BE(B, "title")}
          >
            {free.length === 0 ? "No free ports" : "Free ports"}
          </Text.Text>
          {free.map((bank) => (
            <Bank
              key={`${bank.connector ?? ""}/${bank.prefix}`}
              bank={bank}
              device={device}
              name={name}
              usesOf={usesOf}
            />
          ))}
        </Dialog.Dialog>
      </Dialog.Frame>
    </span>
  );
};
