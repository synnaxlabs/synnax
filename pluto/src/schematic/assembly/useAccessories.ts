// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query } from "@synnaxlabs/client";

import {
  accessoriesOf,
  type Accessory,
  attach,
  isHost,
} from "@/schematic/assembly/actions";
import {
  COIL_MIN_HEIGHT,
  COIL_MIN_WIDTH,
  fitsCoil,
} from "@/schematic/assembly/geometry";
import { Group } from "@/schematic/group";
import {
  useAllEdges,
  useAllNodes,
  usePinned,
  useSingleDispatch,
} from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { Synnax } from "@/synnax";

/** useAccessories adds a part to the tank and its assembly in one undoable edit. */
export const useAccessories = (tankKey: string) => {
  const key = Scope.use();
  const client = Synnax.use();
  const nodes = useAllNodes();
  const edges = useAllEdges();
  const pinned = usePinned();
  const dispatch = useSingleDispatch();
  const tank = nodes.find((n) => n.key === tankKey);
  const parts = tank != null && isHost(tank) ? accessoriesOf(tank, nodes, edges) : null;
  const add = (kind: Accessory): void => {
    if (client == null) return;
    const s = client.schematics.watch({ key }).getCached();
    if (!query.isLive(s) || Group.pinnedOf(s.nodes, s.edges).has(tankKey)) return;
    const host = s.nodes.find((n) => n.key === tankKey);
    if (host == null || !isHost(host)) return;
    const actions = attach(host, kind, s.nodes, s.edges);
    if (actions.length > 0) dispatch(actions);
  };
  return {
    add,
    hasJacket: parts?.hasJacket ?? false,
    hasCoil: parts?.hasCoil ?? false,
    coilHint:
      tank != null && isHost(tank) && !fitsCoil(tank.config.dimensions)
        ? `A coil needs a tank at least ${COIL_MIN_WIDTH} × ${COIL_MIN_HEIGHT} px.`
        : undefined,
    hasAgitator: parts?.hasAgitator ?? false,
    canMount: parts?.canMount ?? false,
    locked: parts == null || pinned.has(tankKey),
  };
};
