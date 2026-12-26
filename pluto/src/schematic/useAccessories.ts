// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query } from "@synnaxlabs/client";

import { Assembly } from "@/schematic/assembly";
import { Group } from "@/schematic/group";
import { Node } from "@/schematic/node";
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
  const parts =
    tank != null && Assembly.isHost(tank)
      ? Assembly.accessoriesOf(tank, nodes, edges)
      : null;
  const add = (kind: Assembly.Accessory): void => {
    if (client == null) return;
    const s = client.schematics.watch({ key }).getCached();
    if (!query.isLive(s) || Group.pinnedOf(s.nodes, s.edges).has(tankKey)) return;
    const host = s.nodes.find((n) => n.key === tankKey);
    if (host == null || !Assembly.isHost(host)) return;
    const actions = Assembly.attach(host, kind, s.nodes, s.edges);
    if (actions.length > 0) dispatch(actions);
  };
  return {
    add,
    hasJacket: parts?.hasJacket ?? false,
    hasCoil: parts?.hasCoil ?? false,
    coilHint:
      tank != null && Assembly.isHost(tank) && !Node.Coil.fits(tank.config)
        ? `A coil needs a tank at least ${Node.Coil.minTankWidth(tank.config.shape)} × ${Node.Coil.MIN_TANK_HEIGHT} px.`
        : undefined,
    hasAgitator: parts?.hasAgitator ?? false,
    canMount: parts?.canMount ?? false,
    locked: parts == null || pinned.has(tankKey),
  };
};
