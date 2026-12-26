// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/drop/Preview.css";

import type { channel } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { math, type xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { CSS } from "@/css";
import { entriesOf } from "@/table/drop/entries";
import { planOf, type PlanOptions } from "@/table/drop/plan";
import { useWidthOf } from "@/table/drop/useChannels";
import { useCurrent } from "@/table/queries";

export interface PreviewProps extends Pick<PlanOptions, "target" | "selected"> {
  /** The channels in the drag. */
  channels: channel.Key[];
  /** Where the cells start in the space that holds the table. */
  origin: xy.XY;
}

/** Draws each cell as a drop of the channels here makes it, new rows included. */
export const Preview = ({
  channels: keys,
  target,
  selected,
  origin,
}: PreviewProps): ReactElement | null => {
  const { data } = Channel.useResultMultiple({ where: { key: { in: keys } } });
  const current = useCurrent();
  const widthOf = useWidthOf();
  if (data == null) return null;
  const found = new Map(data.map((ch) => [ch.key, ch]));
  const entries = entriesOf(keys.flatMap((k) => found.get(k) ?? []));
  const { next, cells } = planOf(current, entries, { target, selected, widthOf });
  // A column that the drop widens keeps its width here, so each cell stays in place.
  const columns = next.columns.map(({ size }, x) => current.columns[x]?.size ?? size);
  const rows = next.rows.map(({ size }) => size);
  return (
    <div className={CSS.B("table-preview")} style={{ left: origin.x, top: origin.y }}>
      {cells.map(({ x, y, label }) => (
        <div
          key={`${x}-${y}`}
          className={CSS.BE("table-preview", "cell")}
          style={{
            left: math.sum(columns.slice(0, x)),
            top: math.sum(rows.slice(0, y)),
            width: columns[x],
            height: rows[y],
          }}
        >
          <Text.Text level="small" color={10} overflow="nowrap">
            {label}
          </Text.Text>
        </div>
      ))}
    </div>
  );
};
