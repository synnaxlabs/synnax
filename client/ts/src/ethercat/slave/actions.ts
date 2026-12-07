// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type patch, TimeStamp, zod } from "@synnaxlabs/x";
import type { Draft } from "immer";
import { z } from "zod";

import { actions } from "@/actions";
import { channel } from "@/channel";
import { etherCATMaster } from "@/ethercat/master";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/ethercat/slave/actions.gen";
import {
  opModeChoiceZ,
  opModeZ,
  pdOsZ,
  readBindingZ,
  settingsZ,
  type Slave,
  startupParameterZ,
  writeBindingZ,
} from "@/ethercat/slave/types.gen";
import { rack } from "@/rack";

// The fields that path actions edit, checked for shape only. The Core validates them.
const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  serial: z.number(),
  vendorId: z.number(),
  productCode: z.number(),
  revision: z.number(),
  master: etherCATMaster.keyZ,
  pdos: pdOsZ,
  opModes: opModeZ.array(),
  switchedAt: zod.nullToUndefined(TimeStamp.z),
  settings: zod.nullToUndefined(settingsZ),
  identifier: z.string(),
  disabled: z.boolean(),
  opMode: zod.nullToUndefined(opModeChoiceZ),
  startupParameters: startupParameterZ.array(),
  readIndex: zod.nullToUndefined(channel.keyZ),
  writeStateIndex: zod.nullToUndefined(channel.keyZ),
  readBindings: readBindingZ.array(),
  writeBindings: writeBindingZ.array(),
  group: zod.nullToUndefined(z.string()),
});

const applyPath = (state: Draft<Slave>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { slave }) => actions.replace(state, slave),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a slave in order. Path actions edit every field but the key.
 * @throws {Error} if the slave cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the slave that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Slave | undefined =>
  action.type === "create" ? action.create.slave : undefined;
