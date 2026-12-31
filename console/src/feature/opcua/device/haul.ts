// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { opcua } from "@synnaxlabs/client";
import type { Haul } from "@synnaxlabs/lyra/haul";

import type { ScannedNode } from "@/feature/opcua/device/scan";

export const HAUL_TYPE = "opc";

/** A node in a drag. Its node ID means nothing on another server. */
interface HauledNode extends ScannedNode {
  server: opcua.server.Key;
}

export type HaulItem = Haul.Item<typeof HAUL_TYPE, string, HauledNode>;

export const createHaulItem = (
  node: ScannedNode,
  server: opcua.server.Key,
): HaulItem => ({ type: HAUL_TYPE, key: node.key, data: { ...node, server } });

export const isHaulItem = (item: Haul.Item): item is HaulItem =>
  item.type === HAUL_TYPE;
