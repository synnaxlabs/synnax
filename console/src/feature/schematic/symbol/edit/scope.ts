// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Spec } from "@/feature/schematic/symbol/spec";

/** Scope is what the editor edits: one value of a state, or every value. */
export interface Scope {
  /** state is the key of the state whose values the editor shows. */
  state: string;
  /** value is the one value that edits change, or undefined for every value. */
  value?: number;
}

/** @returns the value that scope edits, or undefined when it edits every value. */
export const scopeAt = ({ state, value }: Scope): Spec.At | undefined =>
  value == null ? undefined : { state, value };

/** @returns scope on an enumeration state of states, as Spec.resolveState picks. */
export const resolveScope = (states: schematic.symbol.State[], scope: Scope): Scope => {
  const state = Spec.resolveState(states, scope.state);
  return state === scope.state ? scope : { state };
};
