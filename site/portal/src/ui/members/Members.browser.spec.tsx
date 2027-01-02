// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { schema } from "@/server/db";
import { ADMIN_ROLE, MEMBER_ROLE } from "@/server/directory";
import { LICENSE, NOW } from "@/server/license/testutil";
import { Members } from "@/ui/members";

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

const ADA = {
  userID: "user_ada",
  name: "Ada",
  email: "ada@example.com",
  role: ADMIN_ROLE,
};
const BEN = {
  userID: "user_ben",
  name: "Ben",
  email: "ben@example.com",
  role: MEMBER_ROLE,
};

const INVITATION: schema.Invitation = {
  key: LICENSE.key,
  organization: ACME.key,
  email: "cal@example.com",
  role: MEMBER_ROLE,
  sentAt: new Date("2026-08-01T00:00:00Z"),
  expiresAt: new Date("2026-09-01T00:00:00Z"),
};

const OPEN: schema.Invitation = {
  ...INVITATION,
  key: "5d0f3f0e-3c52-4a53-9d3b-0a4d1c7f2b11",
  email: "dee@example.com",
  expiresAt: new Date("2026-10-01T12:00:00Z"),
};

// Holds a button that asks for a long press. Only the timer of the press is fake.
const hold = (button: HTMLElement): void => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  fireEvent.mouseDown(button);
  act(() => {
    vi.advanceTimersByTime(1000);
  });
  vi.useRealTimers();
};

describe("Members", () => {
  beforeEach(() => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      Response.json({ error: "Clerk is down" }, { status: 502 }),
    );
    render(
      <Members.Members
        organization={ACME}
        roster={[ADA, BEN]}
        invitations={[INVITATION, OPEN]}
        userID={ADA.userID}
        now={NOW}
      />,
    );
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("should mark only an expired invitation as an error", () => {
    expect(screen.getByText("Expired").className).toContain("lyra--status-error");
    expect(screen.getByText("2026-10-01").className).not.toContain(
      "lyra--status-error",
    );
  });

  it("should show why an invitation could not be sent again", async () => {
    const [resend] = screen.getAllByRole("button", { name: "Resend invitation" });
    fireEvent.click(resend);
    expect((await screen.findByText("Clerk is down")).className).toContain(
      "lyra--status-error",
    );
  });

  it("should show why a role could not be changed", async () => {
    fireEvent.click(screen.getByRole("button", { name: /Member$/ }));
    fireEvent.click(await screen.findByRole("option", { name: "Admin" }));
    expect((await screen.findByText("Clerk is down")).className).toContain(
      "lyra--status-error",
    );
  });

  it("should announce the failure of the newest action", async () => {
    fireEvent.click(screen.getAllByRole("button", { name: "Resend invitation" })[0]);
    await screen.findByText("Clerk is down");
    vi.mocked(globalThis.fetch).mockImplementation(async () =>
      Response.json({ error: "The invitation is gone" }, { status: 404 }),
    );
    hold(screen.getAllByRole("button", { name: "Revoke invitation" })[0]);
    await waitFor(() =>
      expect(screen.getByRole("alert").textContent).toBe("The invitation is gone"),
    );
  });
});
