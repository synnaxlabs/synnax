// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type patch, zod } from "@synnaxlabs/x";
import type { Draft } from "immer";
import * as z from "zod";

import { actions } from "@/actions";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/ethercat/master/actions.gen";
import type { Master } from "@/ethercat/master/types.gen";
import { rack } from "@/rack";

// The fields that path actions edit, checked for shape only. The Core validates them.
const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  interface: z.string(),
  networkName: z.string(),
  slaves: z.uuid().array(),
  group: zod.nullToUndefined(z.string()),
});

const applyPath = (state: Draft<Master>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { master }) => actions.replace(state, master),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a master in order. Path actions edit every field but the key.
 * @throws {Error} if the master cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the master that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Master | undefined =>
  action.type === "create" ? action.create.master : undefined;
