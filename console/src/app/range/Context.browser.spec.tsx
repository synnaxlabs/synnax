// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Range } from "@/app/range";
import { createSiftEnvironment } from "@/feature/sift/testutil";
import { Range as PlatformRange } from "@/platform/range";
import { createTestRange } from "@/platform/range/testutil";
import { renderResourceMenu } from "@/platform/tree/testutil";

const client = createTestClient();

const renderMenu = async (...ranges: ranger.Range[]): Promise<void> => {
  await createSiftEnvironment(client);
  await renderResourceMenu(
    <Range.Context>
      <PlatformRange.ContextMenu keys={ranges.map(({ key }) => key)} />
    </Range.Context>,
    { client },
  );
  await screen.findByText("Labels");
};

describe("app range context", () => {
  it("should upload a range to Sift from its menu", async () => {
    const range = await createTestRange(client);
    await renderMenu(range);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Upload to Sift" }));
    expect(await screen.findByText(`Upload ${range.name} to Sift`)).toBeTruthy();
  });

  it("should offer no upload for several ranges", async () => {
    await renderMenu(await createTestRange(client), await createTestRange(client));
    await screen.findByRole("menuitem", { name: "Compare" });
    expect(screen.queryByText("Upload to Sift")).toBeNull();
  });
});
