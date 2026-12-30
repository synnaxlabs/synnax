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

import { Button } from "@synnaxlabs/lyra/button";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { Fact, Facts } from "@/ui/Facts";
import { Empty, Page, Section } from "@/ui/Page";

const headings = (): string[] =>
  screen.getAllByRole("heading").map((h) => `${h.tagName} ${h.textContent}`);

describe("Page", () => {
  afterEach(cleanup);

  it("should head the page with one h1 and each section with an h2", () => {
    render(
      <Page title="Acme">
        <Facts>
          <Fact label="Machines" value="2 of 4" />
        </Facts>
        <Section title="Licenses">
          <Empty message="No licenses yet" />
        </Section>
      </Page>,
    );
    expect(headings()).toEqual(["H1 Acme", "H2 Licenses"]);
  });

  it("should replace its body with the error of a failed load", () => {
    render(
      <Page title="License" error="No such license">
        Machines
      </Page>,
    );
    expect(screen.getByText("No such license").className).toContain(
      "lyra--status-error",
    );
    expect(screen.queryByText("Machines")).toBeNull();
  });

  it("should wrap its actions on a phone instead of scrolling sideways", async () => {
    await page.viewport(390, 844);
    render(
      <Page
        title="Test rig"
        actions={["Rename", "Edit", "Floating license key", "Revoke", "Delete"].map(
          (action) => (
            <Button.Button key={action}>{action}</Button.Button>
          ),
        )}
      />,
    );
    const { scrollWidth, clientWidth } = document.documentElement;
    expect(scrollWidth).toBe(clientWidth);
  });
});
