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
import { afterEach, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import type { schema } from "@/server/db";
import { LICENSE, NOW } from "@/server/license/testutil";
import { Overview } from "@/ui/overview";

const ACME: schema.Organization = {
  key: LICENSE.organization,
  kind: "team",
  name: "Acme",
  clerkOrgID: "org_acme",
  ownerUserID: null,
  desktopChannels: null,
  bannedAt: null,
  createdAt: NOW,
};

describe("Overview.Team", () => {
  afterEach(cleanup);

  it("should keep the caret of a license on the line of its label", async () => {
    await page.viewport(1440, 900);
    render(
      <Overview.Team
        organization={ACME}
        licenses={[{ license: LICENSE, seats: 1 }]}
        invitations={[]}
        now={NOW}
      />,
    );
    const label = screen.getByText(LICENSE.label);
    const caret = label.closest("a")?.querySelector(".portal-list__caret");
    if (caret == null) throw new Error("the license has no caret");
    const { top, right } = caret.getBoundingClientRect();
    const text = label.getBoundingClientRect();
    expect(top).toBeLessThan(text.bottom);
    expect(right).toBeGreaterThan(text.right);
  });
});
