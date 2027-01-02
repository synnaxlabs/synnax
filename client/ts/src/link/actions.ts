// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type patch, TimeSpan, zod } from "@synnaxlabs/x";
import type { Draft } from "immer";
import * as z from "zod";

import { actions } from "@/actions";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/link/actions.gen";
import { type Link, routeZ } from "@/link/types.gen";
import { secret } from "@/secret";

// The type check fails when a link gets a field that is not here.
const documentZ = z.object({
  handle: z.string(),
  name: z.string(),
  route: routeZ,
  secret: secret.keyZ,
  backups: zod.nullToUndefined(z.object({ interval: TimeSpan.z, keep: z.number() })),
} satisfies Record<Exclude<keyof Link, "key" | "status">, z.ZodType>);

const applyPath = (state: Draft<Link>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { link }) => actions.replace(state, link),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a link in order. Path actions edit every field but the key and the
 * status.
 * @throws {Error} if the link cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the link that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Link | undefined =>
  action.type === "create" ? action.create.link : undefined;
