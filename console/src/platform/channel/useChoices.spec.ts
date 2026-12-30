// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import {
  createProxiedTestClient,
  createTestClient,
  FAST_RETRY,
  failRequests,
  newVirtualChannel,
} from "@synnaxlabs/client/testutil";
import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/platform/channel";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

/** Renders the choices of one channel for a client whose connection can be cut. */
const renderChoices = async ({ key }: channel.Channel, severed: boolean) => {
  const { proxy, client: viewer } = await createProxiedTestClient({
    retry: FAST_RETRY,
  });
  const { wrapper } = await createConsoleWrapper({ client: viewer });
  if (severed) await proxy.sever();
  const query = { where: { key: { in: [key] } } };
  const { result } = renderHook(() => Channel.useChoices(query), { wrapper });
  return { proxy, viewer, result };
};

describe("Channel.useChoices", () => {
  it("should read the channels again when the Core is back", async () => {
    const { proxy, result } = await renderChoices(
      await newVirtualChannel(client),
      true,
    );
    await waitFor(() => expect(result.current.error).toBeDefined());
    await proxy.restore();
    await waitFor(() => expect(result.current.root).toBeDefined());
    expect(result.current.error).toBeUndefined();
  });

  it("should keep the channels when the read after a reconnect fails", async () => {
    const { proxy, viewer, result } = await renderChoices(
      await newVirtualChannel(client),
      false,
    );
    await waitFor(() => expect(result.current.root).toBeDefined());
    const { epoch } = viewer.connection.status.details;
    const reads = failRequests(viewer, "/channel/retrieve", new Error("disk is gone"));
    await proxy.sever();
    await proxy.restore();
    await waitFor(() => {
      expect(viewer.connection.status.details.epoch).toBeGreaterThan(epoch);
      expect(reads.failed()).toBeGreaterThan(0);
    });
    expect(result.current.error).toBeUndefined();
    expect(result.current.root).toBeDefined();
  });
});
