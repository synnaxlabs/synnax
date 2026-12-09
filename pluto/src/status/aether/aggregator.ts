// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import * as z from "zod";

import { aether } from "@/aether/aether";
import {
  type Adder,
  type AsyncErrorHandler,
  createAsyncErrorHandler,
  createErrorHandler,
  type ErrorHandler,
  type Log,
} from "@/status/aether/errorHandler";

export const aggregatorStateZ = z.object({ statuses: status.statusZ().array() });
export interface AggregatorState extends z.infer<typeof aggregatorStateZ> {}

const CONTEXT_KEY = "status.aggregator";

/** The number of statuses the aggregator keeps for main to read. */
export const HISTORY = 50;

interface ContextValue {
  add: Adder;
  create: (spec: status.Crude) => status.Status;
  log: Log;
}

export class Aggregator extends aether.Composite<typeof aggregatorStateZ> {
  static readonly TYPE: string = "status.Aggregator";
  override schema = aggregatorStateZ;

  override afterUpdate(ctx: aether.Context): void {
    if (ctx.wasSetPreviously(CONTEXT_KEY)) return;
    ctx.set(CONTEXT_KEY, {
      add: this.add.bind(this),
      create: status.create,
      log: (message: string) => this.instrumentation.L.error(message),
    });
  }

  private add(spec: status.Crude): void {
    const stat = status.create(spec);
    this.setState((p) => ({
      ...p,
      statuses: [...p.statuses.filter((s) => s.key !== stat.key), stat].slice(-HISTORY),
    }));
  }
}

export const useAdder = (ctx: aether.Context): Adder =>
  ctx.get<ContextValue>(CONTEXT_KEY).add;

export const useOptionalAdder = (ctx: aether.Context): Adder => {
  const agg = ctx.getOptional<ContextValue>(CONTEXT_KEY);
  if (agg != null) return agg.add;
  return () => {};
};
export const useErrorHandler = (ctx: aether.Context): ErrorHandler => {
  const { add, log } = ctx.get<ContextValue>(CONTEXT_KEY);
  return createErrorHandler(add, log);
};

export const useAsyncErrorHandler = (ctx: aether.Context): AsyncErrorHandler => {
  const { add, log } = ctx.get<ContextValue>(CONTEXT_KEY);
  return createAsyncErrorHandler(add, log);
};

export const REGISTRY: aether.ComponentRegistry = {
  [Aggregator.TYPE]: Aggregator,
};
