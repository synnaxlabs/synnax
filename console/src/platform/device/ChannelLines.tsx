// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/device/ChannelLines.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import type { PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/platform/css";

/** The fields of the channels in a dialog, one line each. A long list scrolls. */
export const ChannelLines = ({ children }: PropsWithChildren): ReactElement => (
  <Flex.Box y className={CSS.B("channel-lines")}>
    {children}
  </Flex.Box>
);
