// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log, query } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { Log } from "@/feature/log";

const client = createTestClient();

describe("Log.TABS restore", () => {
  it("should restore a deleted log into its own project", async () => {
    const { restore } = Log.TABS[log.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const { key: project } = await client.projects.create({
      name: uniqueName("project"),
    });
    const created = await client.logs.create({
      project,
      name: uniqueName("log"),
    });
    await client.logs.retrieve(created.key);
    await client.logs.delete(created.key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.logs.watch(created.key).getCached())).toBe(
        true,
      ),
    );
    await restore({ client, resource: log.resourceID(created.key) });
    const restored = await createTestClient().logs.retrieve(created.key);
    expect(restored.project).toEqual(project);
  });

  it("should number a restored log whose name another one took", async () => {
    const { restore } = Log.TABS[log.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const { key: project } = await client.projects.create({ name: uniqueName("to") });
    const { key } = await client.logs.create({ project, name: "taken" });
    await client.logs.retrieve(key);
    await client.logs.delete(key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.logs.watch(key).getCached())).toBe(true),
    );
    await client.logs.create({ project, name: "taken" });
    await restore({ client, resource: log.resourceID(key) });
    const restored = await createTestClient().logs.retrieve(key);
    expect(restored.name).toEqual("taken (1)");
  });
});
