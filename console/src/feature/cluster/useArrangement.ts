// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { useState } from "react";

import {
  arrange,
  type Edge,
  type Ends,
  type Picture,
  stretch,
} from "@/feature/cluster/layout";

/**
 * Arranges the Cores again only when they, their links, or the shape change. It is its
 * own hook so that the compiler does not also tie this slow step to each new reading.
 */
const useBase = (count: number, links: Ends[], shape: number): Picture => {
  const params = useMemoDeepEqual({ count, links, shape });
  return arrange(params.count, params.links, params.shape);
};

interface Shown {
  base: Picture;
  edges: Edge[];
  picture: Picture;
}

/**
 * Places the Cores. A new step of a delay starts from the places of now, so the picture
 * changes only near that link.
 */
export const useArrangement = (
  count: number,
  edges: Edge[],
  shape: number,
): Picture => {
  const base = useBase(
    count,
    edges.map(({ a, b }) => ({ a, b })),
    shape,
  );
  const held = useMemoDeepEqual(edges);
  const [shown, setShown] = useState((): Shown => ({
    base,
    edges: held,
    picture: stretch(base, held, true),
  }));
  if (shown.base === base && shown.edges === held) return shown.picture;
  // Delays that come late give the same picture as delays that were there at once.
  const isFirst = shown.base !== base || shown.edges.every(({ step }) => step == null);
  const picture = stretch(isFirst ? base : shown.picture, held, isFirst);
  setShown({ base, edges: held, picture });
  return picture;
};
