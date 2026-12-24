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
import { Button as BaseButton } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input as BaseInput } from "@synnaxlabs/lyra/input";
import { color, TimeSpan } from "@synnaxlabs/x";
import {
  type CSSProperties,
  type ReactElement,
  type ReactNode,
  useRef,
  useState,
} from "react";

import { CSS } from "@/css";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { size as nodeSize } from "@/schematic/node/common/size";
import { Command } from "@/vis/command";

interface RenderProps extends Partial<
  Omit<schematic.SetpointNodeConfig, "variant" | "label" | "scale" | "fillColor">
> {
  fillColor?: color.Crude;
  className?: string;
  style?: CSSProperties;
  /** value is the last commanded value, or null when none is known. */
  value?: number | null;
  /** readback renders under the field and shows the value the device holds. */
  readback?: ReactNode;
  /** onSend returns false when the value did not go out, which leaves it an edit. */
  onSend: (value: number) => boolean | void;
}

export const Setpoint = ({
  orientation = "left",
  className,
  style,
  units,
  fillColor,
  onSend,
  size = "small",
  disabled,
  onClickDelay,
  value = null,
  readback,
  inlineSize,
}: RenderProps): ReactElement => {
  const draft = Command.useDraft(value);
  const shown = draft.value;
  // Numeric reports a value only on Enter or blur, so a keystroke marks the field
  // edited until then.
  const [edited, setEdited] = useState(false);
  const dirty = edited || draft.dirty;
  const inputRef = useRef<HTMLInputElement>(null);
  const symbolColor = color.rgbaString(fillColor);
  const mergedStyle: CSSProperties = {
    ...style,
    [Primitive.SYMBOL_COLOR]: symbolColor,
    [Primitive.SYMBOL_FIELD_WIDTH]: inlineSize && `${inlineSize}px`,
  };
  return (
    <Primitive.Div
      className={CSS.cls(
        CSS.B("setpoint"),
        CSS.symbolColored,
        CSS.B("symbol-field"),
        symbolColor != null && CSS.M("colored"),
        dirty && CSS.M("dirty"),
        className,
      )}
      orientation={orientation}
      style={mergedStyle}
    >
      <Handle.Rectangle
        orientation={orientation}
        left={0.5}
        right={100}
        top={-2}
        bottom={102}
      />
      <Flex.Box y align="stretch" gap={0}>
        <BaseInput.Numeric
          ref={inputRef}
          size={size}
          level={nodeSize.LEVELS[size]}
          className={CSS.BE("symbol-field", "control")}
          value={shown ?? NaN}
          emptyValue={NaN}
          onChange={(v) => {
            setEdited(false);
            draft.edit(Number.isNaN(v) ? null : v);
          }}
          onInput={() => setEdited(true)}
          onBlur={() => setEdited(false)}
          showDragHandle={false}
          selectOnFocus
          endContent={units === "" ? undefined : units}
          borderWidth={1}
          disabled={disabled}
        >
          <BaseButton.Button
            size={size}
            level={nodeSize.LEVELS[size]}
            variant="filled"
            onClick={() => {
              if (shown == null || onSend(shown) === false) return;
              draft.send();
            }}
            onClickDelay={new TimeSpan(onClickDelay ?? 0)}
            disabled={disabled}
            // WebKit leaves the input focused on a button press, so the typed value
            // would never commit. Blurring commits it before the click or hold sends.
            onMouseDown={() => inputRef.current?.blur()}
          >
            Set
          </BaseButton.Button>
        </BaseInput.Numeric>
        {readback}
      </Flex.Box>
    </Primitive.Div>
  );
};
