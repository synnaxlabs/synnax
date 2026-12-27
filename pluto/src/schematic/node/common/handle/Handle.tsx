// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { stopPropagation } from "@synnaxlabs/lyra/util";
import type { location } from "@synnaxlabs/x";
import { Handle as RFHandle, type HandleProps as RFHandleProps } from "@xyflow/react";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { useOccupiedContext } from "@/schematic/node/common/handle/occupied";
import { adjust, smart, swap } from "@/schematic/node/common/handle/position";
import { Diagram } from "@/vis/diagram";

export interface HandleProps extends Omit<RFHandleProps, "type" | "position"> {
  orientation: location.Outer;
  location: location.Outer;
  preventAutoAdjust?: boolean;
  swap?: boolean;
  left: number;
  top: number;
  id: string;
}

export const Handle = ({
  location,
  orientation,
  preventAutoAdjust,
  left,
  swap: swapPos,
  top,
  style,
  ...rest
}: HandleProps): ReactElement => {
  const adjusted = adjust(top, left, orientation, preventAutoAdjust);
  const mergedStyle = { left: `${adjusted.left}%`, top: `${adjusted.top}%`, ...style };
  const occupied = useOccupiedContext().has(rest.id);
  return (
    <RFHandle
      position={swap(smart(location, orientation), !swapPos)}
      {...rest}
      type="source"
      onClick={stopPropagation}
      className={CSS.cls(
        CSS.B("handle"),
        CSS.BE("handle", rest.id),
        Diagram.ZOOM_CLASS,
        occupied && CSS.BM("handle", "occupied"),
      )}
      style={mergedStyle}
    />
  );
};
