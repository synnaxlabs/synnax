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
import { channel } from "@/channel";
import { group } from "@/group";
import { project } from "@/project";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/video/actions.gen";
import type { Video } from "@/video/types.gen";

// The fields that path actions edit, as the Core's document holds them. The Core
// sends a cleared channel, group, or project as null.
const documentZ = z.object({
  name: z.string(),
  channel: zod.nullToUndefined(channel.keyZ),
  group: zod.nullToUndefined(group.keyZ),
  project: zod.nullToUndefined(project.keyZ),
});

const applyPath = (state: Draft<Video>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { video }) => actions.replace(state, video),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a video view in order. Path actions edit every field but the key.
 * @throws {Error} if the video view cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the video view that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Video | undefined =>
  action.type === "create" ? action.create.video : undefined;

/** @returns the fields that the actions edit, so an undo reverts one at a time. */
export const kindOf = (actions: Action[]): string =>
  actions.map((a) => (a.type === "create" ? a.type : patch.pathOf(a)[0])).join();
