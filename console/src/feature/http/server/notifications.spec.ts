// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { http, type resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { HTTP } from "@/feature/http";
import {
  renderForward,
  settleWrites,
  writeStatus,
} from "@/platform/notifications/testutil";

const client = createTestClient();

describe("HTTP.Server.NOTIFICATION_RULE", async () => {
  const rack = await client.racks.create({ name: uniqueName("http_rack") });

  afterEach(() => {
    vi.useRealTimers();
  });

  /** @returns the ID of a new server, without the status that the Core gives it. */
  const createServer = async (): Promise<resource.ID> => {
    const server = await client.http.servers.create({
      rack: rack.key,
      name: uniqueName("http_server"),
      address: { host: "plc.local" },
    });
    const id = http.server.resourceID(server.key);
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
    await renderForward(client, { http_server: HTTP.Server.NOTIFICATION_RULE });
    const message = await writeStatus(client, id, "warning");
    await settleWrites(client);
    expect(screen.queryByText(message)).toBeNull();
    act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
    expect(screen.getByText(message)).toBeTruthy();
  });

  it("should not notify a server status that is not a problem", async () => {
    const id = await createServer();
    await renderForward(client, { http_server: HTTP.Server.NOTIFICATION_RULE });
    const message = await writeStatus(client, id, "info");
    await settleWrites(client);
    expect(screen.queryByText(message)).toBeNull();
  });
});
