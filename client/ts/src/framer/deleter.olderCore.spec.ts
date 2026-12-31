// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createServer } from "node:http";

import { TimeRange, url } from "@synnaxlabs/x";
import { expect, onTestFinished, test } from "vitest";

import { framer } from "@/framer";
import { Transport } from "@/transport";

test("a delete that keeps ranges fails on a Core that cannot keep them", async () => {
  let deletes = 0;
  const olderCore = createServer((req, res) => {
    const known = req.url?.endsWith("/frame/delete") ?? false;
    if (known) deletes++;
    req.resume();
    res.writeHead(known ? 200 : 404, { "Content-Type": "application/json" });
    res.end("{}");
  });
  onTestFinished(async () => {
    olderCore.closeAllConnections();
    await new Promise((resolve) => olderCore.close(resolve));
  });
  await new Promise<void>((resolve) => olderCore.listen(0, "127.0.0.1", resolve));
  const address = olderCore.address();
  if (address == null || typeof address === "string")
    throw new Error("server is not listening on a port");
  const { stream, unary, file } = new Transport({
    url: new url.URL({ host: "127.0.0.1", port: address.port }),
    insecure: true,
  });
  const newClient = new framer.Client({
    stream,
    unary,
    file,
    retrieveChannels: async () => [],
    retrieveTopLevel: async () => [],
    lookUpProject: async () => "",
  });
  const keepRanges = newClient.delete(1, TimeRange.MAX, { keepRanges: true });
  await expect(keepRanges).rejects.toThrow("HTTP 404");
  expect(deletes).toEqual(0);
  await newClient.delete(1, TimeRange.MAX);
  expect(deletes).toEqual(1);
});
