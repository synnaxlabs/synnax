// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";

import type { Config } from "@/schematic/node/registry";
import { bind } from "@/schematic/node/symbol/bind";
import { useResolved } from "@/schematic/node/symbol/resolve";
import { SYMBOL_VARIANT } from "@/schematic/node/symbol/spec";

const NO_SYMBOL: schematic.symbol.Ref = { type: "missing", key: "" };

/**
 * @returns the channels that the node the config draws writes commands to, with no
 * duplicates. A binding that no command of the symbol uses is left out, and a custom
 * symbol has none until it loads.
 */
export const useCommandChannels = (config: Config): channel.Key[] => {
  const { spec } = useResolved(
    config.variant === SYMBOL_VARIANT ? config.spec : NO_SYMBOL,
  );
  if (config.variant === SYMBOL_VARIANT)
    return spec == null
      ? []
      : bind.commandChannels(spec, config.states, config.commands);
  return "commandChannel" in config && config.commandChannel !== 0
    ? [config.commandChannel]
    : [];
};
