// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import type { PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/css";

/** The top half of the window: a mark, words, and what to do. */
export const Hero = ({ children }: PropsWithChildren): ReactElement => (
  <Flex.Box y align="center" gap="huge" className={CSS.BE("window", "hero")}>
    {children}
  </Flex.Box>
);
