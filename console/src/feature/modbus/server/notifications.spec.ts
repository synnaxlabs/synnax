// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { modbus, type resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Modbus } from "@/feature/modbus";
import {
  renderForward,
  settleWrites,
  writeStatus,
} from "@/platform/notifications/testutil";

const client = createTestClient();

describe("Modbus.Server.NOTIFICATION_RULE", async () => {
  const rack = await client.racks.create({ name: uniqueName("modbus_rack") });

  afterEach(() => {
    vi.useRealTimers();
  });

  /** @returns the ID of a new server, without the status that the Core gives it. */
  const createServer = async (): Promise<resource.ID> => {
    const server = await client.modbus.servers.create({
      rack: rack.key,
      name: uniqueName("modbus_server"),
      connection: { transport: "tcp", address: { host: "plc.local", port: 502 } },
    });
    const id = modbus.server.resourceID(server.key);
    const [held] = await client.statuses.retrieve({ owners: [id] });
    await client.statuses.delete(held.key);
    return id;
  };

  it("should notify a server warning after 5 s", async () => {
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    const id = await createServer();
    await renderForward(client, { modbus_server: Modbus.Server.NOTIFICATION_RULE });
    const message = await writeStatus(client, id, "warning");
    await settleWrites(client);
    expect(screen.queryByText(message)).toBeNull();
    act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
    expect(screen.getByText(message)).toBeTruthy();
  });

  it("should not notify a server status that is not a problem", async () => {
    const id = await createServer();
    await renderForward(client, { modbus_server: Modbus.Server.NOTIFICATION_RULE });
    const message = await writeStatus(client, id, "info");
    await settleWrites(client);
    expect(screen.queryByText(message)).toBeNull();
  });
});
