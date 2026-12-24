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
import { Button as BaseButton } from "@synnaxlabs/lyra/button";
import type { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Select as BaseSelect } from "@synnaxlabs/lyra/select";
import { color, TimeSpan } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement, ReactNode } from "react";

import { CSS } from "@/css";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { size as nodeSize } from "@/schematic/node/common/size";
import { Command } from "@/vis/command";
import { Options } from "@/vis/options";

interface RenderProps extends Partial<
  Pick<
    schematic.SelectNodeConfig,
    "orientation" | "size" | "disabled" | "inlineSize" | "onClickDelay"
  >
> {
  fillColor?: color.Crude;
  options: Options.State[];
  className?: string;
  /** value is the key of the last sent option, or null when none is known. */
  value?: string | null;
  /** readback renders under the field and shows the state the device holds. */
  readback?: ReactNode;
  /** onSend returns false when the value did not go out, which leaves it an edit. */
  onSend: (value: number) => boolean | void;
}

const DIALOG_PROPS: Dialog.DialogProps = {
  className: CSS.BE("select-symbol", "dialog"),
};

export const Select = ({
  className,
  orientation = "left",
  fillColor,
  value = null,
  readback,
  onSend,
  options,
  size = "medium",
  disabled,
  inlineSize,
  onClickDelay,
}: RenderProps): ReactElement => {
  const draft = Command.useDraft(value);
  const matched = options.find((o) => o.key === draft.value);
  const symbolColor = color.rgbaString(fillColor);
  const style: CSSProperties = {
    [Primitive.SYMBOL_COLOR]: symbolColor,
    [Primitive.SYMBOL_FIELD_WIDTH]: inlineSize && `${inlineSize}px`,
  };
  return (
    <Primitive.Div
      orientation={orientation}
      className={CSS.cls(
        CSS.B("select-symbol"),
        CSS.symbolColored,
        CSS.B("symbol-field"),
        symbolColor != null && CSS.M("colored"),
        draft.dirty && CSS.M("dirty"),
        className,
      )}
      style={style}
    >
      <Handle.Rectangle
        orientation={orientation}
        left={0.5}
        right={100}
        top={-2}
        bottom={102}
      />
      <Flex.Box y align="stretch" gap={0}>
        <Flex.Box x pack size={size}>
          <BaseSelect.Simple<string>
            value={draft.value ?? undefined}
            onChange={draft.edit}
            disabled={disabled}
            resourceName="option"
            triggerProps={{
              size,
              level: nodeSize.LEVELS[size],
              className: CSS.BE("symbol-field", "control"),
            }}
            dialogProps={DIALOG_PROPS}
          >
            {options.map((o) => (
              <BaseSelect.Item key={o.key} itemKey={o.key}>
                {Options.optionName(o)}
              </BaseSelect.Item>
            ))}
          </BaseSelect.Simple>
          <BaseButton.Button
            variant="filled"
            size={size}
            level={nodeSize.LEVELS[size]}
            onClick={() => {
              if (matched == null || onSend(matched.value) === false) return;
              draft.send();
            }}
            onClickDelay={new TimeSpan(onClickDelay ?? 0)}
            disabled={disabled}
          >
            Set
          </BaseButton.Button>
        </Flex.Box>
        {readback}
      </Flex.Box>
    </Primitive.Div>
  );
};
