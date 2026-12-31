// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Declarations of the exports below name the auth schema types of the client.
import {
  type auth as _auth,
  InternalError,
  link,
  type status as clientStatus,
  Synnax,
  synnaxParamsZ,
} from "@synnaxlabs/client";
import { deep, TimeStamp } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { status } from "@/status/aether";
import { Pool } from "@/synnax/aether/pool";

const stateZ = z.object({ props: synnaxParamsZ.nullable() });

/**
 * Reports e, an internal error of the client of the Core named name, through handle. An
 * InternalError gives its own message and description, and is named after the kind of
 * record it belongs to when it has one. Any other error is a failure to sync with the
 * Core.
 */
export const handleInternalError = (
  handle: (exc: unknown, heading: clientStatus.Heading) => void,
  e: Error,
  name: string,
): void => {
  if (InternalError.matchExact(e))
    handle(e.cause, {
      message: e.message,
      name: e.subject ?? name,
      description: e.description,
    });
  else handle(e, { message: "Failed to sync with Core", name });
};

export interface ContextValue {
  client: Synnax | null;
}

export const ZERO_CONTEXT_VALUE: ContextValue = {
  client: null,
};

export class Provider extends aether.Composite<typeof stateZ, ContextValue> {
  static readonly TYPE = "synnax.Provider";
  static readonly stateZ = stateZ;
  override schema = Provider.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    if (!ctx.wasSetPreviously(CONTEXT_KEY)) set(ctx, ZERO_CONTEXT_VALUE);
    if (!ctx.wasSetPreviously(POOL_KEY)) ctx.set(POOL_KEY, null);
    if (this.state.props == null) {
      this.closeClient();
      set(ctx, this.internal);
      ctx.set(POOL_KEY, null);
      return;
    }

    if (
      this.prevState.props != null &&
      deep.equal(this.state.props, this.prevState.props) &&
      this.internal.client != null
    )
      return;

    this.closeClient();
    const handleError = status.useErrorHandler(ctx);
    const name = this.state.props.name ?? "";
    this.internal.client = new Synnax({
      ...this.state.props,
      onInternalError: (e) => handleInternalError(handleError, e, name),
    });
    this.pool = new Pool(this.internal.client);
    set(ctx, this.internal);
    ctx.set(POOL_KEY, this.pool);
  }

  override afterDelete(): void {
    this.closeClient();
  }

  private pool: Pool | null = null;

  private closeClient(): void {
    if (this.internal.client == null) return;
    this.pool?.close();
    this.pool = null;
    // The aether lifecycle is synchronous, so the close failure is logged
    // rather than awaited or surfaced to the user.
    this.internal.client
      .close()
      .catch((e: unknown) => console.error("failed to close client", e));
    this.internal.client = null;
  }
}

const linkedStateZ = z.object({ link: link.keyZ });

interface LinkedInternalState {
  pool: Pool | null;
  link: link.Key | null;
}

/** Gives its children the client of a linked Core instead of the client of the page. */
export class LinkedProvider extends aether.Composite<
  typeof linkedStateZ,
  LinkedInternalState
> {
  static readonly TYPE = "synnax.LinkedProvider";
  static readonly stateZ = linkedStateZ;
  override schema = LinkedProvider.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    const pool = ctx.get(POOL_KEY);
    const { link } = this.state;
    const { internal: i } = this;
    const held = pool === i.pool && link === i.link;
    if (held && ctx.wasSetPreviously(CONTEXT_KEY)) return;
    this.release();
    i.pool = pool;
    i.link = link;
    set(ctx, { client: pool?.acquire(link) ?? null });
  }

  override afterDelete(): void {
    this.release();
  }

  private release(): void {
    const { pool, link } = this.internal;
    if (link != null) pool?.release(link);
    this.internal.pool = null;
    this.internal.link = null;
  }
}

const CONTEXT_KEY = aether.createContextKey<ContextValue>("pluto-client-context");

const POOL_KEY = aether.createContextKey<Pool | null>("pluto-linked-client-pool");

const set = (ctx: aether.Context, value: ContextValue): void =>
  ctx.set(CONTEXT_KEY, value);

export const use = (ctx: aether.Context): Synnax | null =>
  ctx.get(CONTEXT_KEY)?.client ?? null;

/**
 * @returns the current time of the Core of the client: the local time less the measured
 * clock skew. Without a client, it is the local time.
 */
export const now = (client: Synnax | null): TimeStamp => {
  const time = TimeStamp.now();
  return client == null ? time : time.sub(client.connection.status.details.clockSkew);
};

export const REGISTRY: aether.ComponentRegistry = {
  [Provider.TYPE]: Provider,
  [LinkedProvider.TYPE]: LinkedProvider,
};
