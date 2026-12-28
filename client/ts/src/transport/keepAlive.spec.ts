// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import { sleep, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import {
  createProxiedTestClient,
  createTestClient,
  newStoredChannel,
  newVirtualChannel,
} from "@/testutil";

const TIMEOUT = TimeSpan.seconds(3);
const KEEP_ALIVE = { interval: TimeSpan.seconds(1), timeout: TIMEOUT };
const STALLED = (err: unknown): boolean =>
  err instanceof Error &&
  Unreachable.matches(err) &&
  err.message === `stream received no keep-alive for ${TIMEOUT.toString()}`;
const SPEC_TIMEOUT = 15_000;

const client = createTestClient();

const createStalledClient = async () => {
  const { proxy, client: proxied } = await createProxiedTestClient({
    streamKeepAlive: KEEP_ALIVE,
    onRetry: () => {},
  });
  // Every stream the client opens after this stalls.
  const stall = (): void => {
    expect(proxy.blackholeStreams()).toBeGreaterThan(0);
  };
  return { client: proxied, stall };
};

type LSPStream = Awaited<ReturnType<typeof client.arcs.openLSP>>;

const receiveMethod = async (stream: LSPStream, method: string): Promise<void> => {
  let received: string | undefined;
  while (received !== method)
    ({ method: received } = JSON.parse((await stream.receive()).content) as {
      method?: string;
    });
};

/**
 * Opens an Arc LSP stream that tells the Core it takes semantic token refreshes, and
 * opens a document on it, so the Core refreshes it after each channel change. It
 * returns once the Core has opened the document.
 */
const openRefreshableLSP = async (): Promise<LSPStream> => {
  const stream = await client.arcs.openLSP();
  const capabilities = { workspace: { semanticTokens: { refreshSupport: true } } };
  await stream.send({
    content: JSON.stringify({
      jsonrpc: "2.0",
      id: 1,
      method: "initialize",
      params: { processId: null, rootUri: null, capabilities },
    }),
  });
  await stream.receive();
  await stream.send({
    content: JSON.stringify({ jsonrpc: "2.0", method: "initialized", params: {} }),
  });
  await stream.send({
    content: JSON.stringify({
      jsonrpc: "2.0",
      method: "textDocument/didOpen",
      params: {
        textDocument: {
          uri: "file:///keepAlive.arc",
          languageId: "arc",
          version: 1,
          text: "",
        },
      },
    }),
  });
  await receiveMethod(stream, "textDocument/publishDiagnostics");
  return stream;
};

describe("stream keep-alive", () => {
  it(
    "should fail a commit on a stalled writer",
    async () => {
      const { client: proxied, stall } = await createStalledClient();
      const ch = await newVirtualChannel(client);
      const writer = await proxied.openWriter({
        start: TimeStamp.now(),
        channels: ch.key,
      });
      await writer.write(ch.key, [1]);
      stall();
      await expect(writer.commit()).rejects.toSatisfy(STALLED);
    },
    SPEC_TIMEOUT,
  );

  it(
    "should fail a seek on a stalled iterator",
    async () => {
      const { client: proxied, stall } = await createStalledClient();
      const channel = await newStoredChannel(client);
      const iter = await proxied.openIterator(TimeRange.MAX, channel);
      stall();
      await expect(iter.seekFirst()).rejects.toSatisfy(STALLED);
    },
    SPEC_TIMEOUT,
  );

  it(
    "should fail a read on a stalled streamer",
    async () => {
      const { client: proxied, stall } = await createStalledClient();
      const ch = await newVirtualChannel(client);
      const streamer = await proxied.openStreamer(ch.key);
      stall();
      await expect(streamer.read()).rejects.toSatisfy(STALLED);
      streamer.close();
    },
    SPEC_TIMEOUT,
  );

  it(
    "should fail a receive on a stalled Arc LSP stream after a channel change",
    async () => {
      const { client: proxied, stall } = await createStalledClient();
      const stream = await proxied.arcs.openLSP();
      const refreshable = await openRefreshableLSP();
      // A second change gives the stream time to receive a refresh from the first.
      for (let i = 0; i < 2; i++) {
        await newVirtualChannel(client);
        await receiveMethod(refreshable, "workspace/semanticTokens/refresh");
      }
      stall();
      await expect(stream.receive()).rejects.toSatisfy(STALLED);
      refreshable.closeSend();
    },
    SPEC_TIMEOUT,
  );

  it(
    "should keep an idle stream open while the Core sends keep-alives",
    async () => {
      const { client: proxied } = await createStalledClient();
      const ch = await newVirtualChannel(client);
      const streamer = await proxied.openStreamer(ch.key);
      const read = streamer.read();
      await sleep.sleep(TIMEOUT.mult(1.5));
      await using writer = await client.openWriter({
        start: TimeStamp.now(),
        channels: ch.key,
      });
      await writer.write(ch.key, new Float64Array([1]));
      expect(Array.from((await read).get(ch.key))).toEqual([1]);
      streamer.close();
    },
    SPEC_TIMEOUT,
  );

  it("should receive a frame that takes longer than the timeout on a slow link", async () => {
    const { proxy, client: proxied } = await createProxiedTestClient({
      streamKeepAlive: KEEP_ALIVE,
      onRetry: () => {},
    });
    const ch = await newVirtualChannel(client);
    const streamer = await proxied.openStreamer(ch.key);
    // 64 MiB at 16 MiB/s takes 4 s, more than the timeout. The proxy reads slowly, so
    // the socket and Docker buffers in front of it fill with several MiB. A keep-alive
    // also waits behind these, so a slower link fails on them, not on the parts.
    proxy.limitBandwidth(16 * 1024 * 1024);
    const data = new Float64Array(8 * 1024 * 1024).fill(1);
    await using writer = await client.openWriter({
      start: TimeStamp.now(),
      channels: ch.key,
    });
    await writer.write(ch.key, data);
    expect((await streamer.read()).get(ch.key).length).toEqual(data.length);
    streamer.close();
  }, 30_000);
});
