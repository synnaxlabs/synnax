// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import type { ReactElement } from "react";

export interface SettingProps extends Pick<
  Button.ToggleProps,
  "value" | "onChange" | "disabled" | "className"
> {
  label: string;
  onIcon: ReactElement;
  offIcon: ReactElement;
}

/** A toggle for a task setting that is on or off, such as auto start. */
export const Setting = ({ label, onIcon, offIcon, value, ...rest }: SettingProps) => (
  <Button.Toggle
    {...rest}
    value={value}
    tooltip={`${label} ${value ? "on" : "off"}`}
    aria-label={label}
  >
    {value ? onIcon : offIcon}
    {value ? "On" : "Off"}
  </Button.Toggle>
);
