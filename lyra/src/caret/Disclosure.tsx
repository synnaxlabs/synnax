// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/caret/Disclosure.css";

import type { ReactElement } from "react";

import { Animated } from "@/caret/Animated";
import { CSS } from "@/css";
import type { Icon } from "@/icon";

/** Props for {@link Disclosure}. */
export interface DisclosureProps extends Icon.IconProps {
  open: boolean;
}

/**
 * The caret of a part that opens and closes in place, such as a folder or the heading
 * of a group. It goes before the title. A control that opens a menu, such as a select,
 * uses {@link Animated} at its end instead.
 */
export const Disclosure = ({
  open,
  className,
  ...rest
}: DisclosureProps): ReactElement => (
  <Animated
    enabled={open}
    enabledLoc="bottom"
    disabledLoc="right"
    className={CSS.cls(CSS.B("caret-disclosure"), className)}
    {...rest}
  />
);
