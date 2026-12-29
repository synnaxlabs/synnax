// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { zod } from "@synnaxlabs/x";
import * as z from "zod";

import { channel } from "@/channel";
import { configZ as baseConfigZ } from "@/link/copy/types.gen";
import { project } from "@/project";

// TODO: The schema of the Core replaces this file.

export const projectPairZ = z.object({
  /** project is the key of the project on this Core. Absent for Global. */
  project: zod.nullToUndefined(project.keyZ),
  /** there is the key of the project on the other Core that gets its channels. */
  there: project.keyZ,
});
/** ProjectPair is the project on the other Core that a person picked for one here. */
export interface ProjectPair extends z.infer<typeof projectPairZ> {}

export const placedConfigZ = baseConfigZ.extend({
  projects: projectPairZ.array().default(() => []),
});
/** PlacedConfig is the config of a copy, with the projects that a person picked. */
export interface PlacedConfig extends z.infer<typeof placedConfigZ> {}

export const plannedProjectZ = z.object({
  /** project is the key of the project on this Core. Absent for Global. */
  project: zod.nullToUndefined(project.keyZ),
  /** there is its key on the other Core. Absent for Global and for a new project. */
  there: zod.nullToUndefined(project.keyZ),
  /** name is the name of the project on the other Core. */
  name: z.string(),
});
/** PlannedProject says where the channels of a project land on the other Core. */
export interface PlannedProject extends z.infer<typeof plannedProjectZ> {}

export const takenPathZ = z.object({
  /** path is the path on the other Core. */
  path: z.string(),
  /** channels are the channels on this Core that would land there. */
  channels: channel.keyZ.array().default(() => []),
  /** reason says why they cannot. */
  reason: z.string(),
});
/** TakenPath is a path on the other Core that a copied channel cannot have. */
export interface TakenPath extends z.infer<typeof takenPathZ> {}

export const planZ = z.object({
  projects: plannedProjectZ.array().default(() => []),
  taken: takenPathZ.array().default(() => []),
});
/** Plan is what the start of a copy would do on the other Core. */
export interface Plan extends z.infer<typeof planZ> {}
