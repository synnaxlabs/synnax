// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/feature/device";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { commitFieldInput } from "@/platform/task/testutil";

const client = createTestClient();

describe("Device.useConnectModal for WebSocket", () => {
  it("should create a typed WebSocket server from the picker", async () => {
    const rack = await createRunningRack(client, "websocket");
    const name = uniqueName("websocket");
    await renderModalOpener(
      Device.useConnectModal,
      [{ integration: "websocket", rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByPlaceholderText("Server name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "10.0.0.9" },
    });
    commitFieldInput(screen.getByPlaceholderText<HTMLInputElement>("443"), "8765");
    pressSubmit();
    await waitFor(async () => {
      const servers = await client.websocket.servers.retrieve({ rack: rack.key });
      expect(servers.map(({ address }) => address)).toEqual([
        { host: "10.0.0.9", port: 8765 },
      ]);
    });
  });
});
