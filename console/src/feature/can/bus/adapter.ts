// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { can } from "@synnaxlabs/client";
import { deep } from "@synnaxlabs/x";

/** The name of each backend, as its maker writes it. */
export const BACKEND_NAMES: Record<can.bus.Backend, string> = {
  socketcan: "SocketCAN",
  kvaser: "Kvaser",
  gs_usb: "gs_usb",
};

/** An adapter that a bus finds by its serial number, not by a name of the host. */
type SerialAdapter = Exclude<can.bus.Adapter, can.bus.SocketcanAdapter>;

const join = (parts: (string | undefined)[]): string =>
  parts.filter((p) => p != null).join(" · ");

// The makers of adapters print the numbers of the interfaces from 1.
const channelOf = ({ interface: index }: SerialAdapter): string => `CH ${index + 1}`;

/** @returns the name of the interface of a stored bus, such as "can0". */
export const nameAdapter = (adapter: can.bus.Adapter): string => {
  if (adapter.backend === "socketcan") return adapter.interface;
  return join([
    BACKEND_NAMES[adapter.backend],
    adapter.serial === 0 ? undefined : `SN ${adapter.serial}`,
    channelOf(adapter),
  ]);
};

/** The text of an interface that a Driver found. */
export interface InterfaceText {
  name: string;
  /** What tells the interface apart from others with its name. Empty when unknown. */
  detail: string;
  /** The name and the detail in one line. */
  label: string;
}

/**
 * @param found - Every interface that the Driver found. An interface shows its number
 * only when its adapter has more than one.
 */
export const describeInterface = (
  { adapter, product, serial }: can.Interface,
  found: can.Interface[],
): InterfaceText => {
  const sn = serial == null ? undefined : `SN ${serial}`;
  if (adapter.backend === "socketcan") {
    const name = adapter.interface;
    return { name, detail: join([product, sn]), label: name };
  }
  const siblings = found.filter(({ adapter: a }) =>
    deep.equal({ ...a, interface: 0 }, { ...adapter, interface: 0 }),
  );
  const name = product ?? BACKEND_NAMES[adapter.backend];
  const detail = join([sn, siblings.length > 1 ? channelOf(adapter) : undefined]);
  return { name, detail, label: detail === "" ? name : join([name, detail]) };
};
