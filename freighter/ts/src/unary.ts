// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { breaker, errors } from "@synnaxlabs/x";
import type { z } from "zod";

import { Interrupted, Timeout, Unreachable } from "@/errors";
import type { Middleware } from "@/middleware";
import type { Transport } from "@/transport";

/**
 * An interface for an entity that implements a simple request-response transport
 * between two entities.
 */
export interface UnaryClient extends Transport {
  /**
   * Sends a request to the target server and waits until a response is received.
   * @param resSchema - The schema to validate the response against.
   * @param params - Context params this request starts with, ahead of any middleware.
   * @returns the decoded response.
   * @throws Error: if the server returns an error or the transport fails.
   */
  send: <RQ extends z.ZodType, RS extends z.ZodType = RQ>(
    target: string,
    req: z.input<RQ> | z.infer<RQ>,
    reqSchema: RQ,
    resSchema: RS,
    params?: Record<string, string>,
  ) => Promise<z.infer<RS>>;
}

/**
 * Reports whether a request to target with params is safe to send again after the
 * target may have received it.
 */
export type Replayable = (target: string, params?: Record<string, string>) => boolean;

/**
 * Wraps a unary client so it retries requests that fail on an unreachable target. It
 * retries a request that the target did not receive. When replayable allows it, it
 * also retries one that the target received, stopped while handling, or did not answer
 * in time.
 * @param onRetry - Receives each failure the breaker retries. Defaults to console.warn.
 * @param replayable - Defaults to allowing no request.
 */
export const unaryWithBreaker = (
  base: UnaryClient,
  cfg: breaker.Config,
  onRetry: (error: Error) => void = console.warn,
  replayable: Replayable = () => false,
): UnaryClient => {
  class WithBreaker implements UnaryClient {
    readonly wrapped: UnaryClient;

    constructor(wrapper: UnaryClient) {
      this.wrapped = wrapper;
    }

    use(...mw: Middleware[]) {
      this.wrapped.use(...mw);
    }

    async send<RQ extends z.ZodType, RS extends z.ZodType = RQ>(
      target: string,
      req: z.input<RQ> | z.infer<RQ>,
      reqSchema: RQ,
      resSchema: RS,
      params?: Record<string, string>,
    ): Promise<z.infer<RS>> {
      const brk = new breaker.Breaker(cfg);
      do
        try {
          return await this.wrapped.send(target, req, reqSchema, resSchema, params);
        } catch (err) {
          const e = errors.fromUnknown(err);
          const undelivered = e instanceof Unreachable && !e.delivered;
          const lost =
            e instanceof Unreachable ||
            e instanceof Interrupted ||
            e instanceof Timeout;
          if (!brk.canRetry || !(undelivered || (lost && replayable(target, params))))
            throw e;
          onRetry(new Error(brk.retryMessage, { cause: e }));
          await brk.wait();
        }
      while (true);
    }
  }
  return new WithBreaker(base);
};
