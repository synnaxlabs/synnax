// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Flow } from "@/schematic/flow";
import { Custom } from "@/schematic/node/common/custom";

const readsChannel = (
  bindings: Pick<schematic.StateBinding, "key" | "source">[],
  key: string,
): boolean => {
  const source = bindings.find((b) => b.key === key)?.source;
  return source?.type === "channel" && source.key != null;
};

/**
 * @returns the state that the readout of a symbol shows: the state of a valve, else the
 * rate of a built-in pump that reads a channel, else the first state with an
 * enumeration, its drawing's or one that the node picks. Undefined when the symbol has
 * none of them. spec is the drawing's own, so a valve that a node gives another
 * enumeration keeps its readout. bindings are the node's, which say whether a rate
 * reads a channel and which enumeration each state picks.
 */
export const readoutState = (
  spec: Pick<schematic.symbol.Spec, "states"> | undefined,
  builtin: boolean,
  bindings: Pick<schematic.StateBinding, "key" | "source" | "enumeration">[],
): schematic.symbol.State | undefined => {
  if (spec == null) return undefined;
  const rate =
    builtin && readsChannel(bindings, Flow.RATE.key)
      ? spec.states.find(({ key }) => key === Flow.RATE.key)
      : undefined;
  return (
    spec.states.find(Custom.isValve) ??
    rate ??
    spec.states.find(
      (s) =>
        s.type === "enumeration" &&
        (s.enumeration ?? bindings.find(({ key }) => key === s.key)?.enumeration) !=
          null,
    )
  );
};

/**
 * @returns whether the readout of state shows: as its node stores, else by the default
 * of its drawing.
 */
export const readoutShown = (
  state: schematic.symbol.State,
  { hidden }: Pick<schematic.ReadoutConfig, "hidden">,
): boolean => (hidden == null ? Custom.showsReadoutByDefault(state) : !hidden);

/**
 * @returns readout set to show or hide the readout of state. A choice that is the
 * default of the drawing stores none, so the readout follows the drawing again, as a
 * drop on the start side clears the side.
 */
export const showReadout = (
  state: schematic.symbol.State,
  readout: schematic.ReadoutConfig,
  shown: boolean,
): schematic.ReadoutConfig => ({
  ...readout,
  hidden: shown === Custom.showsReadoutByDefault(state) ? undefined : !shown,
});
