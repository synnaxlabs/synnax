// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { LICENSE, NOW } from "@/server/license/testutil";
import { Admin } from "@/ui/admin";

const ACME = {
  key: LICENSE.organization,
  kind: "team" as const,
  name: "Acme",
  clerkOrgID: "org_acme",
  ownerUserID: null,
  desktopChannels: null,
  bannedAt: null,
  createdAt: NOW,
};

describe("Admin.Organizations", () => {
  afterEach(cleanup);

  it("should name its search field", () => {
    render(
      <Admin.Organizations
        teams={[{ organization: ACME, members: 1, licenses: [] }]}
        now={NOW}
      />,
    );
    expect(
      screen.queryByRole("textbox", { name: "Search organizations" }),
    ).not.toBeNull();
  });
});
