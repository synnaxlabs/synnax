// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { text } from "@synnaxlabs/x";
import { useEffect } from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { value } from "@/vis/value/aether";

export const basePropsZ = value.Value.z
  .partial({ color: true })
  .omit({
    stale: true,
    received: true,
    width: true,
    groupWidth: true,
    missing: true,
    gutter: true,
  })
  .extend({ level: text.levelZ.optional() });

export interface UseProps extends z.input<typeof basePropsZ> {
  aetherKey: string;
}

export interface UseReturn {
  width: number;
  /** The width of the host of a group. Undefined without one, or before it draws. */
  groupWidth?: number;
  stale: boolean;
  /** Whether a sample has arrived. */
  received: boolean;
  /**
   * Why the sparkline has no line after its read: the channel has no samples, or it has
   * only NaN. Undefined before the read ends, and while a line draws.
   */
  missing?: value.Missing;
  /** The width at the right of the sparkline that its marks take, in pixels. */
  gutter: number;
}

export const use = ({
  aetherKey,
  box,
  telem,
  color,
  fill,
  precision,
  minWidth,
  level = "small",
  notation,
  location,
  side,
  stalenessColor,
  stalenessTimeout,
  clip,
  borderRadius,
  placeholder,
  group,
  sparkline,
  faded,
  footer,
}: UseProps): UseReturn => {
  const memoProps = useMemoDeepEqual({
    box,
    telem,
    color,
    fill,
    precision,
    level,
    minWidth,
    notation,
    stalenessColor,
    stalenessTimeout,
    location,
    side,
    clip,
    borderRadius,
    placeholder,
    group,
    sparkline,
    faded,
    footer,
  });
  const [, state, setState] = Aether.use({
    aetherKey,
    type: value.Value.TYPE,
    schema: value.Value.z,
    initialState: memoProps,
  });
  useEffect(() => setState((prev) => ({ ...prev, ...memoProps })), [memoProps]);
  return {
    width: state.width ?? state.minWidth,
    groupWidth: state.groupWidth,
    stale: state.stale,
    received: state.received,
    missing: state.missing,
    gutter: state.gutter,
  };
};
