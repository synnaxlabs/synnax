// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/css";

/** A mark, words, and what to do, in the middle of the space that is free. */
export const Hero = ({ children }: PropsWithChildren): ReactElement => (
  <div className={CSS.BE("page", "hero")}>{children}</div>
);
