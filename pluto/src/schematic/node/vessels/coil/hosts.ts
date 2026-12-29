// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";

/** Hosts holds the tanks with a coil, and the coils whose tank sets their scale. */
export interface Hosts {
  hosts: ReadonlySet<string>;
  fitted: ReadonlySet<string>;
}

const [HostsProvider, useHosts] = context.create<Hosts>({
  defaultValue: { hosts: new Set(), fitted: new Set() },
  displayName: "Coil.Hosts",
});

export { HostsProvider };

/** useIsHost returns whether the node is a tank that has a coil. */
export const useIsHost = (key?: string): boolean => {
  const { hosts } = useHosts();
  return key != null && hosts.has(key);
};

/** useFitted returns the keys of the coils whose tank sets their scale. */
export const useFitted = (): ReadonlySet<string> => useHosts().fitted;
