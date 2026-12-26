// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Text } from "@synnaxlabs/lyra/text";
import { math, type xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { CSS } from "@/css";
import { type Extent, planOf, sourcesOf } from "@/table/fill/plan";
import { byName } from "@/table/fill/useFill";
import { useCurrent } from "@/table/queries";

export interface PreviewProps {
  extent: Extent;
  selected: string[];
  /** Where the cells start in the space that holds the table. */
  origin: xy.XY;
}

const NONE = new Map<string, never>();

// Looking up names some cells ahead of the pointer keeps the labels from flashing as it
// crosses each cell.
const ahead = (count: number): number =>
  Math.sign(count) * Math.max(8, 2 ** Math.ceil(Math.log2(Math.abs(count))));

/** Draws each cell as the fill makes it, new rows and columns included. */
export const Preview = ({
  extent,
  selected,
  origin,
}: PreviewProps): ReactElement | null => {
  const current = useCurrent();
  const { direction, count } = extent;
  const keys = sourcesOf(current, selected);
  const { data: held } = Channel.useResultMultiple({ where: { key: { in: keys } } });
  const sources = new Map((held ?? []).map((ch) => [ch.key, ch]));
  const base = { direction, selected, sources };
  const names =
    planOf(current, { ...base, count: ahead(count), named: NONE })?.names ?? [];
  const { data: found } = Channel.useResultMultiple({ where: { name: { in: names } } });
  const plan = planOf(current, {
    ...base,
    count,
    named: found == null ? NONE : byName(names, found),
  });
  if (held == null || plan == null) return null;
  const { grown, cells } = plan;
  const columns = grown.columns.map(({ size }) => size);
  const rows = grown.rows.map(({ size }) => size);
  return (
    <div className={CSS.B("table-preview")} style={{ left: origin.x, top: origin.y }}>
      {cells.map(({ x, y, labels }) => (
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
          {labels.map(({ text, empty }, i) => (
            <Text.Text
              key={i}
              level="small"
              color={10}
              status={empty ? "warning" : undefined}
              overflow="nowrap"
            >
              {text}
            </Text.Text>
          ))}
        </div>
      ))}
    </div>
  );
};
