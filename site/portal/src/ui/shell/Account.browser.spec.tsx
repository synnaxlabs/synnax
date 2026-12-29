// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Shell } from "@/ui/shell";
import { createClerkStores } from "@/ui/testutil";

vi.mock("@clerk/astro/client", () =>
  createClerkStores(
    () => false,
    () => null,
  ),
);

describe("Account", () => {
  afterEach(cleanup);

  it("should open a named menu that holds its items", async () => {
    render(<Shell.Account name="Ada Lovelace" />);
    fireEvent.click(screen.getByRole("button", { name: "Account menu" }));
    const menu = await screen.findByRole("menu", { name: "Account" });
    const items = within(menu).getAllByRole("menuitem");
    expect(items.map((i) => i.textContent)).toEqual([
      "Settings",
      "Cookie settings",
      "Log out",
    ]);
  });
});
