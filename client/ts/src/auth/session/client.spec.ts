// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import {
  createEmptyRole,
  createTestAuthClient,
  createTestClient,
  createTestUser,
} from "@/testutil";
import { user } from "@/user";

describe("session", () => {
  describe("retrieve", () => {
    it("should list the caller's own session by default", async () => {
      const client = createTestClient();
      const sessions = await client.auth.sessions.retrieve();
      expect(sessions.map((s) => s.key)).toContain(client.auth.session?.key);
    });

    it("should say when and from where the session opened", async () => {
      const before = TimeStamp.now().sub(TimeSpan.minutes(1));
      const client = createTestClient({ clientName: "Test bench" });
      const sessions = await client.auth.sessions.retrieve();
      const own = sessions.find((s) => s.key === client.auth.session?.key);
      expect(own?.origin?.client).toEqual("Test bench");
      // the exact address depends on the network between the client and the Core
      expect(own?.origin?.address).toMatch(/^[\da-f.:]+$/);
      expect(own?.origin?.created.after(before)).toBe(true);
    });

    it("should list the sessions of another subject", async () => {
      const owner = createTestClient();
      const { key: role } = await createEmptyRole(owner);
      const { user: u, username, password } = await createTestUser(owner, { role });
      const other = createTestAuthClient({ credentials: { username, password } });
      await other.sessions.retrieve();
      const sessions = await owner.auth.sessions.retrieve([user.resourceID(u.key)]);
      expect(sessions.map((s) => s.key)).toContain(other.session?.key);
    });
  });

  describe("delete", () => {
    it("should end a session, so the next request logs in again", async () => {
      const client = createTestClient();
      await client.auth.sessions.retrieve();
      const key = client.auth.session?.key;
      if (key == null) throw new Error("no session");
      await client.auth.sessions.delete(key);
      await client.auth.sessions.retrieve();
      expect(client.auth.session?.key).not.toEqual(key);
    });
  });
});
