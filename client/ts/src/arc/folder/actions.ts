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
} from "@/arc/folder/actions.gen";
import type { Folder } from "@/arc/folder/types.gen";

const documentZ = z.object({
  name: z.string(),
  handle: z.string(),
  parent: zod.nullToUndefined(z.string()),
  project: zod.nullToUndefined(z.string()),
});

const applyPath = (state: Draft<Folder>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { folder }) => actions.replace(state, folder),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a folder in order. Path actions edit only the folder's name,
 * handle, parent, and project.
 * @throws {Error} if the folder cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the folder that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Folder | undefined =>
  action.type === "create" ? action.create.folder : undefined;
