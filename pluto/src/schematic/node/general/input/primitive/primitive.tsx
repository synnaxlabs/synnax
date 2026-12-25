// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/general/input/input.css";

import type { schematic } from "@synnaxlabs/client";
import { Input as BaseInput } from "@synnaxlabs/lyra/input";
import type { color } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { CSS } from "@/css";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { size as nodeSize } from "@/schematic/node/common/size";
import { Command } from "@/vis/command";

interface PrimitiveProps extends Partial<
  Omit<schematic.InputNodeConfig, "variant" | "label" | "scale" | "fillColor">
> {
  fillColor?: color.Crude;
  /** value is the last sent string, or null when none is known. */
  value?: string | null;
  /** readback renders under the field and shows the value the device holds. */
  readback?: ReactNode;
  className?: string;
  /** onSend returns false when the value did not go out, which leaves it an edit. */
  onSend?: (value: string) => boolean | void;
}

export const Input = ({
  className,
  value = null,
  readback,
  orientation = "left",
  fillColor,
  size = "medium",
  onSend,
  disabled,
  onClickDelay,
  inlineSize,
}: PrimitiveProps): ReactElement => {
  // The field shows a missing value as empty, so the two compare equal.
  const draft = Command.useDraft(value ?? "");
  const shown = draft.value ?? "";
  return (
    <Primitive.Div
      orientation={orientation}
      className={CSS.cls(CSS.B("input-symbol"), className)}
    >
      <Handle.Rectangle
        orientation={orientation}
        left={0}
        top={0}
        right={100}
        bottom={100}
      />
      <Command.Field
        dirty={draft.dirty}
        fillColor={fillColor}
        width={inlineSize}
        disabled={disabled}
      >
        <BaseInput.Text
          value={shown}
          onChange={draft.edit}
          className={Command.FIELD_CONTROL_CLASS}
          size={size}
          level={nodeSize.LEVELS[size]}
          borderWidth={1}
          disabled={disabled}
        >
          <Command.SetButton
            size={size}
            level={nodeSize.LEVELS[size]}
            onClick={() => {
              if (onSend?.(shown) === false) return;
              draft.send();
            }}
            onClickDelay={onClickDelay}
            disabled={disabled}
          />
        </BaseInput.Text>
        {readback}
      </Command.Field>
    </Primitive.Div>
  );
};
