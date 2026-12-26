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

/** The space between two parts of a {@link Hero}. */
export const Space = (): ReactElement => <div className={CSS.BE("window", "space")} />;

/**
 * The top half of the window: a mark, words, and what to do, with a {@link Space}
 * between them. The spaces get smaller when what stands below needs the room.
 */
export const Hero = ({ children }: PropsWithChildren): ReactElement => (
  <div className={CSS.BE("window", "hero")}>
    <Space />
    {children}
  </div>
);
