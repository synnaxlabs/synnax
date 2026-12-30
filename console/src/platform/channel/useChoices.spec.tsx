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
  createSeverableProxy,
  createTestClient,
  failRequests,
  FAST_RETRY,
  newVirtualChannel,
  testClientParams,
} from "@synnaxlabs/client/testutil";
import { Synnax } from "@synnaxlabs/pluto";
import { renderHook, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { assert, describe, expect, it, onTestFinished } from "vitest";

import { Channel } from "@/platform/channel";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const createQuery = ({ key }: channel.Channel) => ({ where: { key: { in: [key] } } });

/** Renders the choices of one channel on a connection that the spec can cut. */
const renderChoices = async () => {
  const ch = await newVirtualChannel(client);
  const proxy = await createSeverableProxy();
  const connParams = {
    ...testClientParams(),
    // The proxy listens on this machine, even when the Core runs on another.
    host: "localhost",
    port: proxy.port,
    retry: FAST_RETRY,
  };
  const { wrapper: Console } = await createConsoleWrapper({ client: null });
  const wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <Synnax.Provider connParams={connParams}>{children}</Synnax.Provider>
    </Console>
  );
  const { result, rerender, unmount } = renderHook(
    ({ query }) => ({
      client: Synnax.use(),
      epoch: Synnax.useConnectionStatus().details.epoch,
      ...Channel.useChoices(query),
    }),
    { wrapper, initialProps: { query: createQuery(ch) } },
  );
  onTestFinished(async () => {
    unmount();
    await proxy.close();
  });
  await waitFor(() => {
    expect(result.current.root).toBeDefined();
    expect(result.current.epoch).toBe(1);
  });
  return { ch, proxy, result, rerender };
};

describe("Channel.useChoices", () => {
  it("should read the channels again when the Core is back", async () => {
    const other = await newVirtualChannel(client);
    const { proxy, result, rerender } = await renderChoices();
    await proxy.sever();
    rerender({ query: createQuery(other) });
    await waitFor(() => expect(result.current.error).toBeDefined());
    expect(result.current.root).toBeUndefined();
    await proxy.restore();
    await waitFor(() => expect(result.current.root).toBeDefined());
    expect(result.current.error).toBeUndefined();
  });

  it("should keep the channels when the read after a reconnect fails", async () => {
    const { ch, proxy, result } = await renderChoices();
    const { client: viewer } = result.current;
    assert(viewer != null);
    // The change stream retrieves its own channels before it opens, so those succeed.
    const reads = failRequests(
      viewer,
      (target, req) =>
        target === "/channel/retrieve" && JSON.stringify(req).includes(`${ch.key}`),
      new Error("the disk is gone"),
    );
    await proxy.sever();
    await proxy.restore();
    await waitFor(() => expect(result.current.epoch).toBe(2));
    await waitFor(() => expect(reads.failed()).toBeGreaterThan(0));
    expect(result.current.error).toBeUndefined();
    expect(result.current.root).toBeDefined();
  });
});
