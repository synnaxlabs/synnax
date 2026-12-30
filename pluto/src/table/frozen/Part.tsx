// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/frozen/Part.css";

import type { dimensions } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement, ReactNode } from "react";

import { CSS } from "@/css";
import { type Frozen, LEVEL, levelOf, type Stays } from "@/table/frozen/frozen";

export interface PartProps extends PropsWithChildren {
  stays: Stays;
  frozen: Frozen;
  /** The size of all the cells. */
  total: dimensions.Dimensions;
  /** The size of the strips with the letters and the numbers, in px. */
  inset: number;
  /** What reaches over the edge of the part, which cuts its children. */
  over?: ReactNode;
}

/**
 * Part draws over the cells of one part of a table. Its children start at the first
 * cell of the table.
 */
export const Part = ({
  stays,
  frozen: { size },
  total,
  inset,
  over,
  children,
}: PartProps): ReactElement => {
  const isFrozen = stays.x || stays.y;
  const style = {
    [LEVEL]: levelOf(stays),
    width: stays.x ? size.x : total.width,
    height: stays.y ? size.y : total.height,
    marginLeft: inset,
    marginTop: inset,
    left: stays.x ? inset : undefined,
    top: stays.y ? inset : undefined,
  };
  const className = CSS.cls(
    CSS.B("table-part"),
    isFrozen && CSS.BM("table-part", "frozen"),
    stays.x && stays.y && CSS.BM("table-part", "corner"),
  );
  return (
    <>
      {isFrozen && (
        <div
          className={CSS.cls(className, CSS.BM("table-part", "back"))}
          style={style}
        />
      )}
      <div className={className} style={style}>
        <div className={CSS.BE("table-part", "content")}>{children}</div>
        {over}
      </div>
    </>
  );
};
