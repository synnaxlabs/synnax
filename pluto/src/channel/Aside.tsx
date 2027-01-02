// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/channel/Aside.css";

import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/css";

export interface AsideProps extends Omit<
  Text.TextProps<"span">,
  "el" | "level" | "overflow"
> {}

/** The dim text that follows the name of a channel and gives way to it. */
export const Aside = ({ className, ...rest }: AsideProps): ReactElement => (
  <Text.Text
    el="span"
    level="small"
    color={9}
    overflow="fade"
    className={CSS.cls(CSS.BE("channel", "aside"), className)}
    {...rest}
  />
);
