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
