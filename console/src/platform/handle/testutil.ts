// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, screen } from "@testing-library/react";

import { findLastButton } from "@/platform/modals/testutil";
import { openTreeRowContextMenu } from "@/platform/tree/testutil";

/** Finds the field of the open prompt that changes a handle. */
export const findHandleField = async (): Promise<HTMLInputElement> =>
  await screen.findByPlaceholderText<HTMLInputElement>("Handle");

/** Opens the menu of the tree row that shows name, and saves handle in its prompt. */
export const changeRowHandle = async (name: string, handle: string): Promise<void> => {
  await openTreeRowContextMenu(name);
  fireEvent.click(await screen.findByText("Change handle"));
  fireEvent.change(await findHandleField(), { target: { value: handle } });
  fireEvent.click(findLastButton("Save"));
};
