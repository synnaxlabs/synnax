// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { act, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { User } from "@/feature/user";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

describe("User.ProfileSettings", () => {
  it("should offer no Log out for the embedded Core", async () => {
    const { wrapper } = await createConsoleWrapper({ client });
    await act(async () => {
      render(<User.ProfileSettings />, { wrapper });
    });
    expect(await screen.findByText("Name")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Log out" })).toBeNull();
  });
});
