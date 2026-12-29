// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { CSSProperties } from "react";

/** The key of what is not saved data, for the light. */
export const OTHER = "other";

export interface LightProps {
  /** The key of the item under the pointer, anywhere on the page. */
  lit?: string;
  onLight: (key?: string) => void;
}

/** Sets the color of a mark, and the share of its width that it fills. */
export const colored = (color: string, share = 0): CSSProperties =>
  ({
    "--console-disk-color": color,
    "--console-disk-share": `${share * 100}%`,
  }) as CSSProperties;

/** Sets how far the name of a line is from the left. */
export const indented = (depth: number): CSSProperties =>
  ({ "--console-disk-depth": depth }) as CSSProperties;
