// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { act, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { RTSP } from "@/feature/rtsp";
import { createCamera, createRack } from "@/feature/rtsp/testutil";
import { createConsoleWrapper, renderLinkHook } from "@/testutil";

const client = createTestClient();

describe("RTSP.Camera.useLink", () => {
  it("should let the tree copy a link to a camera", () => {
    expect(RTSP.TREE_ITEMS.rtsp_camera.linkable).toBe(true);
  });

  it("should open the connect form of the linked camera", async () => {
    const rack = await createRack(client);
    const camera = await createCamera(client, rack.key);
    const { handler, modals } = await renderLinkHook(RTSP.Camera.useLink);
    await handler({ client, key: camera.key });
    expect(modals.getState()).toHaveLength(1);
    const [entry] = modals.getState();
    const { wrapper } = await createConsoleWrapper({ client });
    await act(async () => {
      render(
        <Dialog.Frame variant="modal" visible>
          {entry.render()}
        </Dialog.Frame>,
        { wrapper },
      );
    });
    expect(await screen.findByDisplayValue(camera.name)).toBeTruthy();
  });
});
