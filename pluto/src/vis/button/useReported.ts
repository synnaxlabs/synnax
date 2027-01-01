// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { vis } from "@synnaxlabs/client";
import { Theming } from "@synnaxlabs/lyra/theming";
import type { color } from "@synnaxlabs/x";

import { telem } from "@/telem/aether";
import { Options } from "@/vis/options";
import { StateIndicator } from "@/vis/stateIndicator";

// What zero is for a button with no enumeration. Every other value is on.
const OFF: Options.State = { key: "off", name: "Off", value: 0 };

export interface UseReportedProps extends Pick<
  vis.ButtonConfig,
  "stateChannel" | "enumeration" | "stalenessTimeout"
> {
  aetherKey: string;
}

export interface UseReportedReturn extends Pick<
  StateIndicator.UseReturn,
  "stale" | "received"
> {
  /** The color of the state. Undefined when the state has none. */
  color?: color.Color;
  /** Whether the value is one other than zero. */
  on: boolean;
  /** Set when a person marked the state as abnormal. */
  abnormal?: boolean;
  /** Set when the value names no entry of the enumeration. */
  unmatched: boolean;
}

/**
 * @returns the state that a device reports for a button. A value other than zero takes
 * the primary color while no entry has a color, because the built-in entries have none.
 */
export const useReported = ({
  aetherKey,
  stateChannel: channel,
  enumeration,
  stalenessTimeout,
}: UseReportedProps): UseReportedReturn => {
  const { states, loading } = Options.use(enumeration);
  const t = Theming.use();
  const named = states.length > 0;
  const { key, unmatched, stale, received } = StateIndicator.use({
    aetherKey,
    source: telem.streamChannelValue({ channel }),
    options: named ? states : [OFF],
    stalenessTimeout,
  });
  if (loading) return { on: false, unmatched: false, stale, received };
  const entry = states.find((s) => s.key === key);
  const on = named ? entry != null && entry.value !== 0 : unmatched;
  const colored = states.some((s) => s.color != null);
  return {
    color: entry?.color ?? (on && !colored ? t.colors.primary.z : undefined),
    on,
    abnormal: entry?.abnormal,
    unmatched: named && unmatched,
    stale,
    received,
  };
};
