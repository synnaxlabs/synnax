// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { control, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import { type Action, rename, type Stored } from "@/channel/actions";
import { type Payload, payloadZ } from "@/channel/types.gen";
import { group } from "@/group";

// The Core stores neither the leaseholder nor the concurrency. A key holds its
// leaseholder above 20 bits, and every virtual channel is shared.
const fromStored = (stored: Stored): Payload =>
  zod.parse(
    payloadZ,
    {
      ...stored,
      leaseholder: stored.key >>> 20,
      concurrency: stored.virtual
        ? control.Concurrency.shared
        : control.Concurrency.exclusive,
    },
    { label: "created channel" },
  );

/** @returns the channel that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Payload | undefined =>
  action.type === "create" ? fromStored(action.create.channel) : undefined;

const documentZ = z.object({
  dataType: payloadZ.shape.dataType,
  calculated: z.boolean(),
  calculation: zod.nullToUndefined(z.uuid()),
  group: zod.nullToUndefined(group.keyZ),
  description: z.string(),
});

/**
 * Applies actions to a channel in order. Path actions edit only the channel's data
 * type, calculated flag, calculation, group, and description.
 * @throws {Error} if the channel cannot hold an action, such as a set of its key.
 */
export const reduceAll = actions.createReduceAll<Payload, Action>((state, action) => {
  switch (action.type) {
    case "create": {
      const { calculated, calculation } = state;
      const result = actions.replace(state, fromStored(action.create.channel));
      // A create holds no calculation field, so the cached ones stay.
      Object.assign(state, { calculated, calculation });
      return result;
    }
    case "rename": {
      const prev = state.name;
      if (prev === action.rename.name) return actions.NO_OP_RESULT;
      state.name = action.rename.name;
      return { inverse: [rename({ name: prev })], targets: ["name"] };
    }
    default:
      return actions.applyField(state, action, documentZ);
  }
});
