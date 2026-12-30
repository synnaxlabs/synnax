// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, screen, waitFor, within } from "@testing-library/react";

/** Opens the picker of the text field with the label, and returns its dialog. */
export const openPicker = async (label: string): Promise<HTMLElement> => {
  const trigger = await screen.findByRole<HTMLButtonElement>("button", {
    name: new RegExp(`^${label} `),
  });
  await waitFor(() => {
    if (trigger.disabled) throw new Error(`the picker of ${label} is off`);
  });
  fireEvent.click(trigger);
  return await screen.findByRole("dialog");
};

/** Picks the text style with the name in the text field with the label. */
export const pickStyle = async (label: string, name: string): Promise<void> => {
  const dialog = await openPicker(label);
  fireEvent.click(await within(dialog).findByRole("option", { name }));
};
