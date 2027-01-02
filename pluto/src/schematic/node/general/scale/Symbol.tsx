// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type direction, location } from "@synnaxlabs/x";
import { type ReactElement, useRef } from "react";

import { Gauge } from "@/schematic/node/common/gauge";
import type { Grid } from "@/schematic/node/common/grid";
import type { NodeProps } from "@/schematic/node/spec";

const MIN_LENGTH = 20;

const RESIZE_HANDLES: Record<direction.Direction, Grid.GridProps["resizeHandles"]> = {
  x: ["left", "right"],
  y: ["top", "bottom"],
};

// useLengthResize returns Grid resize props that change the length of the bar by the
// change in the dragged side, so the rest of the symbol keeps its size.
const useLengthResize = (
  length: number,
  dir: direction.Direction,
  onChange: (length: number) => void,
): Pick<
  Grid.GridProps,
  "resizeHandles" | "onResizeStart" | "onResize" | "resizeValue"
> => {
  // The part of the dragged side that the bar does not take.
  const rest = useRef(0);
  const side = dir === "x" ? "width" : "height";
  return {
    resizeHandles: RESIZE_HANDLES[dir],
    resizeValue: { label: "Length", value: length },
    onResizeStart: (dims) => {
      rest.current = dims[side] - length;
    },
    onResize: (dims) => {
      const next = Math.max(MIN_LENGTH, Math.round(dims[side] - rest.current));
      onChange(next);
      return { ...dims, [side]: next + rest.current };
    },
  };
};

export const Symbol = (props: NodeProps<schematic.ScaleNodeConfig>): ReactElement => {
  const {
    onConfigChange,
    config: { orientation, length, scaleHidden, readoutHidden },
  } = props;
  const direction = location.direction(orientation);
  const resize = useLengthResize(length, direction, (length) =>
    onConfigChange({ length }),
  );
  return (
    <Gauge.Gauge
      {...props}
      track={{ variant: "straight", direction, length, readoutHidden }}
      numbered={!scaleHidden}
      grid={{
        orientation,
        // The bar has one orientation for each axis, so a turn goes between them.
        onRotate: () =>
          onConfigChange({ orientation: direction === "y" ? "right" : "top" }),
        ...resize,
      }}
    />
  );
};
