// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { destructor, errors } from "@synnaxlabs/x";
import * as z from "zod";

import { query } from "@/query";

/**
 * One request in a batch: the endpoint it targets, such as `/group/create`, and the
 * payload that endpoint takes on its own. Build them with the domain clients, such as
 * `client.groups.createRequest` and `client.channels.setGroupRequest`.
 */
export interface Request<P = unknown> {
  endpoint: string;
  payload: P;
  /**
   * Writes the change the request makes to the client cache, before the Core answers.
   * Returns a rollback.
   */
  apply?: () => destructor.Destructor;
  /** Writes the response of the Core to the client cache, after the batch commits. */
  applyResponse?: (res: unknown) => void;
}

const sendReqZ = z.object({
  requests: z.object({ endpoint: z.string(), payload: z.unknown() }).array(),
});
const sendResZ = z.object({
  responses: z
    .unknown()
    .array()
    .default(() => []),
});

/** Runs the cache write of each request. A throw rolls back the writes before it. */
const applyAll = (requests: Request[]): destructor.Destructor[] => {
  const rollbacks: destructor.Destructor[] = [];
  try {
    for (const { apply } of requests) if (apply != null) rollbacks.push(apply());
  } catch (e) {
    destructor.unwind(...rollbacks);
    throw errors.fromUnknown(e);
  }
  return rollbacks;
};

/**
 * Takes the position of the failed request, such as "requests.0", off the start of the
 * message of e. The position means nothing to the person who reads the message, and a
 * path error keeps it in its path.
 */
const withoutPosition = (e: unknown): Error => {
  const err = errors.fromUnknown(e);
  err.message = err.message.replace(/^requests\.\d+(?:: |\.)/, "");
  return err;
};

/** Runs several write requests against the Core as one transaction. */
export class Client {
  private readonly unary: UnaryClient;

  constructor(unary: UnaryClient) {
    this.unary = unary;
  }

  /**
   * Runs the requests in order in one transaction. The first failure fails the whole
   * batch, and nothing commits. The cache writes of the requests apply before the batch
   * runs, apply again when it commits, and roll back when it fails. Then each request
   * writes its response to the cache.
   * @returns one response per request, in order.
   * @throws {ValidationError} if a request targets an endpoint the batch does not
   * accept, or if a request is invalid.
   * @throws {Error} if a cache write throws before the batch runs, after the writes
   * before it roll back, or the first that throws after the batch commits.
   */
  async send(requests: Request[], opts: query.WriteOptions = {}): Promise<unknown[]> {
    const wire = requests.map(({ endpoint, payload }) => ({ endpoint, payload }));
    const res = await query.optimistic({
      rollbacks: applyAll(requests),
      onOptimistic: opts.onOptimistic,
      commit: async () => {
        try {
          return await this.unary.send(
            "/batch",
            { requests: wire },
            sendReqZ,
            sendResZ,
          );
        } catch (e) {
          throw withoutPosition(e);
        }
      },
    });
    // The batch committed, so every request writes its response, and a request that
    // holds something in its cache write releases it, even when another one throws.
    let failure: unknown;
    const attempt = (write: () => void): void => {
      try {
        write();
      } catch (e) {
        failure ??= e;
      }
    };
    for (const { apply } of requests) attempt(() => apply?.());
    for (const [i, { applyResponse }] of requests.entries())
      attempt(() => applyResponse?.(res.responses[i]));
    if (failure != null) throw errors.fromUnknown(failure);
    return res.responses;
  }
}
