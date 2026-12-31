// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";

import { Channel } from "@/channel";
import type { Custom } from "@/schematic/node/common/custom";
import {
  channels,
  type ChannelTarget,
  commanded,
  read,
  sinks,
  type Sourced,
  sources,
} from "@/schematic/node/symbol/bind/bind";
import { SymbolNode } from "@/vis/symbolNode";

export interface UseProps extends Pick<
  SymbolNode.UseProps,
  "aetherKey" | "stalenessTimeout"
> {
  states: Sourced[];
  /** commands are the channels that the commands of the symbol write. */
  commands?: ChannelTarget[];
}

export interface UseReturn extends Pick<SymbolNode.UseReturn, "set"> {
  readings: Custom.Readings;
  /** commanded holds the newest value of each command target, by its key. */
  commanded: Record<string, number>;
  /** deleted holds the channels of the symbol that the Core deleted. */
  deleted: channel.Key[];
}

const NO_COMMANDS: ChannelTarget[] = [];

/** @returns what the channels bound to a symbol read, and a write to its commands. */
export const use = ({
  states,
  commands: bindings = NO_COMMANDS,
  ...rest
}: UseProps): UseReturn => {
  const commands = bindings.map(({ channel }) => channel);
  const { readings, set } = SymbolNode.use({
    ...rest,
    sources: sources(states),
    sinks: sinks(bindings),
  });
  const deleted = Channel.useDeletedKeys([...channels(states), ...commands]);
  return {
    readings: read(states, readings),
    commanded: commanded(states, readings),
    deleted: [...deleted],
    set,
  };
};
