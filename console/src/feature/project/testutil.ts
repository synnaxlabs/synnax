// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax } from "@synnaxlabs/client";

import { create, type CreateOptions, exists, KEYS } from "@/feature/project/sample";
import sequence from "@/feature/project/sampleSequence.arc?raw";
import simulator from "@/feature/project/sampleSimulator.arc?raw";

/**
 * Creates the sample project as "Open sample project" does, but with a Driver and a
 * timer that the palette has no way to choose.
 */
export const createSample = async (
  client: Synnax,
  options: CreateOptions,
): Promise<void> => await create(client, { simulator, sequence }, options);

/** Returns whether the sample project exists. */
export const sampleExists = exists;

/** Deletes the sample project and everything in it. */
export const deleteSample = async (client: Synnax): Promise<void> => {
  await client.arcs.delete([KEYS.simulator, KEYS.sequence]);
  await client.panels.delete(KEYS.panel);
  await client.schematics.delete(KEYS.schematic);
  await client.linePlots.delete(KEYS.linePlot);
  await client.projects.delete(KEYS.project);
};
