// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scale, type Synnax, type task } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { expect } from "vitest";
import * as z from "zod";

import { findOption } from "@/platform/picker/testutil";
import type { Task } from "@/platform/task";

/** Creates a scale with a unique name that turns 0 to 10 V into 0 to 500 psi. */
export const createScale = async (
  client: Synnax,
  overrides: Partial<scale.New> = {},
): Promise<scale.Scale> =>
  await client.scales.create({
    name: uniqueName("scale"),
    rawUnit: "V",
    scaledUnit: "psi",
    curve: {
      type: "map",
      raw: { lower: 0, upper: 10 },
      scaled: { lower: 0, upper: 500 },
    },
    ...overrides,
  });

/** Opens the scale picker of a scaling section, whose name ends with the pick. */
export const openScalePicker = async (): Promise<void> => {
  fireEvent.click(await screen.findByRole("button", { name: /^Library scale/ }));
};

/** Picks a scale by its name in the picker of a scaling section. */
export const pickScale = async (name: string): Promise<void> => {
  await openScalePicker();
  fireEvent.click(await findOption("scale", name));
};

/** Picks No scale in the picker of a scaling section. */
export const pickNoScale = async (): Promise<void> => {
  await openScalePicker();
  fireEvent.click(await screen.findByRole("option", { name: "No scale" }));
};

/** Creates a scale from the picker of a scaling section, and waits for its fields. */
export const clickNewScale = async (): Promise<void> => {
  await openScalePicker();
  fireEvent.click(await screen.findByRole("option", { name: "Create scale" }));
  await screen.findByLabelText("Scaled unit");
};

/** Turns on the raw readings of the input whose scaling section is open. */
export const saveRawReading = async (): Promise<void> => {
  const name = "Save raw reading";
  fireEvent.click(await screen.findByRole("checkbox", { name }));
  await waitFor(() => screen.getByRole("checkbox", { name, checked: true }));
};

/** Expects a deployed input to save its readings to a channel beside its values. */
export const expectRawChannel = async (
  client: Synnax,
  { channel = 0, raw }: Task.ReadBinding,
): Promise<void> => {
  if (raw == null) throw new Error("the input saves no raw readings");
  const main = await client.channels.retrieve(channel);
  const saved = await client.channels.retrieve(raw.channel);
  expect(saved.handle).toBe(`${main.handle.replace(/_scaled$/, "")}_raw`);
  expect(saved.group).toBe(main.group);
};

const scaledConfigZ = z.object({
  channels: z.tuple([z.object({ scale: scale.keyZ })]),
});

/** Waits for the Core to hold a scale for the one input of a task. */
export const awaitScaleOf = async (
  client: Synnax,
  key: task.Key,
): Promise<scale.Scale> => {
  const { channels } = await waitFor(async () =>
    scaledConfigZ.parse((await client.tasks.retrieve({ key })).config),
  );
  return await client.scales.retrieve(channels[0].scale);
};
