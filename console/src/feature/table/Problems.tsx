// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Problem, type Table } from "@synnaxlabs/pluto";
import { box } from "@synnaxlabs/x";
import {
  type ReactElement,
  type RefObject,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import { Vis } from "@/platform/vis";

export interface ProblemsProps {
  /** The element whose free space the table reports. */
  tableRef: RefObject<HTMLElement | null>;
  /** The space around the cells, or null before the table shows. */
  freeSpace: Table.FreeSpace | null;
}

/**
 * How many causes keep cells of the table from good data. It stays when the toolbar
 * fades out, unless it covers a cell, so it never hides a reading for good.
 */
export const Problems = ({ tableRef, freeSpace }: ProblemsProps): ReactElement => {
  const { length } = Problem.useCauses();
  const ref = useRef<HTMLDivElement>(null);
  const [covers, setCovers] = useState(true);
  // The count grows with its digits, so its size is read again for each new number.
  useLayoutEffect(() => {
    if (ref.current == null || tableRef.current == null || freeSpace == null) return;
    const count = box.construct(ref.current);
    const table = box.construct(tableRef.current);
    setCovers(
      box.bottom(count) - box.top(table) > freeSpace.top &&
        box.right(table) - box.left(count) > freeSpace.right &&
        box.bottom(table) - box.top(count) > freeSpace.bottom,
    );
  }, [tableRef, freeSpace, length]);
  return <Vis.Problems ref={ref} pinned={!covers} />;
};
