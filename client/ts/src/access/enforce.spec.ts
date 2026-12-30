// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { access } from "@/access";
import type { auth } from "@/auth";
import type { resource } from "@/resource";

const id = (type: resource.Type, key: string): resource.ID => ({ type, key });

const policy = (
  objects: resource.ID[],
  actions: access.Action[],
  key = uuid.create(),
): access.policy.Policy => ({
  key,
  handle: "test",
  name: "test",
  objects,
  actions,
  internal: false,
  role: uuid.create(),
});

/** Checks a request of user u1 against the policies. */
const allowAsUser = (
  action: access.Action,
  objects: resource.ID | resource.ID[],
  policies: access.policy.Policy[],
): boolean =>
  access.allowRequest({ subject: id("user", "u1"), action, objects }, policies);

describe("allowRequest", () => {
  describe("single object", () => {
    it("should allow when policy has exact match", () => {
      const policies = [policy([id("channel", "1")], ["retrieve"])];
      const allowed = allowAsUser("retrieve", id("channel", "1"), policies);
      expect(allowed).toBe(true);
    });

    it("should allow when policy has type-level match (empty key)", () => {
      const policies = [policy([id("channel", "")], ["retrieve"])];
      const allowed = allowAsUser("retrieve", id("channel", "42"), policies);
      expect(allowed).toBe(true);
    });

    it("should deny when no policy matches", () => {
      const policies = [policy([id("channel", "1")], ["retrieve"])];
      const allowed = allowAsUser("retrieve", id("channel", "2"), policies);
      expect(allowed).toBe(false);
    });

    it("should deny when action not allowed", () => {
      const policies = [policy([id("channel", "1")], ["retrieve"])];
      const allowed = allowAsUser("delete", id("channel", "1"), policies);
      expect(allowed).toBe(false);
    });

    it("should deny when type does not match", () => {
      const policies = [policy([id("channel", "1")], ["retrieve"])];
      const allowed = allowAsUser("retrieve", id("device", "1"), policies);
      expect(allowed).toBe(false);
    });
  });

  describe("multiple objects", () => {
    it("should allow when all objects are covered", () => {
      const policies = [policy([id("channel", "1"), id("channel", "2")], ["retrieve"])];
      const allowed = allowAsUser(
        "retrieve",
        [id("channel", "1"), id("channel", "2")],
        policies,
      );
      expect(allowed).toBe(true);
    });

    it("should deny when some objects are not covered", () => {
      const policies = [policy([id("channel", "1")], ["retrieve"])];
      const allowed = allowAsUser(
        "retrieve",
        [id("channel", "1"), id("channel", "2")],
        policies,
      );
      expect(allowed).toBe(false);
    });

    it("should allow all objects with type-level policy", () => {
      const policies = [policy([id("channel", "")], ["retrieve"])];
      const allowed = allowAsUser(
        "retrieve",
        [id("channel", "1"), id("channel", "2"), id("channel", "99")],
        policies,
      );
      expect(allowed).toBe(true);
    });
  });

  describe("multiple policies", () => {
    it("should allow when different policies cover different objects", () => {
      const policies = [
        policy([id("channel", "1")], ["retrieve"]),
        policy([id("channel", "2")], ["retrieve"]),
      ];
      const allowed = allowAsUser(
        "retrieve",
        [id("channel", "1"), id("channel", "2")],
        policies,
      );
      expect(allowed).toBe(true);
    });

    it("should allow when one policy covers object and another has different action", () => {
      const policies = [
        policy([id("channel", "1")], ["delete"]),
        policy([id("channel", "1")], ["retrieve"]),
      ];
      const allowed = allowAsUser("retrieve", id("channel", "1"), policies);
      expect(allowed).toBe(true);
    });
  });

  describe("own records", () => {
    const subject = id("user", "u1");

    it("should allow the subject to retrieve itself alone", () => {
      expect(
        access.allowRequest({ subject, action: "retrieve", objects: subject }, []),
      ).toBe(true);
      expect(
        access.allowRequest(
          { subject, action: "retrieve", objects: [subject, id("user", "u2")] },
          [],
        ),
      ).toBe(false);
    });

    it("should not allow the subject to update itself", () => {
      expect(
        access.allowRequest({ subject, action: "update", objects: subject }, []),
      ).toBe(false);
    });

    it("should allow the subject to retrieve the policies of its role alone", () => {
      const own = policy([id("channel", "1")], ["update"]);
      const policies = [own];
      expect(
        access.allowRequest(
          { subject, action: "retrieve", objects: access.policy.resourceID(own.key) },
          policies,
        ),
      ).toBe(true);
      expect(
        access.allowRequest(
          {
            subject,
            action: "retrieve",
            objects: access.policy.resourceID(uuid.create()),
          },
          policies,
        ),
      ).toBe(false);
    });
  });

  describe("edge cases", () => {
    it("should deny with empty policies", () => {
      const allowed = allowAsUser("retrieve", id("channel", "1"), []);
      expect(allowed).toBe(false);
    });

    it("should allow with empty objects", () => {
      const policies = [policy([id("channel", "1")], ["retrieve"])];
      const allowed = allowAsUser("retrieve", [], policies);
      expect(allowed).toBe(true);
    });
  });
});

describe("scopeAllows", () => {
  const scope: auth.Scope = {
    name: "Alice",
    permissions: [
      { types: ["range", "user", "role", "policy"], actions: ["retrieve", "update"] },
    ],
  };
  it.each<[string, resource.ID[], access.Action, boolean]>([
    ["a type and an action of a permission", [id("range", "a")], "update", true],
    ["no objects", [], "delete", true],
    ["another action", [id("range", "a")], "delete", false],
    ["another type", [id("channel", "1")], "retrieve", false],
    [
      "one object of another type",
      [id("range", "a"), id("channel", "1")],
      "retrieve",
      false,
    ],
    ["a retrieve of a user", [id("user", "u1")], "retrieve", true],
    ["a change of a user", [id("user", "u1")], "update", false],
    ["a change of a role", [id("role", "r1")], "update", false],
    ["a change of a policy", [id("policy", "p1")], "update", false],
  ])("should decide %s", (_, objects, action, allowed) => {
    expect(access.scopeAllows(scope, { objects, action })).toBe(allowed);
  });
});
