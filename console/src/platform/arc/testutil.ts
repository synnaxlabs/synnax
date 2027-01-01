// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  arc,
  channel,
  rack,
  type resource,
  type Synnax,
  type task,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { expect } from "vitest";

export const client = createTestClient();

/** Resolves the root Arcs folder, which no other folder holds. */
export const retrieveRootFolderID = async (client: Synnax): Promise<resource.ID> =>
  arc.folder.resourceID((await client.arcs.folders.retrieveRoot()).key);

/** Creates an empty text Arc with a unique name. */
export const createArc = async (c: Synnax = client): Promise<arc.Arc> =>
  await c.arcs.create({
    name: uniqueName("arc"),
    type: "automation",
    source: { mode: "text" },
  });

/** Creates an Arc and binds it to a new rack, which gives the Arc a task. */
export const createBoundArc = async (
  c: Synnax = client,
): Promise<{ arc: arc.Arc; task: task.Task }> => {
  const rck = await c.racks.create({
    name: uniqueName("rack"),
    integrations: [rack.integrationZ.enum.arc],
  });
  const a = await createArc(c);
  const tsk = await c.arcs.updateTask(a.key, { rack: rck.key });
  if (tsk == null) throw new Error("expected a deployment task");
  return { arc: a, task: tsk };
};

/**
 * Creates a bound automation that compares a channel with 50psi, then gives the channel
 * its first unit. So the automation ignores the unit.
 */
export const createArcBeforeUnits = async (
  unit = "bar",
): Promise<{ arc: arc.Arc; task: task.Task }> => {
  const [input, output] = await client.channels.create([
    { name: uniqueName("pressure"), dataType: "float32", virtual: true },
    { name: uniqueName("high"), dataType: "boolean", virtual: true },
  ]);
  const created = await client.arcs.create({
    name: uniqueName("arc"),
    type: "automation",
    source: {
      mode: "text",
      text: { raw: `${input.handle} > 50psi -> ${output.handle}` },
    },
  });
  const rck = await client.racks.create({
    name: uniqueName("rack"),
    integrations: [rack.integrationZ.enum.arc],
  });
  const tsk = await client.arcs.updateTask(created.key, { rack: rck.key });
  if (tsk == null) throw new Error("expected a deployment task");
  await client.channels.dispatch(
    input.key,
    channel.labelUnit({ key: channel.UNLABELED_UNIT, unit }),
  );
  return { arc: created, task: tsk };
};

/**
 * Creates an automation that copies an int16 channel to another one, so it does not
 * compile once its input holds decimals.
 */
export const createIntegerCopier = async (): Promise<{
  arc: arc.Arc;
  input: channel.Channel;
}> => {
  const [input, output] = await client.channels.create([
    { name: uniqueName("count"), dataType: "int16", virtual: true },
    { name: uniqueName("copy"), dataType: "int16", virtual: true },
  ]);
  const created = await client.arcs.create({
    name: uniqueName("copier"),
    type: "automation",
    source: { mode: "text", text: { raw: `${input.handle} -> ${output.handle}` } },
  });
  // The Core stores the channels of an automation a moment after the create.
  await expect
    .poll(async () => (await client.arcs.retrieve(created.key)).reads)
    .toEqual([input.key]);
  return { arc: created, input };
};
