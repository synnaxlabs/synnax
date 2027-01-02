// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, type patch, zod } from "@synnaxlabs/x";
import type { Draft } from "immer";
import * as z from "zod";

import { actions } from "@/actions";
import { channel } from "@/channel";
import { ranger } from "@/ranger";
import { status } from "@/status";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/view/actions.gen";
import {
  channelGroupingZ,
  channelSortZ,
  rangeLayoutZ,
  rangeSortZ,
  statusSortZ,
  type Type,
  type View,
} from "@/view/types.gen";

const BASE = {
  name: z.string(),
  icon: zod.nullToUndefined(z.string()),
  color: zod.nullToUndefined(color.colorZ),
};

const DOCUMENTS: Record<Type, z.ZodObject> = {
  range: z.object({
    ...BASE,
    where: zod.nullToUndefined(ranger.whereZ),
    sort: rangeSortZ,
    layout: rangeLayoutZ,
  }),
  status: z.object({
    ...BASE,
    where: zod.nullToUndefined(status.whereZ),
    sort: statusSortZ,
  }),
  channel: z.object({
    ...BASE,
    where: zod.nullToUndefined(channel.whereZ),
    sort: channelSortZ,
    grouping: channelGroupingZ,
  }),
};

const applyPath = (state: Draft<View>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, DOCUMENTS[state.type]);

const handlers: Handlers = {
  create: (state, { view }) => actions.replace(state, view),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a view in order. Path actions edit only the view's name, icon,
 * color, and filter, the sort and layout of a range view, the sort of a status view,
 * and the sort and grouping of a channel view.
 * @throws {Error} if the view cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the view that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): View | undefined =>
  action.type === "create" ? action.create.view : undefined;
