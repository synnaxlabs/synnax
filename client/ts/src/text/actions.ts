// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { patch, zod } from "@synnaxlabs/x";
import type { Draft } from "immer";
import * as z from "zod";

import { actions } from "@/actions";
import { color } from "@/color";
import { project } from "@/project";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/text/actions.gen";
import type { Style } from "@/text/types.gen";

// The part of a text style that path actions edit. It checks shape, not validity: the
// Core validates, and a form holds an invalid value unsent while the cache shows it.
const documentZ = z.object({
  name: z.string(),
  handle: z.string(),
  size: z.number(),
  weight: z.number(),
  color: zod.nullToUndefined(color.refZ),
  project: zod.nullToUndefined(project.keyZ),
});

const applyPath = (state: Draft<Style>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { style }) => actions.replace(state, style),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a text style in order. Path actions edit only its name,
 * handle, size, weight, color, and project.
 * @throws {Error} if the text style cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/**
 * Converts an action from the camelCase form of the cached text style into the
 * snake_case form that the Core stores.
 */
export const encode = (state: Style, action: Action): Action =>
  action.type === "create"
    ? action
    : patch.camelToSnake(action, { schema: documentZ, data: state });

/** @returns the text style that a create action carries, or undefined for others. */
export const createOf = (action: Action): Style | undefined =>
  action.type === "create" ? action.create.style : undefined;
