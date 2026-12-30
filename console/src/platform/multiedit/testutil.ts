// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { assertDefined } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect } from "vitest";

import { getInputItem } from "@/testutil";

/** @returns the hex boxes of the color controls labeled with the given text. */
const getHexInputs = (label: string): HTMLInputElement[] =>
  screen
    .getAllByLabelText(label)
    .filter((el): el is HTMLInputElement => el instanceof HTMLInputElement);

/** @returns the hex box of the first color control labeled with the given text. */
export const getHexInput = (label: string): HTMLInputElement => {
  const [input] = getHexInputs(label);
  assertDefined(input);
  return input;
};

/** @returns the color swatches in the form item labeled with the given text. */
export const getSwatches = (label: string): HTMLElement[] =>
  Array.from(getInputItem(label).querySelectorAll<HTMLElement>(".lyra-color-swatch"));

/** Opens the text style picker that shows the given value, and returns its dialog. */
export const openTextStyle = async (shown: string): Promise<HTMLElement> => {
  const trigger = await screen.findByRole("button", { name: `Style ${shown}` });
  await waitFor(() => expect(trigger).toBeEnabled());
  fireEvent.click(trigger);
  return await screen.findByRole("dialog");
};

/** Picks the text style with the name in the picker that shows the given value. */
export const pickTextStyle = async (shown: string, name: string): Promise<void> => {
  const dialog = await openTextStyle(shown);
  fireEvent.click(await within(dialog).findByRole("option", { name }));
};
