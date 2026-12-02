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

export interface SettingProps {
  label: string;
  onIcon: ReactElement;
  offIcon: ReactElement;
  value: boolean;
  onChange: (value: boolean) => void;
  disabled?: boolean;
  className?: string;
}

/** A toggle for a task setting that is on or off, such as auto start. */
export const Setting = ({
  label,
  onIcon,
  offIcon,
  value,
  onChange,
  disabled,
  className,
}: SettingProps) => (
  <Button.Toggle
    className={className}
    value={value}
    onChange={onChange}
    disabled={disabled}
    tooltip={`${label} ${value ? "on" : "off"}`}
    aria-label={label}
  >
    {value ? onIcon : offIcon}
    {value ? "On" : "Off"}
  </Button.Toggle>
);
