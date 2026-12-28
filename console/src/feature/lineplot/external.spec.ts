// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot, query } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { LinePlot } from "@/feature/lineplot";

const client = createTestClient();

describe("LinePlot.TABS restore", () => {
  it("should restore a deleted line plot into its own project", async () => {
    const { restore } = LinePlot.TABS[lineplot.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const { key: project } = await client.projects.create({
      name: uniqueName("project"),
    });
    const created = await client.linePlots.create({
      project,
      name: uniqueName("line plot"),
    });
    await client.linePlots.retrieve(created.key);
    await client.linePlots.delete(created.key);
    await waitFor(() =>
      expect(
        query.Deleted.matches(client.linePlots.watch(created.key).getCached()),
      ).toBe(true),
    );
    await restore({ client, resource: lineplot.resourceID(created.key) });
    const restored = await createTestClient().linePlots.retrieve(created.key);
    expect(restored.project).toEqual(project);
  });

  it("should refuse to restore a line plot whose project is gone", async () => {
    const { restore } = LinePlot.TABS[lineplot.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const { key: project } = await client.projects.create({
      name: uniqueName("project"),
    });
    const { key } = await client.linePlots.create({
      project,
      name: uniqueName("line plot"),
    });
    await client.linePlots.retrieve(key);
    await client.projects.delete(project);
    await waitFor(() =>
      expect(query.Deleted.matches(client.linePlots.watch(key).getCached())).toBe(true),
    );
    await expect(
      restore({ client, resource: lineplot.resourceID(key) }),
    ).rejects.toThrow("does not exist");
  });

  it("should number a restored line plot whose name another one took", async () => {
    const { restore } = LinePlot.TABS[lineplot.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const { key: project } = await client.projects.create({ name: uniqueName("to") });
    const { key } = await client.linePlots.create({ project, name: "taken" });
    await client.linePlots.retrieve(key);
    await client.linePlots.delete(key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.linePlots.watch(key).getCached())).toBe(true),
    );
    await client.linePlots.create({ project, name: "taken" });
    await restore({ client, resource: lineplot.resourceID(key) });
    const restored = await createTestClient().linePlots.retrieve(key);
    expect(restored.name).toEqual("taken (1)");
  });
});
