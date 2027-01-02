// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { PropsWithChildren, ReactElement } from "react";

import { Node } from "@/schematic/node";
import { useAccessoryHosts, useEnsure } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";

export const useKey = Scope.use;

export interface SuspendedProps extends PropsWithChildren {
  schematicKey: schematic.Key;
}

export const Suspended = ({ schematicKey, children }: SuspendedProps): ReactElement => {
  useEnsure({ key: schematicKey });
  const hosts = useAccessoryHosts({ key: schematicKey });
  return (
    <Scope.Provider value={schematicKey}>
      <Node.Accessories.HostsProvider value={hosts}>
        {children}
      </Node.Accessories.HostsProvider>
    </Scope.Provider>
  );
};
