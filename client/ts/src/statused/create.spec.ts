// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Series, uuid } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { framer } from "@/framer";
import { http } from "@/http";
import { status } from "@/status";
import { createStreamedCache, expectDeleted, expectLive } from "@/testutil";

const SERVER = http.server.serverZ.parse({
  key: uuid.create(),
  rack: 1,
  name: "Weather",
  address: { host: "weather.example.com" },
  auth: { type: "none" },
});

const actionsFrame = (seq: number, action: http.server.Action) =>
  new framer.Frame({
    [http.server.ACTION_CHANNEL_NAME]: new Series([
      { key: SERVER.key, dispatchKey: `remote-${seq}`, seq, actions: [action] },
    ]),
  });

const ECHO = actionsFrame(1, { type: "create", create: { server: SERVER } });

/** Creates the server on a Core that streams the frames before it answers. */
const createAfter = async (...frames: framer.Frame[]) => {
  const { cache, push } = createStreamedCache();
  const send = vi.fn(async () => {
    for (const frame of frames) await push(frame);
    return { servers: [SERVER] };
  });
  const unary = { send: send as never, use: vi.fn() };
  const statuses = new status.Client({ unary, cache });
  const servers = new http.server.Client({ unary, cache, statuses });
  await cache.ensureStreaming();
  await servers.create(SERVER);
  return servers.watch(SERVER.key).getCached();
};

describe("statused.Client create without a dispatch key", () => {
  it("should keep a change that streamed in before the answer", async () => {
    const set = http.server.set({ path: ["name"], value: "changed" });
    const cached = await createAfter(ECHO, actionsFrame(2, set));
    expect(expectLive(cached).name).toBe("changed");
  });

  it("should keep a delete that streamed in before the answer", async () => {
    const deleted = new framer.Frame({
      [http.server.DELETE_CHANNEL_NAME]: new Series([SERVER.key]),
    });
    expectDeleted(await createAfter(ECHO, deleted));
  });
});
