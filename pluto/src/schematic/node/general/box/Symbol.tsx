// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Border } from "@/schematic/node/common/border";
import { Shell } from "@/schematic/node/common/shell";
import { Box } from "@/schematic/node/general/box/Primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { Diagram } from "@/vis/diagram";

export const Symbol = (props: NodeProps<schematic.BoxNodeConfig>): ReactElement => {
  const {
    onConfigChange,
    config: {
      fillColor,
      borderRadius = Border.DEFAULT_BOX_RADIUS,
      strokeColor,
      dimensions,
      strokeWidth,
    },
  } = props;
  const [stroke, fill] = Color.useValues([strokeColor, fillColor]);
  return (
    <Shell.Shell
      {...props}
      grid={{
        inside: ["label"],
        allowRotate: false,
        resizeValue: dimensions,
        onResize: (dimensions) => onConfigChange({ dimensions }),
      }}
    >
      <Box
        strokeColor={stroke}
        dimensions={dimensions}
        borderRadius={borderRadius}
        fillColor={fill}
        strokeWidth={strokeWidth}
      />
      <svg className={CSS.cls(CSS.B("box-frame"), Diagram.ZOOM_CLASS)}>
        <rect width="100%" height="100%" rx={borderRadius} />
      </svg>
    </Shell.Shell>
  );
};

/**
 * Renders the box in the symbol list and in a thumbnail, with its colors resolved for
 * the theme.
 */
export const Preview = ({
  strokeColor,
  fillColor,
  borderRadius,
  strokeWidth,
}: schematic.BoxNodeConfig): ReactElement => {
  const [stroke, fill] = Color.useValues([strokeColor, fillColor]);
  return (
    <Box
      preview
      borderRadius={borderRadius}
      strokeWidth={strokeWidth}
      strokeColor={stroke}
      fillColor={fill}
    />
  );
};
