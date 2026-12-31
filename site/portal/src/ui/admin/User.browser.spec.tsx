// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import {
  afterAll,
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  type Mock,
  vi,
} from "vitest";

import type { schema } from "@/server/db";
import { NOW } from "@/server/license/testutil";
import { NONE } from "@/server/usage";
import { Admin } from "@/ui/admin";

const ACCOUNT = {
  userID: "user_ada",
  name: "Ada Lovelace",
  email: "ada@example.com",
  joinedAt: NOW,
};

const personalOf = (
  desktopChannels: number | null,
  bannedAt: Date | null = null,
): schema.Organization => ({
  key: uuid.create(),
  kind: "personal",
  name: "Ada Lovelace",
  clerkOrgID: null,
  ownerUserID: ACCOUNT.userID,
  desktopChannels,
  bannedAt,
  createdAt: NOW,
});

describe("Admin.User", () => {
  let fetchMock: Mock;

  beforeEach(() => {
    fetchMock = vi.fn(async () => new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);
  });

  afterEach(() => {
    cleanup();
  });

  afterAll(() => {
    vi.unstubAllGlobals();
  });

  const renderUser = (personal: schema.Organization | null): void => {
    render(
      <Admin.User
        account={ACCOUNT}
        usage={NONE}
        personal={personal}
        machines={[]}
        teams={[]}
        activity={null}
        now={NOW}
        reload={vi.fn()}
      />,
    );
  };

  const posted = (): unknown => {
    const [path, init] = fetchMock.mock.calls[0] as [string, { body: string }];
    expect(path).toBe(`/api/users/${ACCOUNT.userID}/channels`);
    return JSON.parse(init.body);
  };

  const enter = (current: string, next: string): void => {
    const input = screen.getByDisplayValue(current);
    fireEvent.change(input, { target: { value: next } });
    fireEvent.blur(input);
  };

  const choose = (current: string, next: string): void => {
    fireEvent.click(screen.getByText(current));
    fireEvent.click(screen.getByText(next));
  };

  describe("Desktop channels", () => {
    it("should show the default cap of a user with none set", () => {
      renderUser(personalOf(null));
      expect(screen.queryByText("55 (default)")).not.toBeNull();
    });

    it("should show the cap set for a user", () => {
      renderUser(personalOf(0));
      expect(screen.queryByText("Unlimited")).not.toBeNull();
    });

    it("should offer no change before the user's first visit", () => {
      renderUser(null);
      expect(screen.queryByText("55 (default)")).not.toBeNull();
      expect(screen.queryByText("Desktop channels", { selector: "button" })).toBeNull();
    });

    it("should post a cap that staff enter", async () => {
      renderUser(personalOf(null));
      fireEvent.click(screen.getByRole("button", { name: /Desktop channels/ }));
      choose("Default (55)", "Limited");
      enter("55", "200");
      fireEvent.click(screen.getByText("Save"));
      await waitFor(() => expect(fetchMock).toHaveBeenCalled());
      expect(posted()).toEqual({ channels: "200" });
    });

    it("should post an empty cap for the default", async () => {
      renderUser(personalOf(200));
      fireEvent.click(screen.getByRole("button", { name: /Desktop channels/ }));
      choose("Limited", "Default (55)");
      fireEvent.click(screen.getByText("Save"));
      await waitFor(() => expect(fetchMock).toHaveBeenCalled());
      expect(posted()).toEqual({ channels: "" });
    });

    it("should post a cap of 0 for unlimited channels", async () => {
      renderUser(personalOf(null));
      fireEvent.click(screen.getByRole("button", { name: /Desktop channels/ }));
      choose("Default (55)", "Unlimited");
      fireEvent.click(screen.getByText("Save"));
      await waitFor(() => expect(fetchMock).toHaveBeenCalled());
      expect(posted()).toEqual({ channels: "0" });
    });

    it("should refuse a limited cap below 1", async () => {
      renderUser(personalOf(200));
      fireEvent.click(screen.getByRole("button", { name: /Desktop channels/ }));
      enter("200", "0");
      fireEvent.click(screen.getByText("Save"));
      expect(
        await screen.findByText("Use a whole number of at least 1"),
      ).not.toBeNull();
      expect(fetchMock).not.toHaveBeenCalled();
    });
  });

  describe("ban", () => {
    const BANNED = /^Banned$/;

    it("should offer a ban for a user who is not banned", () => {
      renderUser(personalOf(null));
      expect(screen.queryByRole("button", { name: /^Ban$/ })).not.toBeNull();
      expect(screen.queryByText(BANNED)).toBeNull();
      expect(screen.queryByRole("button", { name: /Unban/ })).toBeNull();
    });

    it("should offer no ban before the user's first visit", () => {
      renderUser(null);
      expect(screen.queryByRole("button", { name: /^Ban$/ })).toBeNull();
    });

    it("should ask before it bans the user", async () => {
      renderUser(personalOf(null));
      fireEvent.click(screen.getByRole("button", { name: /^Ban$/ }));
      expect(await screen.findByText('Ban "Ada Lovelace"?')).not.toBeNull();
      expect(fetchMock).not.toHaveBeenCalled();
    });

    it("should show a banned user as banned and offer to lift the ban", () => {
      renderUser(personalOf(null, NOW));
      expect(screen.queryByText(BANNED)).not.toBeNull();
      expect(screen.queryByRole("button", { name: /^Ban$/ })).toBeNull();
    });

    it("should post the unban", async () => {
      renderUser(personalOf(null, NOW));
      fireEvent.click(screen.getByRole("button", { name: /Unban/ }));
      await waitFor(() => expect(fetchMock).toHaveBeenCalled());
      expect(fetchMock.mock.calls[0][0]).toBe(`/api/users/${ACCOUNT.userID}/unban`);
    });

    it("should show why the ban could not be lifted", async () => {
      fetchMock.mockResolvedValue(
        Response.json({ error: "Clerk is down" }, { status: 502 }),
      );
      renderUser(personalOf(null, NOW));
      fireEvent.click(screen.getByRole("button", { name: /Unban/ }));
      expect((await screen.findByText("Clerk is down")).className).toContain(
        "lyra--status-error",
      );
    });
  });
});
