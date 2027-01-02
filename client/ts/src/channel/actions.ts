// Copyright 2027 Synnax Labs, Inc.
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
import { handleZ, keyZ, payloadZ, unitKeyZ } from "@/channel/types.gen";
import { group } from "@/group";
import { project } from "@/project";

/** The channel as the Core stores it, which a create action carries. */
export const storedZ = z.object({
  key: keyZ,
  handle: handleZ,
  name: z.string().default(""),
  dataType: z.string(),
  virtual: z.boolean(),
  description: z.string().default(""),
  project: zod.nullToUndefined(project.keyZ),
  group: zod.nullToUndefined(group.keyZ),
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

/** Rename changes the name of the channel. A handle that the old name gives follows. */
export const renamePayloadZ = z.object({ name: payloadZ.shape.name });

export type RenamePayload = z.infer<typeof renamePayloadZ>;

/**
 * SetUnit gives the new samples of a channel a unit, or none for empty text. The
 * samples that it has keep theirs. To correct a wrong unit, use LabelUnit.
 */
export const setUnitPayloadZ = z.object({ unit: z.string() });

export type SetUnitPayload = z.infer<typeof setUnitPayloadZ>;

/** LabelUnit corrects the text of a unit of the channel. No sample changes. */
export const labelUnitPayloadZ = z.object({ key: unitKeyZ, unit: z.string() });

export type LabelUnitPayload = z.infer<typeof labelUnitPayloadZ>;

/** Action is an edit of a channel, in the form the Core takes. */
export type Action =
  | { type: "create"; create: CreatePayload }
  | { type: "set"; set: patch.Set }
  | { type: "remove"; remove: patch.Remove }
  | { type: "insert"; insert: patch.Insert }
  | { type: "move"; move: patch.Move }
  | { type: "rename"; rename: RenamePayload }
  | { type: "set_unit"; setUnit: SetUnitPayload }
  | { type: "label_unit"; labelUnit: LabelUnitPayload };

export const actionZ: z.ZodType<Action> = z.discriminatedUnion("type", [
  z.object({ type: z.literal("create"), create: createPayloadZ }),
  z.object({ type: z.literal("set"), set: patch.setZ }),
  z.object({ type: z.literal("remove"), remove: patch.removeZ }),
  z.object({ type: z.literal("insert"), insert: patch.insertZ }),
  z.object({ type: z.literal("move"), move: patch.moveZ }),
  z.object({ type: z.literal("rename"), rename: renamePayloadZ }),
  z.object({ type: z.literal("set_unit"), setUnit: setUnitPayloadZ }),
  z.object({ type: z.literal("label_unit"), labelUnit: labelUnitPayloadZ }),
]);

const build = actions.createBuilder("channel", actionZ);

/** Set replaces the value at a path in the channel. */
export const set: (payload: z.input<typeof patch.setZ>) => Action =
  /* @__PURE__ */ build("set", "set");

export const rename: (payload: z.input<typeof renamePayloadZ>) => Action =
  /* @__PURE__ */ build("rename", "rename");

/**
 * Changes the unit of the new samples of a channel, such as to psi. The samples that it
 * has keep theirs. To correct a wrong unit, use {@link labelUnit}.
 *
 * The Core picks the entry of the unit. Until it answers, the cached channel shows the
 * new `unit` beside its old `unitKey` and `units`.
 */
export const setUnit: (payload: z.input<typeof setUnitPayloadZ>) => Action =
  /* @__PURE__ */ build("set_unit", "setUnit");

/** Corrects the text of a unit that the channel has or had. Empty means no unit. */
export const labelUnit: (payload: z.input<typeof labelUnitPayloadZ>) => Action =
  /* @__PURE__ */ build("label_unit", "labelUnit");

export const scopedActionZ = actions.scopedZ(keyZ, actionZ);

export const dispatchReqZ = actions.dispatchReqZ(keyZ, actionZ);

export const dispatchResZ = actions.dispatchResZ(actionZ);
