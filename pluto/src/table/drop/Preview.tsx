// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { planOf, type PlanOptions } from "@/table/drop/plan";
import { Merge } from "@/table/merge";
import { Preview as Base } from "@/table/preview";
import { useCurrent } from "@/table/queries";
import { sizesOf } from "@/table/sizing";

export interface PreviewProps extends Pick<PlanOptions, "target" | "selected"> {
  /** The channels in the drag. */
  channels: channel.Key[];
  at: Base.At;
}

/** Draws each cell as a drop of the channels here makes it, new rows included. */
export const Preview = ({
  channels: keys,
  target,
  selected,
  at,
}: PreviewProps): ReactElement | null => {
  const { data } = Channel.useResultMultiple({ where: { key: { in: keys } } });
  const current = useCurrent();
  if (data == null) return null;
  const found = new Map(data.map((ch) => [ch.key, ch]));
  const entries = Channel.dropEntriesOf(keys.flatMap((k) => found.get(k) ?? []));
  const { grown, cells } = planOf(current, entries, { target, selected });
  // A column that the drop widens keeps its width here, so each cell stays in place.
  const sizes = sizesOf({
    rows: grown.rows,
    columns: grown.columns.map((column, x) => current.columns[x] ?? column),
  });
  return (
    <Base.Cells
      cells={cells.map(({ x, y, key, label }) => ({
        x,
        y,
        key,
        labels: [{ text: label }],
      }))}
      merges={Merge.mergesOf(grown)}
      sizes={sizes}
      at={at}
    />
  );
};
