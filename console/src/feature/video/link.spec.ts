// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Video } from "@/feature/video";
import { Session } from "@/session";
import { renderLinkHook, resolveFocusedTab } from "@/testutil";

const client = createTestClient();

describe("Video.useLink", () => {
  it("should open the video view as a tab", async () => {
    const project = await client.projects.create({
      name: id.create(),
    });
    const view = await client.videos.create({
      project: project.key,
      name: "Pad camera",
    });
    const { handler, store } = await renderLinkHook(Video.useLink, { client });
    store.dispatch(Session.Project.select(project.key));
    await handler({ client, key: view.key });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe("video");
    const retrieved = await client.videos.retrieve(tab.resource.key);
    expect(retrieved.name).toBe("Pad camera");
  });
});
