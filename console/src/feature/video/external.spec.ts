// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, video } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { Video } from "@/feature/video";

const client = createTestClient();

describe("Video.TABS restore", () => {
  it("should restore a deleted video view into the given project", async () => {
    const { restore } = Video.TABS[video.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const from = await client.projects.create({ name: uniqueName("from") });
    const to = await client.projects.create({ name: uniqueName("to") });
    const created = await client.videos.create({
      project: from.key,
      name: uniqueName("video"),
    });
    await client.videos.retrieve(created.key);
    await client.videos.delete(created.key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.videos.watch(created.key).getCached())).toBe(
        true,
      ),
    );
    await restore({ client, project: to.key, resource: video.resourceID(created.key) });
    const restored = await createTestClient().videos.retrieve(created.key);
    expect(restored.project).toEqual(to.key);
  });

  it("should keep a restored global video view global", async () => {
    const { restore } = Video.TABS[video.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const { key: project } = await client.projects.create({ name: uniqueName("to") });
    const { key } = await client.videos.create({ name: uniqueName("global") });
    await client.videos.retrieve(key);
    await client.videos.delete(key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.videos.watch(key).getCached())).toBe(true),
    );
    await restore({ client, project, resource: video.resourceID(key) });
    const restored = await createTestClient().videos.retrieve(key);
    expect(restored.project).toBeUndefined();
  });

  it("should number a restored video view whose name another one took", async () => {
    const { restore } = Video.TABS[video.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const { key: project } = await client.projects.create({ name: uniqueName("to") });
    const { key } = await client.videos.create({ project, name: "taken" });
    await client.videos.retrieve(key);
    await client.videos.delete(key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.videos.watch(key).getCached())).toBe(true),
    );
    await client.videos.create({ project, name: "taken" });
    await restore({ client, project, resource: video.resourceID(key) });
    const restored = await createTestClient().videos.retrieve(key);
    expect(restored.name).toEqual("taken (1)");
  });
});
