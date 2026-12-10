// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { Series, TimeSpan } from "@synnaxlabs/x";
import { onTestFinished, vi } from "vitest";
import type { z } from "zod";

import { framer } from "@/framer";
import { query } from "@/query";
import { secret } from "@/secret";
import { PushStreamer } from "@/testutil";

export const usesOf = (key: secret.Key) => [{ type: "certificate", key }];

export const movedUsesOf = (key: secret.Key) => [
  { type: "certificate", key: `${key}-moved` },
];

/** A wait longer than the debounce of a uses refetch. */
export const PAST_DEBOUNCE = TimeSpan.seconds(1).milliseconds;

/** Fakes the timers of a uses refetch until the test finishes. */
export const fakeRefetchTimers = (): void => {
  vi.useFakeTimers({
    toFake: ["setTimeout", "clearTimeout", "Date", "Temporal"],
    shouldAdvanceTime: true,
  });
  onTestFinished(() => {
    vi.useRealTimers();
  });
};

interface RetrieveRequest {
  where: { key: { eq?: secret.Key; in?: secret.Key[] } };
  includeUses?: boolean;
}

export interface Gate {
  reached: boolean;
  release: (err: Error | null) => void;
}

/**
 * Creates a secret client on a fake transport. `core.usesOf` gives the uses that the
 * Core returns, and `core.failing` returns the error of a retrieve, if any. A retrieve
 * that asks for uses records its keys in `usesRequests`.
 */
export const createFake = async () => {
  const usesRequests: secret.Key[][] = [];
  const errors: unknown[] = [];
  const core = {
    usesOf,
    failing: null as ((keys: secret.Key[], uses: boolean) => Error | null) | null,
    gate: null as Gate | null,
    gated: null as Promise<Error | null> | null,
  };
  const send = async (
    target: string,
    req: RetrieveRequest,
    _: z.ZodType,
    res: z.ZodType,
  ) => {
    if (target !== "/secret/retrieve")
      throw new Error(`unexpected request to ${target}`);
    const { eq, in: keys = eq == null ? [] : [eq] } = req.where.key;
    const uses = req.includeUses === true;
    if (uses) {
      usesRequests.push(keys);
      if (core.gated != null) {
        const gated = core.gated;
        core.gated = null;
        core.gate!.reached = true;
        const err = await gated;
        if (err != null) throw err;
      }
    }
    const err = core.failing?.(keys, uses) ?? null;
    if (err != null) throw err;
    return res.parse({
      secrets: keys.map((key) => ({
        key,
        name: key,
        source: "stored",
        updated: 0,
        ...(uses && { uses: core.usesOf(key) }),
      })),
    });
  };
  const unary = { use: () => {}, send } as unknown as UnaryClient;
  let stream = new PushStreamer();
  let opened = 0;
  const cache = new query.Cache({
    openStreamer: async () => {
      opened++;
      if (opened > 1) stream = new PushStreamer();
      return stream;
    },
    breaker: { baseInterval: TimeSpan.milliseconds(1) },
    onError: (err) => errors.push(err),
  });
  onTestFinished(async () => await cache.close());
  const secrets = new secret.Client({ unary, cache });
  await cache.ensureStreaming();
  const change = (...keys: secret.Key[]): void =>
    stream.push(
      new framer.Frame({
        [query.REFERENCE_CHANGE_CHANNEL_NAME]: new Series(
          keys.map((key) => `${secret.TYPE_RESOURCE_ID.type}:${key}`),
        ),
      }),
    );
  const remove = (key: secret.Key): void =>
    stream.push(new framer.Frame({ [secret.DELETE_CHANNEL_NAME]: new Series([key]) }));
  const watch = async (...keys: secret.Key[]) => {
    for (const key of keys) {
      const q = { key, includeUses: true };
      onTestFinished(secrets.watch(q).onChange(() => {}));
      await secrets.retrieve(q);
    }
  };
  const gateNext = (): Gate => {
    let release: (err: Error | null) => void = () => {};
    core.gated = new Promise((resolve) => (release = resolve));
    const gate: Gate = { reached: false, release: (err) => release(err) };
    core.gate = gate;
    return gate;
  };
  const cachedUses = (key: secret.Key) => {
    const cached = secrets.watch({ key, includeUses: true }).getCached();
    return query.isLive(cached) ? cached.uses : undefined;
  };
  return {
    secrets,
    core,
    usesRequests,
    errors,
    change,
    remove,
    watch,
    gateNext,
    cachedUses,
    drop: () => stream.drop(),
    reopened: () => opened,
  };
};
