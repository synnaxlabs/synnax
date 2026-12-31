// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare } from "@synnaxlabs/x";

import type { Found } from "@/platform/device/integration";

const byName = compare.by((d: Found) => d.name, compare.natural);
const byConfigured = (a: Found, b: Found): number =>
  Number(a.configured) - Number(b.configured);

/**
 * Returns the connected devices that fit in the place of the old device: the ones of
 * its model first, then the ones that nobody configured, then in order of name.
 */
export const findReplacements = (old: Found, found: Found[]): Found[] =>
  found
    .filter((d) => d.key !== old.key && d.fit === old.fit && d.connected)
    .sort(
      compare.chain(
        (a, b) => Number(a.model !== old.model) - Number(b.model !== old.model),
        byConfigured,
        byName,
      ),
    );

/**
 * Returns the devices of its model whose place the new device can take, in order of
 * name: the configured ones that are on but not connected. A device that is not
 * connected or that the user configured takes the place of none.
 */
export const findReplaceable = (device: Found, found: Found[]): Found[] => {
  if (!device.connected || device.configured) return [];
  return found
    .filter(
      (d) =>
        d.key !== device.key &&
        d.fit === device.fit &&
        d.model === device.model &&
        d.configured &&
        d.disabled !== true &&
        !d.connected,
    )
    .sort(byName);
};
