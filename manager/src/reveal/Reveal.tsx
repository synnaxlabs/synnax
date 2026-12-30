// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/reveal/Reveal.css";

import type { ComponentPropsWithRef, PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/css";

export interface FrameProps extends ComponentPropsWithRef<"div"> {}

/** Shows its {@link Tools} while the pointer or the focus is on it. */
export const Frame = ({ className, ...rest }: FrameProps): ReactElement => (
  <div className={CSS.cls(CSS.B("reveal"), className)} {...rest} />
);

/** Holds buttons that a person rarely needs. They keep their space while hidden. */
export const Tools = ({ children }: PropsWithChildren): ReactElement => (
  <div className={CSS.BE("reveal", "tools")}>{children}</div>
);
