// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Theming } from "@synnaxlabs/lyra/theming";
import { box, type xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Primitive } from "@/schematic/node/common/primitive";
import { contentRadius } from "@/schematic/node/common/readout/primitive/primitive";
import { BandStrip } from "@/vis/bandStrip";

export interface StripProps extends Pick<
  BandStrip.BandStripProps,
  "aetherKey" | "faded" | "onOffNominalChange" | "scale" | "source" | "stalenessTimeout"
> {
  /** The position of the node on the canvas. */
  position: xy.XY;
  /** layout names what places the box in its node, such as its insets. */
  layout?: string;
  /** Set while the type of the channel loads, which keeps the value off the strip. */
  loading?: boolean;
}

/** Strip shows where a number sits along its limits, under the number and its units. */
export const Strip = ({
  position,
  layout,
  loading = false,
  ...rest
}: StripProps): ReactElement => {
  const radius = contentRadius(Theming.use());
  const { ref, box: measured } = Primitive.useCanvasBox<HTMLDivElement>(
    position,
    layout,
  );
  return (
    <BandStrip.BandStrip
      {...rest}
      ref={ref}
      box={loading ? box.ZERO : measured}
      borderRadius={{
        topLeft: 0,
        topRight: 0,
        bottomLeft: radius,
        bottomRight: radius,
      }}
    />
  );
};
