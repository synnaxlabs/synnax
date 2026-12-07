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
import { describe, expect, it, vi } from "vitest";

import { Device } from "@/feature/device";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { commitFieldInput } from "@/platform/task/testutil";

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return { FLAGS: { ...FLAGS, typedTCPServers: true } };
});

const client = createTestClient();

describe("Device.useConnectModal with typed TCP servers", () => {
  it("should create a typed TCP server from the picker", async () => {
    const rack = await createRunningRack(client, "tcp");
    const name = uniqueName("tcp");
    await renderModalOpener(
      Device.useConnectModal,
      [{ integration: "tcp", rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByPlaceholderText("Device name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByPlaceholderText("192.168.1.20"), {
      target: { value: "10.0.0.9" },
    });
    commitFieldInput(screen.getByDisplayValue<HTMLInputElement>("0"), "5030");
    pressSubmit();
    await waitFor(async () => {
      const servers = await client.tcp.servers.retrieve({ rack: rack.key });
      expect(servers.map(({ address }) => address)).toEqual([
        { host: "10.0.0.9", port: 5030 },
      ]);
    });
  });
});
