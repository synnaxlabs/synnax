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
import { niChassis } from "@/ni/chassis";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/ni/device/actions.gen";
import {
  analogInputPortsZ,
  analogOutputChannelsZ,
  counterInputChannelsZ,
  type Device,
  digitalInputChannelsZ,
  digitalOutputChannelsZ,
  hardwareZ,
} from "@/ni/device/types.gen";
import { rack } from "@/rack";

// The fields that path actions edit, checked for shape only. The Core validates them.
const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  serial: zod.nullToUndefined(z.string()),
  resourceName: z.string(),
  alias: z.string(),
  model: z.string(),
  chassis: zod.nullToUndefined(niChassis.keyZ),
  hardware: zod.nullToUndefined(hardwareZ),
  identifier: zod.nullToUndefined(z.string()),
  analogInput: analogInputPortsZ,
  analogOutput: z.record(zod.uint16, analogOutputChannelsZ),
  counterInput: z.record(zod.uint16, counterInputChannelsZ),
  digitalInput: z.record(zod.uint16, digitalInputChannelsZ),
  digitalOutput: z.record(zod.uint16, digitalOutputChannelsZ),
  group: zod.nullToUndefined(z.string()),
});

const applyPath = (state: Draft<Device>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { device }) => actions.replace(state, device),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a device in order. Path actions edit every field but the key and
 * the status.
 * @throws {Error} if the device cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the device that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Device | undefined =>
  action.type === "create" ? action.create.device : undefined;
