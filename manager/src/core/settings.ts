// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { zod } from "@synnaxlabs/x";
import * as z from "zod";

export const settingsZ = z
  .object({
    port: zod.uint16,
    /** Whether other computers must use TLS. */
    encryption: z.boolean(),
    /** "none", "all", or one network, such as "192.168.1.0/24". */
    networks: z.string(),
    /** The free space at which the Core stops saving, in megabytes. */
    diskReserve: z.uint32(),
    /** Whether the Core starts its built-in Driver. */
    driver: z.boolean(),
    /** Whether the log holds the details that help to find a problem. */
    verbose: z.boolean(),
    /** Whether the Console can update the Core. */
    consoleUpdates: z.boolean(),
  })
  .partial();
/** Settings of the Core. One that is absent is unknown, or stays as it is. */
export interface Settings extends z.infer<typeof settingsZ> {}

/**
 * @returns the settings that the Core uses, or undefined when it reported none. How
 * others connect is absent when only the config file can change it.
 */
export const readSettings = (
  state: installation.State | undefined,
): Settings | undefined => {
  if (state?.settings == null) return undefined;
  const { listener, driver, verbose } = state.settings;
  // A reserve that the Core picked itself stands with the use of the disk.
  const reserve = state.settings.diskReserve ?? state.disk?.reserve;
  return {
    port: listener?.port,
    encryption: listener?.encrypted,
    networks: listener?.networks,
    diskReserve: reserve == null ? undefined : Math.round(reserve.megabytes),
    driver,
    verbose,
    consoleUpdates: state.consoleUpdates,
  };
};

/** @returns the settings of next that differ from the ones that the Core uses. */
export const diffSettings = (used: Settings, next: Settings): Settings => {
  const known = Object.entries(used).filter(([, value]) => value != null);
  const before = new Map<string, unknown>(known);
  return Object.fromEntries(
    Object.entries(next).filter(
      ([name, value]) => before.has(name) && before.get(name) !== value,
    ),
  );
};

// The bad ports of the Fetch standard. `synnax service set` refuses them too.
const BLOCKED_PORTS = new Set([
  1, 7, 9, 11, 13, 15, 17, 19, 20, 21, 22, 23, 25, 37, 42, 43, 53, 69, 77, 79, 87, 95,
  101, 102, 103, 104, 109, 110, 111, 113, 115, 117, 119, 123, 135, 137, 139, 143, 161,
  179, 389, 427, 465, 512, 513, 514, 515, 526, 530, 531, 532, 540, 548, 554, 556, 563,
  587, 601, 636, 989, 990, 993, 995, 1719, 1720, 1723, 2049, 3659, 4045, 4190, 5060,
  5061, 6000, 6566, 6665, 6666, 6667, 6668, 6669, 6679, 6697, 10080,
]);

/** @returns whether the Console, like each web browser, refuses to use the port. */
export const isPortBlocked = ({ port }: Settings): boolean =>
  port != null && BLOCKED_PORTS.has(port);

/** @returns whether the Core uses the changes now. False when there are none. */
export const isSaved = (used: Settings, changes: Settings): boolean =>
  Object.keys(changes).length > 0 &&
  Object.keys(diffSettings(used, changes)).length === 0;

/** @returns whether the Core must restart before it uses the changes. */
export const mustRestart = (changes: Settings): boolean =>
  Object.keys(changes).some((name) => name !== "consoleUpdates");

export const networkZ = z.object({
  /** What the system calls the way to the network, such as "Wi-Fi". */
  name: z.string(),
  /** The address of this computer in the network. */
  address: z.string(),
  /** The network as {@link Settings} holds it. */
  network: z.string(),
});
/** A network that this computer is on. */
export interface Network extends z.infer<typeof networkZ> {}
