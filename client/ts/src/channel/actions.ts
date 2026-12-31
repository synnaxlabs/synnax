// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { patch, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import { keyZ, nameZ, originZ, unitKeyZ } from "@/channel/types.gen";
import { group } from "@/group";
import { project } from "@/project";

/** The channel as the Core stores it, which a create action carries. */
export const storedZ = z.object({
  key: keyZ,
  name: nameZ,
  dataType: z.string(),
  virtual: z.boolean(),
  description: z.string().default(""),
  project: zod.nullToUndefined(project.keyZ),
  group: zod.nullToUndefined(group.keyZ),
  origin: zod.nullToUndefined(originZ),
  reduced: z.boolean().default(false),
  unit: unitKeyZ.default(0),
  units: z.record(unitKeyZ, z.string()).default(() => ({})),
});

export type Stored = z.infer<typeof storedZ>;

/**
 * Create replaces the channel with the given created state. Emitted by the Core when a
 * channel is created; clients never dispatch it.
 */
export const createPayloadZ = z.object({ channel: storedZ });

export type CreatePayload = z.infer<typeof createPayloadZ>;

/** Rename renames the channel. */
export const renamePayloadZ = z.object({ name: nameZ });

export type RenamePayload = z.infer<typeof renamePayloadZ>;

/**
 * SetUnit gives a channel that has no unit one for its new samples. The samples that it
 * has keep theirs.
 */
export const setUnitPayloadZ = z.object({ unit: z.string() });

export type SetUnitPayload = z.infer<typeof setUnitPayloadZ>;

/** LabelUnit corrects the text of a unit of the channel. No sample changes. */
export const labelUnitPayloadZ = z.object({ key: unitKeyZ, unit: z.string() });

export type LabelUnitPayload = z.infer<typeof labelUnitPayloadZ>;

/**
 * MirrorUnits gives a copy the units of its origin on another Core, with the same keys.
 * An entry that only the copy has stays.
 */
export const mirrorUnitsPayloadZ = z.object({
  unit: unitKeyZ,
  units: z.record(unitKeyZ, z.string()),
});

export type MirrorUnitsPayload = z.infer<typeof mirrorUnitsPayloadZ>;

/** Action is an edit of a channel, in the form the Core takes. */
export type Action =
  | { type: "create"; create: CreatePayload }
  | { type: "set"; set: patch.Set }
  | { type: "remove"; remove: patch.Remove }
  | { type: "insert"; insert: patch.Insert }
  | { type: "move"; move: patch.Move }
  | { type: "rename"; rename: RenamePayload }
  | { type: "set_unit"; setUnit: SetUnitPayload }
  | { type: "label_unit"; labelUnit: LabelUnitPayload }
  | { type: "mirror_units"; mirrorUnits: MirrorUnitsPayload };

export const actionZ: z.ZodType<Action> = z.discriminatedUnion("type", [
  z.object({ type: z.literal("create"), create: createPayloadZ }),
  z.object({ type: z.literal("set"), set: patch.setZ }),
  z.object({ type: z.literal("remove"), remove: patch.removeZ }),
  z.object({ type: z.literal("insert"), insert: patch.insertZ }),
  z.object({ type: z.literal("move"), move: patch.moveZ }),
  z.object({ type: z.literal("rename"), rename: renamePayloadZ }),
  z.object({ type: z.literal("set_unit"), setUnit: setUnitPayloadZ }),
  z.object({ type: z.literal("label_unit"), labelUnit: labelUnitPayloadZ }),
  z.object({ type: z.literal("mirror_units"), mirrorUnits: mirrorUnitsPayloadZ }),
]);

const build = actions.createBuilder("channel", actionZ);

/** Set replaces the value at a path in the channel. */
export const set: (payload: z.input<typeof patch.setZ>) => Action =
  /* @__PURE__ */ build("set", "set");

export const rename: (payload: z.input<typeof renamePayloadZ>) => Action =
  /* @__PURE__ */ build("rename", "rename");

/**
 * Gives a channel that has no unit one for its new samples, such as psi. To correct a
 * wrong unit, use {@link labelUnit}.
 */
export const setUnit: (payload: z.input<typeof setUnitPayloadZ>) => Action =
  /* @__PURE__ */ build("set_unit", "setUnit");

/** Corrects the text of a unit that the channel has or had. Empty means no unit. */
export const labelUnit: (payload: z.input<typeof labelUnitPayloadZ>) => Action =
  /* @__PURE__ */ build("label_unit", "labelUnit");

/** Gives a copy the units of its origin on another Core. A linked Core sends it. */
export const mirrorUnits: (payload: z.input<typeof mirrorUnitsPayloadZ>) => Action =
  /* @__PURE__ */ build("mirror_units", "mirrorUnits");

export const scopedActionZ = actions.scopedZ(keyZ, actionZ);

export const dispatchReqZ = actions.dispatchReqZ(keyZ, actionZ);

export const dispatchResZ = actions.dispatchResZ(actionZ);
