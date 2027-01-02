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

import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { Auth } from "@/ui/auth";

describe("Card", () => {
  afterEach(cleanup);

  it.each([320, 390])("should not scroll sideways on a %i px phone", async (width) => {
    await page.viewport(width, 844);
    render(
      <section className="portal-auth-page">
        <Auth.Card title="Log in" />
      </section>,
    );
    const { scrollWidth, clientWidth } = document.documentElement;
    expect(scrollWidth).toBe(clientWidth);
  });

  it("should hold its title and form in the main landmark", () => {
    render(
      <Auth.Card title="Log in">
        <button type="button">Continue</button>
      </Auth.Card>,
    );
    const main = within(screen.getByRole("main"));
    expect(main.getByRole("heading", { level: 1, name: "Log in" })).not.toBeNull();
    expect(main.getByRole("button", { name: "Continue" })).not.toBeNull();
    expect(main.queryByRole("navigation")).toBeNull();
  });
});
