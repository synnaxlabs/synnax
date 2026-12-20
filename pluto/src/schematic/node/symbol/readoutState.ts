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

const isValve = (state: schematic.symbol.State): boolean =>
  state.type === "enumeration" &&
  state.enumeration != null &&
  Custom.VALVES.has(state.enumeration);

/**
 * @returns the state that the readout of a symbol shows: the state of a valve, else the
 * rate of a built-in pump. Undefined when the symbol has neither. spec is the drawing's
 * own, so a valve that a node gives another enumeration keeps its readout.
 */
export const readoutState = (
  spec: Pick<schematic.symbol.Spec, "states"> | undefined,
  builtin: boolean,
): schematic.symbol.State | undefined =>
  spec?.states.find(isValve) ??
  (builtin ? spec?.states.find(({ key }) => key === Flow.RATE.key) : undefined);
