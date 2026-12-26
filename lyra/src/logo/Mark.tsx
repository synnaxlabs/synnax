// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/logo/Mark.css";

import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Flex } from "@/flex";
import { Logo } from "@/logo/Logo";

export interface MarkProps extends Flex.BoxProps {}

/** The Synnax icon in a ring. Children take the place of the icon. */
export const Mark = ({ className, children, ...rest }: MarkProps): ReactElement => (
  <Flex.Box
    y
    empty
    align="center"
    justify="center"
    className={CSS.cls(CSS.B("logo-mark"), className)}
    {...rest}
  >
    {children ?? <Logo className={CSS.BE("logo-mark", "icon")} />}
  </Flex.Box>
);
