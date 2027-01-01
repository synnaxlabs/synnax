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

import { cleanup, render } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { LICENSE, NOW } from "@/server/license/testutil";
import { NONE } from "@/server/usage";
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

const ACCOUNT = {
  userID: "user_ada",
  name: "Ada Lovelace",
  email: "ada@example.com",
  joinedAt: NOW,
};

const ACTIVE = { lastLogin: NOW, lastActive: NOW, days: 3 };

const LISTS: Record<string, [ReactElement, string[]]> = {
  organizations: [
    <Admin.Organizations
      key="organizations"
      teams={[
        {
          organization: ACME,
          members: 3,
          licenses: [{ license: LICENSE, seats: 1 }],
        },
      ]}
      now={NOW}
    />,
    ["Machines", "Next expiry"],
  ],
  "users active today": [
    <Admin.Users
      key="users"
      entries={[{ account: ACCOUNT, usage: ACTIVE }]}
      now={NOW}
    />,
    ["Last Desktop login", "Active days", "Joined"],
  ],
  referrals: [
    <Admin.Referrals
      key="referrals"
      entries={[
        {
          referral: {
            key: "abc",
            recipient: "Ben",
            createdBy: "user_ada",
            createdAt: NOW,
            openedAt: null,
            userID: null,
            claimedAt: null,
            mailedAt: null,
          },
          referrer: "Ada Lovelace",
          account: null,
          usage: { ...NONE, lastActive: NOW },
          stage: "sent",
        },
      ]}
    />,
    ["Last active", "Referred by", "Made"],
  ],
  activity: [
    <Admin.Activity
      key="activity"
      page={{
        entries: [
          {
            event: {
              key: 1,
              at: NOW,
              kind: "issue",
              actor: "user_ada",
              organization: ACME.key,
              license: LICENSE.key,
              activation: null,
              detail: {},
            },
            organization: "Acme",
            license: "Test rig",
            machine: null,
          },
        ],
        next: null,
      }}
      actors={{ user_ada: "Ada Lovelace" }}
      olderHref={null}
      filter={{ category: null, staff: false }}
    />,
    ["Organization", "License"],
  ],
};

const labels = (): (string | null)[] =>
  [...document.querySelectorAll(".portal-list__label")]
    .filter((el) => el.checkVisibility())
    .map((el) => el.textContent);

describe("Admin lists on a phone", () => {
  afterEach(cleanup);

  it.each(Object.entries(LISTS))(
    "should name only the values that need it in the list of %s",
    async (_, [list, names]) => {
      await page.viewport(390, 844);
      render(list);
      expect(labels()).toEqual(names);
    },
  );
});
