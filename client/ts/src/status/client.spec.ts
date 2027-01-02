// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Series, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { framer } from "@/framer";
import { status } from "@/status";
import { createStreamedCache, expectDeleted, expectLive } from "@/testutil";

const KEY = "4e2b9d71-0c3a-4f58-8d6e-7a1b2c3d4e5f";
const OURS = status.statusZ().parse({
  key: KEY,
  name: "ours",
  variant: "info",
  message: "ours",
  time: TimeStamp.seconds(1),
});
const THEIRS: status.Status = { ...OURS, name: "theirs", message: "theirs" };

const setFrame = (s: status.Status) =>
  new framer.Frame({ [status.SET_CHANNEL_NAME]: new Series([s]) });
const deleteFrame = new framer.Frame({
  [status.DELETE_CHANNEL_NAME]: new Series([KEY]),
});

/** Opens a client on a Core that streams the frames before it answers a write. */
const openClient = async (frames: framer.Frame[]) => {
  const { cache, push } = createStreamedCache();
  const send = vi.fn(async () => {
    for (const frame of frames) await push(frame);
    return { statuses: [OURS], actions: [] };
  });
  const statuses = new status.Client({
    unary: { send: send as never, use: vi.fn() },
    cache,
  });
  await cache.ensureStreaming();
  return { statuses, getCached: () => statuses.watch(KEY).getCached() };
};

describe("status.Client", () => {
  describe("set", () => {
    it("should keep a later set of another client", async () => {
      const { statuses, getCached } = await openClient([
        setFrame(OURS),
        setFrame(THEIRS),
      ]);
      await statuses.set(OURS);
      expect(expectLive(getCached()).message).toBe("theirs");
    });

    it("should keep a later delete of another client", async () => {
      const { statuses, getCached } = await openClient([setFrame(OURS), deleteFrame]);
      await statuses.set(OURS);
      expectDeleted(getCached());
    });
  });

  describe("rename", () => {
    it("should keep a later rename of another client", async () => {
      const { statuses, getCached } = await openClient([
        setFrame(OURS),
        setFrame(THEIRS),
      ]);
      statuses.store.set(OURS);
      await statuses.rename(KEY, "ours");
      expect(expectLive(getCached()).name).toBe("theirs");
    });
  });
});
