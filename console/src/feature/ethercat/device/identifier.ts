// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax } from "@synnaxlabs/client";
import { strings } from "@synnaxlabs/x";

import { Device } from "@/platform/device";

/** Something whose identifier prefixes the names of its channels. */
export interface Holder {
  key: string;
  name: string;
  identifier?: string;
  /** Whether it is an EtherCAT slave, which the messages call a module. */
  module: boolean;
}

const prefixOf = ({ identifier }: Pick<Holder, "identifier">): string | null =>
  Device.channelPrefix({ properties: { identifier } });

/**
 * @returns every EtherCAT slave, typed NI and LabJack device, and generic device, as
 * holders of identifiers.
 */
export const retrieveHolders = async (client: Synnax): Promise<Holder[]> => {
  const [slaves, niDevices, labjackDevices, devices] = await Promise.all([
    client.ethercat.slaves.retrieve({}),
    client.ni.devices.retrieve({}),
    client.labjack.devices.retrieve({}),
    client.devices.retrieve({}),
  ]);
  return [
    ...slaves.map(({ key, name, identifier }) => ({
      key,
      name,
      identifier,
      module: true,
    })),
    ...[...niDevices, ...labjackDevices].map(({ key, name, identifier }) => ({
      key,
      name,
      identifier,
      module: false,
    })),
    ...devices.map(({ key, name, properties }) => ({
      key,
      name,
      identifier: Device.channelPrefix({ properties }) ?? undefined,
      module: false,
    })),
  ];
};

/**
 * @returns the holder other than the slave whose identifier gives the same channel
 * names, or undefined. A slave with no identifier clashes with none.
 */
export const findClash = <H extends Holder>(
  slave: Pick<Holder, "key" | "identifier">,
  holders: H[],
): H | undefined => {
  const prefix = prefixOf(slave);
  if (prefix == null) return undefined;
  return holders.find((h) => h.key !== slave.key && prefixOf(h) === prefix);
};

const nameOf = ({ name, module }: Holder): string =>
  `${module ? "module" : "device"} ${name}`;

/** @returns why the slave cannot start while the other holder has its identifier. */
export const clashProblem = (slave: Holder, other: Holder): string =>
  `${strings.capitalize(nameOf(other))} has an identifier that gives the same ` +
  `channel names as ${nameOf(slave)}. In Configure, change the identifier of one of ` +
  "them.";

/** @returns why a slave cannot take an identifier that the other holder has. */
export const clashMessage = (other: Holder): string =>
  `${strings.capitalize(nameOf(other))} has an identifier that gives the same ` +
  "channel names. Pick another identifier.";
