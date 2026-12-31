// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { preloadOverview, renderOverview } from "@/feature/range/overview/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { openSubmenu } from "@/testutil";

const client = createTestClient();

await preloadOverview();

describe("range/overview", () => {
  it("should offer no copy link in the more menu when links are disabled", async () => {
    const rng = await createTestRange(client);
    await renderOverview(rng.key);
    fireEvent.click(await screen.findByRole("button", { name: "More" }));
    const copy = within(await openSubmenu("Copy"));
    expect(copy.getByText("Name")).toBeTruthy();
    expect(copy.queryByText("Link")).toBeNull();
  });
});
