// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { PropsWithChildren, ReactElement } from "react";

import { CoilHostsProvider } from "@/schematic/assembly/coilHosts";
import { useCoilHosts, useEnsure } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";

export const useKey = Scope.use;

export interface SuspendedProps extends PropsWithChildren {
  schematicKey: schematic.Key;
}

export const Suspended = ({ schematicKey, children }: SuspendedProps): ReactElement => {
  useEnsure({ key: schematicKey });
  const hosts = useCoilHosts({ key: schematicKey });
  return (
    <Scope.Provider value={schematicKey}>
      <CoilHostsProvider value={hosts}>{children}</CoilHostsProvider>
    </Scope.Provider>
  );
};
