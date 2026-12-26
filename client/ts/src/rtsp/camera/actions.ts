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
import { rack } from "@/rack";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/rtsp/camera/actions.gen";
import { authZ, type Camera, readZ } from "@/rtsp/camera/types.gen";
import { tls } from "@/tls";

const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  address: z.object({ host: z.string(), port: zod.nullToUndefined(zod.uint16.min(1)) }),
  transport: tls.transportZ,
  auth: authZ,
  reads: readZ.array(),
  group: zod.nullToUndefined(z.string()),
  project: zod.nullToUndefined(z.string()),
});

const applyPath = (state: Draft<Camera>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { camera }) => actions.replace(state, camera),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a camera in order. Path actions edit every field but the key and
 * the status.
 * @throws {Error} if the camera cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the camera that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Camera | undefined =>
  action.type === "create" ? action.create.camera : undefined;
