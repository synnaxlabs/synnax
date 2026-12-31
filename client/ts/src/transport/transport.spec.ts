// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createServer, type Server } from "node:http";

import {
  type Connector,
  type FetchResponse,
  type Replayable,
  Unreachable,
} from "@synnaxlabs/freighter";
import { TimeSpan, url, uuid } from "@synnaxlabs/x";
import { afterEach, describe, expect, it, onTestFinished } from "vitest";
import * as z from "zod";

import { auth } from "@/auth";
import { connection } from "@/connection";
import { label } from "@/label";
import { TEST_CREDENTIALS, testClientParams } from "@/testutil";
import { Transport } from "@/transport";

describe("Transport", () => {
  let server: Server;

  afterEach(async () => {
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
  });

  it("should not resend a request the Core received", async () => {
    let requests = 0;
    server = createServer((req, res) => {
      requests++;
      res.writeHead(200, {
        "Content-Type": "application/json",
        "Content-Length": "100",
      });
      res.write("{", () => req.socket.destroy());
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const address = server.address();
    if (address == null || typeof address === "string")
      throw new Error("server is not listening on a port");
    const transport = new Transport({
      url: new url.URL({ host: "127.0.0.1", port: address.port }),
      insecure: true,
      retry: { maxRetries: 2, baseInterval: TimeSpan.milliseconds(1) },
    });
    const err = await transport.unary
      .send("/reset", {}, z.object({}), z.object({}))
      .catch((e: unknown) => e);
    expect(Unreachable.matches(err)).toBe(true);
    expect(requests).toBe(1);
  });
});

interface Dropper {
  connector: Connector;
  /** The number of requests to the path that reached the Core. */
  sent: () => number;
}

/**
 * A connector to the test Core that loses the response to the first request to path,
 * after the Core has run it.
 */
const dropFirstResponse = (path: string): Dropper => {
  let sent = 0;
  const lost = async (): Promise<ArrayBuffer> => {
    throw new TypeError("terminated", { cause: { code: "UND_ERR_SOCKET" } });
  };
  return {
    sent: () => sent,
    connector: {
      dial: () => {
        throw new Error("no streams in this spec");
      },
      fetch: async (target, init): Promise<FetchResponse> => {
        const res = await fetch(target, init);
        if (!new URL(target).pathname.endsWith(path)) return res;
        sent++;
        if (sent > 1) return res;
        await res.arrayBuffer();
        return {
          ok: res.ok,
          status: res.status,
          statusText: res.statusText,
          body: null,
          arrayBuffer: lost,
        };
      },
    },
  };
};

describe("Transport against the Core", () => {
  const params = testClientParams();
  const address = new url.URL({ host: params.host, port: Number(params.port) });
  const labelResZ = z.object({ labels: label.labelZ.array().nullish() });

  const open = async (
    connector: Connector,
  ): Promise<{ transport: Transport; conn: connection.Client }> => {
    const replayable: Replayable = (target, e, p) => conn.retries(target, e, p);
    const transport = new Transport({
      url: address,
      insecure: true,
      connector,
      retry: { maxRetries: 2, sleepFn: async () => {} },
      onRetry: () => {},
      replayable,
    });
    const authClient = new auth.Client(transport.unaryNoRetry, {
      credentials: TEST_CREDENTIALS,
    });
    transport.use(authClient.middleware());
    const conn = new connection.Client({
      unary: transport.unaryNoRetry,
      address: address.toString(),
    });
    onTestFinished(async () => await conn.close());
    await conn.connect();
    return { transport, conn };
  };

  const createLabel = async (
    transport: Transport,
    name: string,
    reqParams?: Record<string, string>,
  ): Promise<unknown> =>
    await transport.unary
      .send(
        "/label/create",
        {
          labels: [
            label.labelZ.parse({ name, color: { type: "fixed", value: "#000000" } }),
          ],
        },
        z.object({ labels: label.labelZ.array() }),
        labelResZ,
        reqParams,
      )
      .catch((e: unknown) => e);

  const countLabels = async (transport: Transport, name: string): Promise<number> => {
    const res = await transport.unary.send(
      "/label/retrieve",
      { searchTerm: name },
      z.object({ searchTerm: z.string() }),
      labelResZ,
    );
    return (res.labels ?? []).filter((l) => l.name === name).length;
  };

  it("should resend a read whose response was lost", async () => {
    const dropper = dropFirstResponse("/label/retrieve");
    const { transport } = await open(dropper.connector);
    expect(await countLabels(transport, uuid.create())).toBe(0);
    expect(dropper.sent()).toBe(2);
  });

  it("should not resend a create that carries no key", async () => {
    const dropper = dropFirstResponse("/label/create");
    const { transport } = await open(dropper.connector);
    const name = uuid.create();
    expect(Unreachable.matches(await createLabel(transport, name))).toBe(true);
    expect(dropper.sent()).toBe(1);
    expect(await countLabels(transport, name)).toBe(1);
  });

  it("should resend a keyed create and make one label", async () => {
    const dropper = dropFirstResponse("/label/create");
    const { transport } = await open(dropper.connector);
    const name = uuid.create();
    const res = await createLabel(transport, name, {
      "Idempotency-Key": `"${uuid.create()}"`,
    });
    expect(labelResZ.parse(res).labels).toHaveLength(1);
    expect(dropper.sent()).toBe(2);
    expect(await countLabels(transport, name)).toBe(1);
  });

  it("should not resend a write that the Core does not list", async () => {
    const dropper = dropFirstResponse("/label/delete");
    const { transport } = await open(dropper.connector);
    const err = await transport.unary
      .send(
        "/label/delete",
        { keys: [uuid.create()] },
        z.object({ keys: z.string().array() }),
        z.object({}),
      )
      .catch((e: unknown) => e);
    expect(Unreachable.matches(err)).toBe(true);
    expect(dropper.sent()).toBe(1);
  });
});
