// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { record } from "@synnaxlabs/x";
import type { z } from "zod";

import { aether } from "@/aether/aether";

/** The registry of a recording stand-in, and the states that it got. */
export interface Recorded<S extends z.ZodType<record.Unknown>> {
  registry: aether.ComponentRegistry;
  states: z.infer<S>[];
  last: () => z.infer<S> | undefined;
}

/**
 * Returns a registry of a Leaf that stands in for the worker component of the type and
 * keeps each state that it gets.
 */
export const createRecorder = <S extends z.ZodType<record.Unknown>>(
  type: string,
  schema: S,
): Recorded<S> => {
  const states: z.infer<S>[] = [];
  class Recorder extends aether.Leaf<S> {
    static readonly TYPE = type;
    override schema = schema;

    override afterUpdate(): void {
      states.push(this.state);
    }
  }
  return { registry: { [type]: Recorder }, states, last: () => states.at(-1) };
};

/**
 * Returns a registry of a Leaf that stands in for the worker component of the type and
 * reports its source as stale.
 */
export const createStale = <S extends z.ZodType<record.Unknown & { stale: boolean }>>(
  type: string,
  schema: S,
): aether.ComponentRegistry => {
  class Stale extends aether.Leaf<S> {
    static readonly TYPE = type;
    override schema = schema;

    override afterUpdate(): void {
      if (!this.state.stale) this.setState((s) => ({ ...s, stale: true }));
    }
  }
  return { [type]: Stale };
};
