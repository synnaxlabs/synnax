// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";
import { id } from "@synnaxlabs/x";

import { AccessDeniedError, NotFoundError } from "@/index";
import { project } from "@/project";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";
import { video } from "@/video";

const client = createTestClient();

const createVideo = async () => {
  const proj = await client.projects.create({ name: `test ${id.create()}` });
  return await client.videos.create({ project: proj.key, name: "test" });
};

describe("video", () => {
  describe("access control", () => {
    it("should deny access when no retrieve policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [],
        actions: [],
      });
      const randomVideo = await createVideo();
      await expect(userClient.videos.retrieve(randomVideo.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should allow the caller to retrieve video views with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [video.resourceID("")],
        actions: ["retrieve"],
      });
      const randomVideo = await createVideo();
      const retrieved = await userClient.videos.retrieve(randomVideo.key);
      expect(retrieved.key).toBe(randomVideo.key);
      expect(retrieved.name).toBe(randomVideo.name);
    });

    it("should allow the caller to create video views with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [video.resourceID(""), project.TYPE_RESOURCE_ID],
        actions: ["create", "update"],
      });
      const proj = await client.projects.create({ name: `test ${id.create()}` });
      await userClient.videos.create({ project: proj.key, name: "test" });
    });

    it("should deny creating a video view in a project the caller cannot update", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [video.resourceID("")],
        actions: ["create"],
      });
      const proj = await client.projects.create({ name: `test ${id.create()}` });
      await expect(
        userClient.videos.create({ project: proj.key, name: "test" }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should deny access when no create policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [video.resourceID("")],
        actions: [],
      });
      const proj = await client.projects.create({ name: `test ${id.create()}` });
      await expect(
        userClient.videos.create({ project: proj.key, name: "test" }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should allow the caller to delete video views with the correct policy", async () => {
      const randomVideo = await createVideo();
      const userClient = await createTestClientWithPolicy(client, [
        {
          name: "test",
          objects: [video.resourceID("")],
          actions: ["delete", "retrieve"],
        },
        { name: "test", objects: [project.TYPE_RESOURCE_ID], actions: ["update"] },
      ]);
      await userClient.videos.delete(randomVideo.key);
      await expect(userClient.videos.retrieve(randomVideo.key)).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should deny deleting a video view from a project the caller cannot update", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [video.resourceID("")],
        actions: ["delete"],
      });
      const randomVideo = await createVideo();
      await expect(userClient.videos.delete(randomVideo.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should deny access when no delete policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [video.resourceID("")],
        actions: [],
      });
      const randomVideo = await createVideo();
      await expect(userClient.videos.delete(randomVideo.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });
  });
});
