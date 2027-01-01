// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type logix, type rack, type Synnax, task } from "@synnaxlabs/client";
import { createRunningRack } from "@synnaxlabs/client/testutil";
import { caseconv } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { expect, onTestFinished } from "vitest";

import { answerCommand } from "@/platform/task/testutil";

/** Creates a rack for controllers on the live Core. The Core allows no other. */
export const createRack = async (client: Synnax): Promise<rack.Rack> =>
  await client.racks.create({
    name: uniqueName("logix_rack"),
    integrations: ["logix"],
  });

/** Creates a controller on the live Core, on a new rack unless fields names one. */
export const createController = async (
  client: Synnax,
  fields: Partial<logix.controller.New> = {},
): Promise<logix.controller.Controller> =>
  await client.logix.controllers.create({
    rack: fields.rack ?? (await createRack(client)).key,
    name: uniqueName("controller"),
    address: { host: "127.0.0.1", port: 44818 },
    ...fields,
  });

/** Waits until a tag field is marked, and expects message in its tooltip. */
export const expectTagError = async (
  field: HTMLInputElement,
  message: string,
): Promise<void> => {
  await waitFor(() => expect(field.getAttribute("aria-invalid")).toBe("true"));
  fireEvent.pointerOver(field, { pointerType: "mouse" });
  expect((await screen.findByRole("tooltip")).textContent).toBe(message);
};

/** What the Driver lists for one tag or one member of a structure. */
export interface ListedItem {
  name: string;
  type: string;
  dataType: string;
  dims: number[];
  structure?: number;
}

/** @returns a REAL as the Driver lists it, with the given changes. */
export const createItem = (
  name: string,
  fields: Partial<ListedItem> = {},
): ListedItem => ({ name, type: "REAL", dataType: "float32", dims: [], ...fields });

/** @returns a structure as the Driver lists it, with the number of its layout. */
export const createStructure = (
  name: string,
  structure: number,
  dims: number[] = [],
): ListedItem => ({ name, type: "", dataType: "", dims, structure });

/** What a controller holds: its tags, and the members of each structure by number. */
export interface ListedTags {
  tags: ListedItem[];
  structures?: Record<number, ListedItem[]>;
  truncated?: boolean;
}

/**
 * Creates a controller on a running rack whose scan task lists held for each browse
 * until the test ends. commands holds the arguments of the browses it answered.
 */
export const createBrowsedController = async (
  client: Synnax,
  { tags, structures = {}, truncated = false }: ListedTags,
): Promise<{ controller: logix.controller.Controller; commands: unknown[] }> => {
  const rack = await createRunningRack(client, "logix");
  const scan = await rack.createTask({
    name: uniqueName("logix_scan"),
    type: "logix_scan",
    config: {},
  });
  const controller = await createController(client, { rack: rack.key });
  const commands: unknown[] = [];
  const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  const answer = async (): Promise<void> => {
    // The loop ends when the streamer closes.
    for await (const frame of streamer)
      for (const sample of frame.get(task.COMMAND_CHANNEL_NAME)) {
        const cmd = task.commandZ.parse(caseconv.snakeToCamel(sample));
        if (cmd.task !== scan.key) continue;
        commands.push(cmd.args);
        const structure = cmd.args?.structure;
        const items = typeof structure === "number" ? structures[structure] : tags;
        await answerCommand(client, scan, cmd, { data: { items, truncated } });
      }
  };
  const answered = answer();
  onTestFinished(async () => {
    streamer.close();
    await answered;
  });
  return { controller, commands };
};
