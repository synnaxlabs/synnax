// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/general/setpoint/setpoint.css";

import type { schematic } from "@synnaxlabs/client";
import type { ReactElement, ReactNode } from "react";

import { CSS } from "@/css";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { size as nodeSize } from "@/schematic/node/common/size";
import { Command } from "@/vis/command";

interface RenderProps
  extends
    Pick<Command.NumberFieldProps, "fillColor" | "draft" | "onSend" | "waiting">,
    Partial<
      Pick<
        schematic.SetpointNodeConfig,
        | "orientation"
        | "units"
        | "step"
        | "size"
        | "disabled"
        | "onClickDelay"
        | "inlineSize"
      >
    > {
  className?: string;
  /** readback stacks under the field and shows the value that the device reports. */
  readback?: ReactNode;
}

export const Setpoint = ({
  orientation = "left",
  className,
  size = "small",
  inlineSize,
  readback,
  ...rest
}: RenderProps): ReactElement => (
  <Primitive.Div
    className={CSS.cls(CSS.B("setpoint"), className)}
    orientation={orientation}
  >
    <Handle.Rectangle
      orientation={orientation}
      left={0.5}
      right={100}
      top={-2}
      bottom={102}
    />
    <Command.NumberField
      {...rest}
      size={size}
      level={nodeSize.LEVELS[size]}
      width={inlineSize}
    >
      {readback}
    </Command.NumberField>
  </Primitive.Div>
);
