// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/general/select/select.css";

import type { schematic } from "@synnaxlabs/client";
import type { ReactElement, ReactNode } from "react";

import { CSS } from "@/css";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { size as nodeSize } from "@/schematic/node/common/size";
import { Command } from "@/vis/command";

interface RenderProps
  extends
    Pick<
      Command.SelectFieldProps,
      "fillColor" | "options" | "draft" | "onSend" | "waiting"
    >,
    Partial<
      Pick<
        schematic.SelectNodeConfig,
        "orientation" | "size" | "disabled" | "inlineSize" | "onClickDelay"
      >
    > {
  className?: string;
  /** readback stacks under the field and shows the state that the device reports. */
  readback?: ReactNode;
  /** strip stacks under the readback and shows the color of that state. */
  strip?: ReactNode;
}

export const Select = ({
  className,
  orientation = "left",
  size = "medium",
  inlineSize,
  readback,
  strip,
  ...rest
}: RenderProps): ReactElement => (
  <Primitive.Div
    orientation={orientation}
    className={CSS.cls(
      CSS.B("select-symbol"),
      strip != null && Primitive.STRIPPED_CLASS,
      className,
    )}
  >
    <Handle.Rectangle
      orientation={orientation}
      left={0.5}
      right={100}
      top={-2}
      bottom={102}
    />
    <Command.SelectField
      {...rest}
      size={size}
      level={nodeSize.LEVELS[size]}
      width={inlineSize}
    >
      {readback}
      {strip}
    </Command.SelectField>
  </Primitive.Div>
);
