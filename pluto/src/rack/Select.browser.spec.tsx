// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { clickInPage, fillInPage } from "@synnaxlabs/lyra/styletest";
import { id } from "@synnaxlabs/x";
import type { FC, PropsWithChildren } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Rack } from "@/rack";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("Rack select", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  it("should name the Driver as a proper noun in the trigger and search", async () => {
    const rck = await client.racks.create({ name: id.create() });
    const c = await render(
      <Rack.SelectSingle value={undefined} onChange={vi.fn()} virtual={false} />,
      { wrapper },
    );
    await clickInPage(c.getByRole("button", { name: "Driver" }));
    const search = page.getByPlaceholder("Search Drivers...");
    await expect.element(search).toBeInTheDocument();
    await fillInPage(search, rck.name);
    await expect.element(page.getByText(rck.name)).toBeInTheDocument();
  });
});
