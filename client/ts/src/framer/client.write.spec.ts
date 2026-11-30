// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { EOF, type WebSocketClient } from "@synnaxlabs/freighter";
import { DataType, url } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import { Transport } from "@/transport";

const CHANNELS: channel.Payload[] = [1, 2].map((key) => ({
  key,
  name: `ch_${key}`,
  dataType: DataType.FLOAT32.toString(),
  index: 0,
  isIndex: false,
  leaseholder: 0,
  internal: false,
  virtual: true,
  expression: "",
  operations: [],
  concurrency: 0,
})) as unknown as channel.Payload[];

// A Core stand-in that acknowledges every command and ends the stream when the client
// stops sending.
class Peer {
  sendClosed = false;
  private readonly responses: Array<{ command: number }> = [];

  asClient(): WebSocketClient {
    return {
      withCodec: () => this.asClient(),
      stream: async () => ({
        send: async (req: { command: number }) => {
          this.responses.push({ command: req.command });
        },
        receive: async () => {
          const res = this.responses.shift();
          if (res != null) return { ...res, end: 0n, authorized: true };
          if (this.sendClosed) throw new EOF();
          throw new Error("receive would block");
        },
        received: () => false,
        closeSend: () => {
          this.sendClosed = true;
        },
      }),
    } as unknown as WebSocketClient;
  }
}

describe("Client.write", () => {
  it("should close the writer when the write fails", async () => {
    const peer = new Peer();
    const transport = new Transport({
      url: new url.URL({ host: "localhost", port: 9090 }),
      secure: false,
    });
    const client = new framer.Client({
      stream: peer.asClient(),
      unary: transport.unary,
      file: transport.file,
      retrieveChannels: async () => CHANNELS,
    });
    await expect(client.write(0, [1, 2], [[1, 2]])).rejects.toThrow(/enough series/);
    expect(peer.sendClosed).toBe(true);
  });
});
