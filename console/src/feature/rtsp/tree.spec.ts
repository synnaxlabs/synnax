// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rtsp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { RTSP } from "@/feature/rtsp";
import { createCamera, createRack } from "@/feature/rtsp/testutil";
import { Tree } from "@/platform/tree";
import {
  createResource,
  describeResourceItem,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

describeResourceItem("RTSP camera tree item", {
  noun: "camera",
  typeName: "RTSP camera",
  items: RTSP.TREE_ITEMS,
  resourceID: rtsp.camera.resourceID,
  createRack,
  create: createCamera,
  source: (c, rack) =>
    Tree.createSource(
      c.rtsp.cameras,
      { where: { rack: { eq: rack } } },
      Tree.toResource("rtsp_camera"),
    ),
  rename: async (client, key, name) =>
    await client.rtsp.cameras.dispatch(
      key,
      rtsp.camera.set({ path: ["name"], value: name }),
    ),
  group: {
    member: RTSP.GROUP_MEMBER,
    move: async (client, key, group) =>
      await client.rtsp.cameras.dispatch(
        key,
        rtsp.camera.set({ path: ["group"], value: group }),
      ),
  },
});

describe("RTSP camera tree context menu", () => {
  it("should copy the camera as JSON", async () => {
    const client = createTestClient();
    const writeText = stubClipboardWriteText();
    const rack = await createRack(client);
    const camera = await createCamera(client, rack.key);
    const { ContextMenu } = RTSP.TREE_ITEMS.rtsp_camera;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(rtsp.camera.resourceID(camera.key), camera.name)],
    });
    fireEvent.click(await screen.findByText("Copy as JSON"));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(JSON.parse(String(writeText.mock.calls[0][0]))).toMatchObject({
      key: camera.key,
      name: camera.name,
    });
  });
});
