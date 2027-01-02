// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";

/** Hosts holds the tanks with a coil, the tanks with a jacket, and the coils whose tank
 * sets their scale. */
export interface Hosts {
  coiled: ReadonlySet<string>;
  jacketed: ReadonlySet<string>;
  fitted: ReadonlySet<string>;
}

const [HostsProvider, useHosts] = context.create<Hosts>({
  defaultValue: { coiled: new Set(), jacketed: new Set(), fitted: new Set() },
  displayName: "Accessories.Hosts",
});

export { HostsProvider };

/** useHasCoil returns whether the node is a tank that has a coil. */
export const useHasCoil = (key?: string): boolean => {
  const { coiled } = useHosts();
  return key != null && coiled.has(key);
};

/** useHasJacket returns whether the node is a tank that has a jacket. */
export const useHasJacket = (key: string): boolean => useHosts().jacketed.has(key);

/** useFitted returns the keys of the coils whose tank sets their scale. */
export const useFitted = (): ReadonlySet<string> => useHosts().fitted;
