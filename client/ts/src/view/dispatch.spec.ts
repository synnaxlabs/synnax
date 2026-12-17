// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Timeout, type UnaryClient } from "@synnaxlabs/freighter";
import { Series, uuid } from "@synnaxlabs/x";
import { expect, it, onTestFinished } from "vitest";

import { framer } from "@/framer";
import { query } from "@/query";
import { PushStreamer } from "@/testutil";
import { view } from "@/view";

it("resolves a dispatch of an uncached view that the Core echoes before a timeout", async () => {
  const stream = new PushStreamer();
  const cache = new query.Cache({ openStreamer: async () => stream });
  onTestFinished(async () => await cache.close());
  const reply = Promise.withResolvers<never>();
  const pushed = Promise.withResolvers<void>();
  const unary: UnaryClient = {
    use() {},
    send: async (route, request, _req, res) => {
      if (route === "/view/retrieve") return res.parse({ views: [] });
      expect(route).toBe("/view/dispatch");
      const body = view.dispatchReqZ.parse(request);
      stream.push(
        new framer.Frame({
          [view.ACTION_CHANNEL_NAME]: new Series([{ ...body, seq: 1 }]),
        }),
      );
      pushed.resolve();
      return await reply.promise;
    },
  };
  const client = new view.Client({ cache, unary });
  await cache.ensureStreaming();
  const done = client.dispatch(
    uuid.create(),
    view.set({ path: ["layout"], value: "grid" }),
  );
  await pushed.promise;
  await cache.applied();
  reply.reject(new Timeout("no reply"));
  await expect(done).resolves.toBeUndefined();
});
