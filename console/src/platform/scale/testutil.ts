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
import * as z from "zod";

import { findOption } from "@/platform/picker/testutil";

/** Creates a scale with a unique name that turns 0 to 10 V into 0 to 500 psi. */
export const createScale = async (
  client: Synnax,
  overrides: Partial<scale.New> = {},
): Promise<scale.Scale> =>
  await client.scales.create({
    name: uniqueName("scale"),
    inputUnit: "V",
    outputUnit: "psi",
    curve: {
      type: "map",
      preScaled: { lower: 0, upper: 10 },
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
  fireEvent.click(await screen.findByRole("option", { name: "New scale" }));
  await screen.findByLabelText("Unit of the value");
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
