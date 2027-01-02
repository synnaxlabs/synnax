// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { primitive } from "@synnaxlabs/x";

import { Cell } from "@/table/cells";
import type { ReadoutGroup } from "@/table/queries";
import { readRows } from "@/table/readRows";

/** @returns the columns of the cells of each row that stay on the page out of view. */
export const keptOf = readRows(({ cells }) =>
  cells.flatMap(({ config }, x) => (Cell.staysMounted(config) ? [x] : [])),
);

/** @returns the readouts of each row that have a channel, in groups. */
export const readoutsOf = readRows(({ cells }) => {
  const groups = new Map<string, ReadoutGroup>();
  for (const { key: cell, config } of cells) {
    if (config.variant !== "readout" || primitive.isZero(config.channel)) continue;
    const { channel, stalenessTimeout, enumeration } = config;
    const key = [channel, stalenessTimeout, enumeration].join(" ");
    const group = groups.get(key);
    if (group != null) group.cells.push(cell);
    else
      groups.set(key, { key, channel, stalenessTimeout, enumeration, cells: [cell] });
  }
  return [...groups.values()];
});
