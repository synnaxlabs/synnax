// Copyright 2027 Synnax Labs, Inc.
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
import { Readout } from "@/vis/readout";

interface PrimitiveProps extends Partial<
  Omit<schematic.InputNodeConfig, "variant" | "label" | "scale" | "fillColor">
> {
  fillColor?: color.Crude;
  /** draft holds what the field shows, and takes its edits. */
  draft: Command.Draft<string>;
  /** readback stacks under the field and shows the value that the device reports. */
  readback?: ReactNode;
  className?: string;
  /** waiting is true while the device can still respond to what the field sent. */
  waiting?: boolean;
  /** onSend returns false when the value did not go out, which leaves it an edit. */
  onSend?: (value: string) => boolean | void;
}

export const Input = ({
  className,
  draft,
  readback,
  orientation = "left",
  fillColor,
  size = "medium",
  onSend,
  disabled,
  waiting,
  onClickDelay,
  inlineSize,
}: PrimitiveProps): ReactElement => {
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
        waiting={waiting}
      >
        <BaseInput.Text
          value={shown}
          onChange={draft.edit}
          // Esc drops the edit, so the field shows the last command again.
          onKeyDown={(e) => {
            if (e.key === "Escape") draft.edit(null);
          }}
          // Empty text can be a command, so only an unknown one shows the dashes.
          placeholder={draft.value == null ? Readout.PLACEHOLDER : undefined}
          className={Command.FIELD_CONTROL_CLASS}
          size={size}
          level={nodeSize.LEVELS[size]}
          disabled={disabled}
        >
          {draft.dirty && (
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
          )}
        </BaseInput.Text>
        {readback}
      </Command.Field>
    </Primitive.Div>
  );
};
