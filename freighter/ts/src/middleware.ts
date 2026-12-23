// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/**
 * Context is the metadata associated with a Freighter transport request.
 * @property target - The target the request is being issued to.
 * @property protocol - The protocol used to issue the request.
 * @property params - Arbitrary string parameters that can be set by client side
 * middleware and read by server side middleware.
 */
export interface Context {
  target: string;
  role: Role;
  protocol: string;
  params: Record<string, string>;
}

export const ROLES = ["client", "server"] as const;
export type Role = (typeof ROLES)[number];

/**
 * Next executes the next middleware in the chain, returning the resulting context. It
 * throws if any downstream middleware or the finalizer throws.
 */
export type Next = (ctx: Context) => Promise<Context>;

/**
 * Middleware represents a general middleware function that can be used to parse/attach
 * metadata to a request or alter its behavior. It should call next to continue the
 * chain and may throw to abort the request.
 */
export type Middleware = (ctx: Context, next: Next) => Promise<Context>;

/** The last step of the chain, which sends the request. It throws if it fails. */
type Finalizer = (ctx: Context) => Promise<Context>;

/** MiddlewareCollector holds the middleware of a Transport and runs it in order. */
export class MiddlewareCollector {
  middleware: Middleware[] = [];

  /** Implements the Transport interface */
  use(...mw: Middleware[]): void {
    this.middleware.push(...mw);
  }

  /**
   * Runs each middleware in order with the context, then calls the finalizer with it.
   * @param ctx - The context to pass to the middleware.
   * @returns The context produced by the chain. Throws if any middleware or the
   * finalizer throws.
   */
  async executeMiddleware(ctx: Context, finalizer: Finalizer): Promise<Context> {
    const next =
      (i: number): Next =>
      async (md: Context): Promise<Context> => {
        const middleware = this.middleware[i];
        if (middleware == null) return await finalizer(md);
        return await middleware(md, next(i + 1));
      };
    return await next(0)(ctx);
  }
}
