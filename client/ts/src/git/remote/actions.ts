// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { patch } from "@synnaxlabs/x";
import type { Draft } from "immer";
import * as z from "zod";

import { actions } from "@/actions";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/git/remote/actions.gen";
import { authZ, type Remote } from "@/git/remote/types.gen";

const documentZ = z.object({
  url: z.string(),
  branch: z.string(),
  folder: z.string(),
  auth: authZ,
});

const applyPath = (state: Draft<Remote>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { remote }) => actions.replace(state, remote),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a remote in order. Path actions edit every field but the key.
 * @throws {Error} if the remote cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the remote that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Remote | undefined =>
  action.type === "create" ? action.create.remote : undefined;
