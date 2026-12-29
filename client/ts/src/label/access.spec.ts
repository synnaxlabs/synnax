// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { AccessDeniedError, NotFoundError } from "@/index";
import { label } from "@/label";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";

const client = createTestClient();

describe("label", () => {
  describe("access control", () => {
    it("should deny access when no retrieve policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [],
        actions: [],
      });
      const randomLabel = await client.labels.create({
        name: `test ${id.create()}`,
        color: { type: "fixed", value: "#E774D0" },
      });
      await expect(userClient.labels.retrieve(randomLabel.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should allow the caller to retrieve labels with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [label.resourceID("")],
        actions: ["retrieve"],
      });
      const randomLabel = await client.labels.create({
        name: `test ${id.create()}`,
        color: { type: "fixed", value: "#E774D0" },
      });
      const retrieved = await userClient.labels.retrieve(randomLabel.key);
      expect(retrieved.key).toBe(randomLabel.key);
      expect(retrieved.name).toBe(randomLabel.name);
      expect(retrieved.color).toEqual(randomLabel.color);
    });

    it("should allow the caller to create labels with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [label.resourceID("")],
        actions: ["create"],
      });
      await userClient.labels.create({
        name: `test ${id.create()}`,
        color: { type: "fixed", value: "#E774D0" },
      });
    });

    it("should deny access when no create policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [label.resourceID("")],
        actions: [],
      });
      await expect(
        userClient.labels.create({
          name: `test ${id.create()}`,
          color: { type: "fixed", value: "#E774D0" },
        }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should allow the caller to delete labels with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [label.resourceID("")],
        actions: ["delete", "retrieve"],
      });
      const randomLabel = await client.labels.create({
        name: `test ${id.create()}`,
        color: { type: "fixed", value: "#E774D0" },
      });
      await userClient.labels.delete(randomLabel.key);
      await expect(userClient.labels.retrieve(randomLabel.key)).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should deny access when no delete policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [label.resourceID("")],
        actions: [],
      });
      const randomLabel = await client.labels.create({
        name: `test ${id.create()}`,
        color: { type: "fixed", value: "#E774D0" },
      });
      await expect(userClient.labels.delete(randomLabel.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });
  });
});
