// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { net, type patch } from "@synnaxlabs/x";
import type { Draft } from "immer";
import { z } from "zod";

import { actions } from "@/actions";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/kafka/cluster/actions.gen";
import { type Cluster, clusterZ, readZ } from "@/kafka/cluster/types.gen";
import { rack } from "@/rack";

// The fields that path actions edit, checked for shape only. The Core validates them.
// A remove resets a defaulted field, so those fields keep the defaults of the cluster.
const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  brokers: net.addressZ.array(),
  transport: clusterZ.shape.transport,
  auth: clusterZ.shape.auth,
  reads: readZ.array(),
});

const applyPath = (state: Draft<Cluster>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { cluster }) => actions.replace(state, cluster),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a cluster in order. Path actions edit every field but the key and
 * the status.
 * @throws {Error} if the cluster cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the cluster that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Cluster | undefined =>
  action.type === "create" ? action.create.cluster : undefined;
