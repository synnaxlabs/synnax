// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import type { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { bindingOf, type Gesture, type Gestures, type Mode } from "@/viewport/use";

export type FilteredMode = Exclude<Mode, "cancel">;

interface TooltipProps {
  mode: FilteredMode;
  /** The gestures of the mode. The first one prints. */
  gestures: Gesture[];
}

export const TooltipText = ({ mode, gestures }: TooltipProps): ReactElement => (
  <Text.Text level="small">
    {strings.capitalize(mode)}
    {gestures.length > 0 && (
      <Shortcut.Text binding={bindingOf(gestures[0])} el="span" />
    )}
  </Text.Text>
);

export interface SelectModeProps
  extends Select.ButtonsProps<Mode>, Omit<Tooltip.ExtensionProps, "tooltip"> {
  gestures: Gestures;
}

export const SelectMode = ({
  gestures,
  value,
  onChange,
  tooltipLocation,
  hideTooltip,
  ...rest
}: SelectModeProps): ReactElement => {
  const commonProps: Partial<Select.ItemProps<Mode>> = {
    tooltipLocation,
    hideTooltip,
    size: "small",
  };
  return (
    <Select.Buttons variant="outlined" {...rest} value={value} onChange={onChange}>
      <Select.Item
        itemKey="zoom"
        tooltip={<TooltipText mode="zoom" gestures={gestures.zoom} />}
        {...commonProps}
      >
        <Icon.Zoom />
      </Select.Item>
      <Select.Item
        itemKey="pan"
        tooltip={<TooltipText mode="pan" gestures={gestures.pan} />}
        {...commonProps}
      >
        <Icon.Pan />
      </Select.Item>
      <Select.Item
        itemKey="select"
        tooltip={<TooltipText mode="select" gestures={gestures.select} />}
        {...commonProps}
      >
        <Icon.Selection />
      </Select.Item>
    </Select.Buttons>
  );
};
