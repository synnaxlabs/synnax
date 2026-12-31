// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@synnaxlabs/site-common/drawer.css";

import { treatment } from "@synnaxlabs/lyra/styletest";
import footer from "@synnaxlabs/site-common/Footer.astro?raw";
import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import { AstroStyle } from "@/testutil/AstroStyle";

describe("menu and footer labels", () => {
  it("should show a section label of the mobile menu in the text font", async () => {
    const { getByText } = await render(
      <span className="mobile-drawer-section-label">Reference</span>,
    );
    expect(treatment(getByText("Reference").element())).toBe("prose");
  });

  it("should show a column heading of the footer in the text font", async () => {
    const { getByText } = await render(
      <footer>
        <AstroStyle source={footer} />
        <p className="footer-column-header">Resources</p>
      </footer>,
    );
    expect(treatment(getByText("Resources").element())).toBe("prose");
  });
});
