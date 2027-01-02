// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Control } from "@/telem/control";
import { useContext } from "@/vis/diagram/Context";
import { CONTROLLED_TOOLTIP } from "@/vis/diagram/controlled";

export interface ToggleEditProps extends Omit<
  Button.ToggleProps,
  "value" | "onChange" | "children"
> {}

export const ToggleEdit = ({
  onClick,
  disabled,
  ...rest
}: ToggleEditProps): ReactElement => {
  const { editable, onEditableChange } = useContext();
  const { status } = Control.useContext();
  const controlled = status === "acquired";
  const action = `${editable ? "Disable" : "Enable"} editing`;
  return (
    <Button.Toggle
      tooltipLocation={location.BOTTOM_LEFT}
      size="small"
      aria-label={action}
      aria-description={controlled ? CONTROLLED_TOOLTIP : undefined}
      tooltip={controlled ? CONTROLLED_TOOLTIP : action}
      disabled={disabled || controlled}
      {...rest}
      onChange={() => onEditableChange(!editable)}
      value={editable}
    >
      {editable ? <Icon.EditOff /> : <Icon.Edit />}
    </Button.Toggle>
  );
};
