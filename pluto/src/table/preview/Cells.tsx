// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/preview/Cells.css";

import { Text } from "@synnaxlabs/lyra/text";
import { deep, type xy } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useSyncExternalStore } from "react";

import { CSS } from "@/css";
import { Frozen } from "@/table/frozen";
import { Merge } from "@/table/merge";
import { rectOf, type Sizes, totalOf } from "@/table/sizing";
import type { ScrollSource } from "@/table/surface";

/** Something that a cell will hold. */
export interface Label {
  text: string;
  /** Whether the text tells why the cell stays empty. */
  empty?: boolean;
}

/** Where a preview goes, over the table that it is for. */
export interface At {
  /** Where the table starts in its container. */
  offset: xy.XY;
  /** The size of the strips with the letters and the numbers, in px. */
  inset: number;
  frozen: Frozen.Frozen;
  scroll: ScrollSource;
}

interface ScrollingProps extends PropsWithChildren {
  at: At;
}

// The preview is over the canvas, so the frozen cells cannot hide what scrolls under
// them, and the preview cuts it.
const Scrolling = ({
  at: { offset, frozen, scroll },
  children,
}: ScrollingProps): ReactElement => {
  const left = useSyncExternalStore(scroll.subscribe, () => scroll.get().x);
  const top = useSyncExternalStore(scroll.subscribe, () => scroll.get().y);
  // The outline of a first cell goes 1 px past the table.
  const cut = (by: number, size: number): string => `${size + (by > 0 ? by : -1)}px`;
  const x = cut(left - offset.x, frozen.size.x);
  const y = cut(top - offset.y, frozen.size.y);
  const style = {
    width: "100%",
    height: "100%",
    clipPath: `inset(${y} -1px -1px ${x})`,
  };
  return (
    <div className={CSS.BE("table-preview", "part")} style={style}>
      {children}
    </div>
  );
};

export interface CellsProps {
  /** The cells that change, by their place in the table. */
  cells: (xy.XY & { key: string; labels: Label[] })[];
  merges: Merge.Merges;
  sizes: Sizes;
  at: At;
}

/** Draws cells as they will be, over the table as it is. */
export const Cells = ({ cells, merges, sizes, at }: CellsProps): ReactElement => {
  const { offset, inset, frozen } = at;
  const style = { ...totalOf(sizes), left: offset.x + inset, top: offset.y + inset };
  return (
    <div className={CSS.B("table-preview")} style={style}>
      {Frozen.partsOf(frozen).map((stays) => {
        const drawn = cells
          .filter(
            (cell) =>
              !Merge.isCovered(merges, cell.key) &&
              deep.equal(Frozen.staysOf(frozen, cell), stays),
          )
          .map(({ x, y, key, labels }) => (
            <div
              key={key}
              className={CSS.BE("table-preview", "cell")}
              style={rectOf(sizes, { x, y }, merges.get(key)?.end)}
            >
              {labels.map(({ text, empty = false }, i) => (
                <Text.Text
                  key={i}
                  level="small"
                  color={empty ? undefined : 10}
                  status={empty ? "warning" : undefined}
                  overflow="fade"
                >
                  {text}
                </Text.Text>
              ))}
            </div>
          ));
        const key = `${stays.x}-${stays.y}`;
        if (!stays.x && !stays.y)
          return (
            <Scrolling key={key} at={at}>
              {drawn}
            </Scrolling>
          );
        const style = {
          left: stays.x ? inset : undefined,
          top: stays.y ? inset : undefined,
        };
        return (
          <div key={key} className={CSS.BE("table-preview", "part")} style={style}>
            {drawn}
          </div>
        );
      })}
    </div>
  );
};
