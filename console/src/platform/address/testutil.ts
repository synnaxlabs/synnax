// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, screen } from "@testing-library/react";
import { expect } from "vitest";

/**
 * Expects a port input to show its whole value and to be narrower than a number field
 * elsewhere, which is 24rem wide.
 */
export const expectNarrowPort = (input: HTMLInputElement): void => {
  const field = input.closest<HTMLElement>(".lyra-input");
  const width = field?.getBoundingClientRect().width ?? 0;
  const rem = parseFloat(getComputedStyle(document.documentElement).fontSize);
  expect(input.scrollWidth).toBeLessThanOrEqual(input.clientWidth);
  expect(width).toBeGreaterThan(0);
  expect(width).toBeLessThan(18 * rem);
};

/**
 * Pastes text into the host input.
 * @param label - The label of the input. "Host" by default.
 * @returns whether the input takes the text as it is, and no field splits it.
 */
export const pasteHost = (text: string, label: RegExp = /^Host/): boolean => {
  // jsdom has no ClipboardEvent, and a browser builds one only from a DataTransfer.
  const event = new Event("paste", { bubbles: true, cancelable: true });
  const clipboardData = { getData: () => text };
  return fireEvent(
    screen.getByLabelText(label),
    Object.assign(event, { clipboardData }),
  );
};
