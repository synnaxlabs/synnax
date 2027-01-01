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
import { lineplot } from "@/lineplot";
import { project } from "@/project";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";

const client = createTestClient();

const createLinePlot = async () => {
  const proj = await client.projects.create({ name: `test ${id.create()}` });
  return await client.linePlots.create({ project: proj.key, name: "test" });
};

describe("lineplot", () => {
  describe("access control", () => {
    it("should deny access when no retrieve policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [],
        actions: [],
      });
      const randomLinePlot = await createLinePlot();
      await expect(userClient.linePlots.retrieve(randomLinePlot.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should allow the caller to retrieve lineplots with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [lineplot.resourceID("")],
        actions: ["retrieve"],
      });
      const randomLinePlot = await createLinePlot();
      const retrieved = await userClient.linePlots.retrieve(randomLinePlot.key);
      expect(retrieved.key).toBe(randomLinePlot.key);
      expect(retrieved.name).toBe(randomLinePlot.name);
    });

    it("should allow the caller to create lineplots with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [lineplot.resourceID(""), project.TYPE_RESOURCE_ID],
        actions: ["create", "update"],
      });
      const proj = await client.projects.create({ name: `test ${id.create()}` });
      await userClient.linePlots.create({ project: proj.key, name: "test" });
    });

    it("should deny creating a line plot in a project the caller cannot update", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [lineplot.resourceID("")],
        actions: ["create"],
      });
      const proj = await client.projects.create({ name: `test ${id.create()}` });
      await expect(
        userClient.linePlots.create({ project: proj.key, name: "test" }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should deny access when no create policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [lineplot.resourceID("")],
        actions: [],
      });
      const proj = await client.projects.create({ name: `test ${id.create()}` });
      await expect(
        userClient.linePlots.create({ project: proj.key, name: "test" }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should allow the caller to delete lineplots with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, [
        {
          name: "test",
          objects: [lineplot.resourceID("")],
          actions: ["delete", "retrieve"],
        },
        { name: "test", objects: [project.TYPE_RESOURCE_ID], actions: ["update"] },
      ]);
      const randomLinePlot = await createLinePlot();
      await userClient.linePlots.delete(randomLinePlot.key);
      await expect(userClient.linePlots.retrieve(randomLinePlot.key)).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should deny deleting a line plot from a project the caller cannot update", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [lineplot.resourceID("")],
        actions: ["delete"],
      });
      const randomLinePlot = await createLinePlot();
      await expect(userClient.linePlots.delete(randomLinePlot.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should deny access when no delete policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [lineplot.resourceID("")],
        actions: [],
      });
      const randomLinePlot = await createLinePlot();
      await expect(userClient.linePlots.delete(randomLinePlot.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });
  });
});
