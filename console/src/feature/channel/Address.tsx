// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/Address.css";

import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";

const B = "channel-address";

export interface AddressProps extends Pick<
  Text.TextProps,
  "color" | "weight" | "highlight"
> {
  address: string;
}

/** Where a channel sits on its device. A long address gives up its start first. */
export const Address = ({ address, ...rest }: AddressProps): ReactElement => (
  <span
    className={CSS.cls(CSS.B(B), Channel.isLongAddress(address) && CSS.BM(B, "long"))}
  >
    <Text.Text
      el="bdi"
      level="small"
      variant={Channel.isLongAddress(address) ? "prose" : "numeric"}
      overflow="nowrap"
      {...rest}
    >
      {address}
    </Text.Text>
  </span>
);
