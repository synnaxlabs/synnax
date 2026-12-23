// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/control/HolderButton.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { color } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import type { Holder } from "@/schematic/control/store";

const COLOR = CSS.variable("holder-color");

export interface HolderButtonProps extends Omit<Button.ButtonProps, "color"> {
  /** holder is null for a part that nobody has control of, which draws an empty box. */
  holder: Holder | null;
}

/**
 * HolderButton shows who has control as an icon, a person or an automation, in the
 * color of the holder. Its box says how firm the hold is: none for this schematic, a
 * line for another, and solid for absolute control.
 */
export const HolderButton = ({
  holder,
  className,
  style,
  children,
  ...rest
}: HolderButtonProps): ReactElement => {
  const HolderIcon =
    holder?.mine === true || holder?.person === true ? Icon.User : Icon.Code;
  return (
    <Button.Button
      size="tiny"
      className={CSS.cls(
        CSS.B("holder-button"),
        holder?.mine === true && CSS.BM("holder-button", "mine"),
        holder?.absolute === true && CSS.BM("holder-button", "absolute"),
        className,
      )}
      style={
        holder?.color == null
          ? style
          : { ...style, [COLOR]: color.cssString(holder.color) }
      }
      {...rest}
    >
      {holder != null && <HolderIcon className={CSS.BE("holder-button", "icon")} />}
      {children}
    </Button.Button>
  );
};
