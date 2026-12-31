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
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Video } from "@/feature/video";
import { createActiveState } from "@/platform/project/testutil";
import { renderVisible, select } from "@/platform/selector/testutil";
import { Session } from "@/session";
import { createConsoleWrapper, resolveFocusedTab } from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

describe("video/Selectable", () => {
  it("creates a video view in the active project and opens its tab when selected", async () => {
    const proj = await client.projects.create({
      name: uniqueName("project"),
    });
    const { wrapper, store } = await createConsoleWrapper({
      client,
      preloadedState: { [Session.Project.SLICE_NAME]: createActiveState(proj) },
    });
    const Selectable = Video.SELECTABLES[0];
    expect(Selectable.type).toBe(video.TYPE_RESOURCE_ID.type);
    select(Selectable, wrapper);
    const tab = await resolveFocusedTab(store, client, (t) => t.variant === "resource");
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe(video.TYPE_RESOURCE_ID.type);
    const key = tab.resource.key;
    const created = await client.videos.retrieve(key);
    expect(created.name).toBe("Video");
  });
});

describe("video/Selectable permissions", () => {
  const findSelectable = () => {
    const Selectable = Video.SELECTABLES.find(
      (s) => s.type === video.TYPE_RESOURCE_ID.type,
    );
    assertDefined(Selectable, "no selectable registered for video");
    return Selectable;
  };

  it("should be visible to an engineer", async () => {
    const { wrapper } = await createConsoleWrapper({
      client: await roles.get("Engineer"),
    });
    const { result } = renderVisible(findSelectable(), video.TYPE_RESOURCE_ID, wrapper);
    await waitFor(() => expect(result.current.visible).toBe(true));
  });

  it("should not be visible to a viewer", async () => {
    const { wrapper } = await createConsoleWrapper({
      client: await roles.get("Viewer"),
    });
    const { result } = renderVisible(findSelectable(), video.TYPE_RESOURCE_ID, wrapper);
    await waitFor(() => expect(result.current.loaded).toBe(true));
    expect(result.current.visible).toBe(false);
  });
});
