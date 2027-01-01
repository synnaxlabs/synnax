// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { video } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { Video } from "@/feature/video";
import { expectOffered, expectWithheld } from "@/platform/command/testutil";
import { createActiveState } from "@/platform/project/testutil";
import { Session } from "@/session";
import { resolveFocusedTab } from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

describe("Video Commands", () => {
  it("creates a video view in the active project and opens it as a tab", async () => {
    const project = await client.projects.create({
      name: uniqueName("project"),
    });
    const { store, openCommandPalette, selectCommand } = await renderPalette({
      commands: Video.COMMANDS,
      client,
      preloadedState: {
        [Session.Project.SLICE_NAME]: createActiveState(project),
      },
    });
    await openCommandPalette();
    await selectCommand("Create video");
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe(video.TYPE_RESOURCE_ID.type);
    const created = await client.videos.retrieve(tab.resource.key);
    expect(created.name).toBe("Video");
  });
});

describe("Video Commands permissions", () => {
  it("should offer Create a video to an engineer", async () => {
    await expectOffered(Video.COMMANDS, "Create video", await roles.get("Engineer"));
  });

  it("should withhold Create a video from a viewer", async () => {
    await expectWithheld(
      Video.COMMANDS,
      "Create video",
      await roles.get("Viewer"),
      video.TYPE_RESOURCE_ID,
    );
  });
});
