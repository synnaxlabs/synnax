// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { control, unit as xUnit, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import {
  type Action,
  labelUnit,
  rename,
  setUnit,
  type Stored,
} from "@/channel/actions";
import { handleZ, type Key, type Payload, payloadZ } from "@/channel/types.gen";
import { group } from "@/group";
import type { node } from "@/node";
import { project } from "@/project";

// The leaseholder of a free channel, which its key holds above 20 bits. Those bits of
// any other key name no node.
const FREE: node.Key = 4095;

const isFree = (key: Key): boolean => key >>> 20 === FREE;

// The Core stores neither the leaseholder nor the concurrency. Every virtual channel is
// shared.
const fromStored = (stored: Stored, leaseholder: node.Key): Payload =>
  zod.parse(
    payloadZ,
    {
      ...stored,
      unit: stored.units[stored.unit],
      unitKey: stored.unit,
      // A retrieve gives no units for a channel that never had one.
      units: Object.keys(stored.units).length === 0 ? undefined : stored.units,
      leaseholder,
      concurrency: stored.virtual
        ? control.Concurrency.shared
        : control.Concurrency.exclusive,
    },
    { label: "created channel" },
  );

/**
 * @param host - The node that the client is connected to, which leases every channel
 * that is not free.
 * @returns the channel that a create action carries, or undefined for another action or
 * when the channel needs a host that is not known yet.
 */
export const createOf = (
  action: Action,
  host: node.Key | undefined,
): Payload | undefined => {
  if (action.type !== "create") return undefined;
  const { channel } = action.create;
  const leaseholder = isFree(channel.key) ? FREE : host;
  return leaseholder == null ? undefined : fromStored(channel, leaseholder);
};

const documentZ = z.object({
  dataType: payloadZ.shape.dataType,
  calculated: z.boolean(),
  calculation: zod.nullToUndefined(z.uuid()),
  project: zod.nullToUndefined(project.keyZ),
  group: zod.nullToUndefined(group.keyZ),
  handle: handleZ,
  name: z.string(),
  description: z.string(),
  units: payloadZ.shape.units,
  unitKey: payloadZ.shape.unitKey,
});

/**
 * Applies actions to a channel in order. Path actions edit only the channel's data
 * type, calculated flag, calculation, project, group, handle, name, description, units,
 * and unit key.
 * @throws {Error} if the channel cannot hold an action, such as a set of its key.
 */
export const reduceAll = actions.createReduceAll<Payload, Action>((state, action) => {
  switch (action.type) {
    case "create": {
      const { calculated, calculation, leaseholder } = state;
      const created = fromStored(action.create.channel, leaseholder);
      const result = actions.replace(state, created);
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
    case "set_unit": {
      const { unit: prev = "" } = state;
      const unit = xUnit.normalize(action.setUnit.unit);
      if (prev === unit) return actions.NO_OP_RESULT;
      // The Core picks the entry of the unit, and sends it after this action.
      state.unit = unit;
      return { inverse: [setUnit({ unit: prev })], targets: ["unit"] };
    }
    case "label_unit": {
      const { unit: current = "", unitKey, units = {} } = state;
      const { key } = action.labelUnit;
      const unit = xUnit.normalize(action.labelUnit.unit);
      const prev = units[key] ?? "";
      if (prev === unit) return actions.NO_OP_RESULT;
      // The entry has another text while the Core picks the one of a new unit.
      if (key === unitKey && prev === current) state.unit = unit;
      state.units = { ...units, [key]: unit };
      return { inverse: [labelUnit({ key, unit: prev })], targets: ["unit"] };
    }
    default: {
      const result = actions.applyField(state, action, documentZ);
      if (actions.changesField(action, ["unit_key"]))
        state.unit = state.units?.[state.unitKey] ?? "";
      return result;
    }
  }
});
