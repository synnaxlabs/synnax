// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/styles/main.css";
import "@/styles/portal.css";

import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { NOW } from "@/server/license/testutil";
import { NONE } from "@/server/usage";
import { Admin } from "@/ui/admin";

const ACCOUNT = {
  userID: "user_ada",
  name: "Ada Lovelace",
  email: "ada@example.com",
  joinedAt: NOW,
};

describe("Admin.Users", () => {
  beforeEach(async () => {
    await page.viewport(320, 844);
    render(<Admin.Users entries={[{ account: ACCOUNT, usage: NONE }]} now={NOW} />);
  });

  afterEach(cleanup);

  it("should name its search field", () => {
    expect(screen.queryByRole("textbox", { name: "Search users" })).not.toBeNull();
  });

  it("should wrap its filters on a phone", () => {
    const search = screen.getByRole("textbox", { name: "Search users" });
    const filter = screen.getByRole("button", { name: "Today" });
    expect(filter.getBoundingClientRect().top).toBeGreaterThan(
      search.getBoundingClientRect().bottom,
    );
    const { scrollWidth, clientWidth } = document.documentElement;
    expect(scrollWidth).toBe(clientWidth);
  });
});
