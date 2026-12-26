// Copyright 2026 Synnax Labs, Inc.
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
import { Shell } from "@/schematic/node/common/shell";
import { Circle, radiusOfWidth } from "@/schematic/node/general/circle/Primitive";
import type { NodeProps } from "@/schematic/node/spec";

export const Symbol = (props: NodeProps<schematic.CircleNodeConfig>): ReactElement => {
  const { onConfigChange, config } = props;
  const { radius, strokeWidth } = config;
  return (
    <Shell.Shell
      {...props}
      grid={{
        allowRotate: false,
        keepAspectRatio: true,
        resizeValue: { label: "Radius", value: radius },
        onResize: ({ width }) =>
          onConfigChange({ radius: radiusOfWidth(width, strokeWidth) }),
      }}
    >
      <Preview {...config} />
    </Shell.Shell>
  );
};

/** Renders the circle with its colors resolved for the theme. */
export const Preview = ({
  strokeColor,
  fillColor,
  ...rest
}: schematic.CircleNodeConfig): ReactElement => {
  const resolve = Color.useResolve();
  return (
    <Circle
      {...rest}
      strokeColor={resolve(strokeColor)}
      fillColor={resolve(fillColor)}
    />
  );
};
