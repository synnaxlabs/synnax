// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { findButton, renderModalOpener } from "@/platform/modals/testutil";
import { Task } from "@/platform/task";

describe("useConfirmDeploy", () => {
  const client = createTestClient();

  // The Core refuses the check of a task that it does not store.
  it.each([
    { button: "Deploy", deploys: true },
    { button: "Cancel", deploys: false },
  ])(
    "should ask when the check fails, and take $button",
    async ({ button, deploys }) => {
      const { result } = await renderModalOpener(
        Task.useConfirmDeploy,
        [client, [uuid.create()]],
        { client },
      );
      expect(await screen.findByText("Deploy without a check?")).toBeTruthy();
      fireEvent.click(findButton(button));
      await expect(result()).resolves.toBe(deploys);
    },
  );
});
