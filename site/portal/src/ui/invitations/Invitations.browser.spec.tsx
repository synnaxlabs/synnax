// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { schema } from "@/server/db";
import { LICENSE, NOW } from "@/server/license/testutil";
import { Invitations } from "@/ui/invitations";

const TEAM = {
  key: LICENSE.organization,
  kind: "team" as const,
  name: "Acme",
  clerkOrgID: "org_acme",
  ownerUserID: null,
  desktopChannels: null,
  bannedAt: null,
  createdAt: NOW,
};

const INVITATION: schema.Invitation = {
  key: LICENSE.key,
  organization: TEAM.key,
  email: "ada@example.com",
  role: "org:member",
  sentAt: NOW,
  expiresAt: new Date("2026-10-01T00:00:00Z"),
};

describe("Invitations", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("should show why the user could not join a team", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      Response.json({ error: "The invitation expired" }, { status: 410 }),
    );
    render(<Invitations.List invitations={[{ invitation: INVITATION, team: TEAM }]} />);
    fireEvent.click(screen.getByRole("button", { name: "Join" }));
    expect((await screen.findByText("The invitation expired")).className).toContain(
      "lyra--status-error",
    );
  });
});
