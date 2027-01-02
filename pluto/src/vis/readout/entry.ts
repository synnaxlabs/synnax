// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { vis } from "@synnaxlabs/client";

import { telem } from "@/telem/aether";
import { Options } from "@/vis/options";
import { StateIndicator } from "@/vis/stateIndicator";

export interface UseEntryProps extends Pick<
  vis.ReadoutConfig,
  "channel" | "enumeration" | "stalenessTimeout"
> {
  aetherKey: string;
  /** The unit of the entry values. Empty, the default, takes that of the sample. */
  units?: string;
  /** Set while the data type of the channel loads. */
  loading: boolean;
}

export interface UseEntryReturn {
  states: Options.State[];
  /** Set once the data type of the channel and the entries have loaded. */
  ready: boolean;
  /** The entry that the latest sample matches. */
  entry?: Options.State;
  /** Set when the sample shows as a number, as no entry names it. */
  unnamed: boolean;
  stale: boolean;
  /** Whether a sample has arrived. */
  received: boolean;
}

/** @returns the entry that names the latest sample of a channel. */
export const useEntry = ({
  aetherKey,
  loading,
  channel,
  enumeration,
  units = "",
  stalenessTimeout,
}: UseEntryProps): UseEntryReturn => {
  const { states, loading: statesLoading } = Options.use(enumeration);
  const { key, unmatched, stale, received } = StateIndicator.use({
    aetherKey,
    // A float32 finds its entry as it is, so only a conversion has digits to drop.
    source: telem.streamChannelValue({ channel, units, shortest: units !== "" }),
    options: states,
    stalenessTimeout,
  });
  const ready = !loading && !statesLoading;
  return {
    states,
    ready,
    entry: ready ? states.find((s) => s.key === key) : undefined,
    // An enumeration with no entries names nothing, so each sample shows as a number.
    unnamed: ready && (unmatched || states.length === 0),
    stale,
    received,
  };
};
