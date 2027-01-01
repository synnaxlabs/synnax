// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { box } from "@synnaxlabs/x";

import { useDepth } from "@/schematic/node/groupBox/context";
import { Backdrop } from "@/vis/backdrop";

/** Shape is a shape that the face of a group fills. */
export type Shape = Backdrop.UseProps["shapes"][number];

export interface FaceProps {
  nodeKey: string;
  /** box is where the group sits in its diagram. */
  box: box.Box;
  shapes: Shape[];
}

/**
 * Face fills the shapes of a group on the lower canvas, under the levels and the fills
 * of its members, and under the faces of the groups that it holds.
 */
export const Face = ({ nodeKey, box: b, shapes }: FaceProps): null => {
  Backdrop.use({ aetherKey: nodeKey, box: b, shapes, order: useDepth(nodeKey) });
  return null;
};
