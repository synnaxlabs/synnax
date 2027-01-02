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

import { batch } from "@/batch";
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

const LABEL = "5c2b3a4e-0f7d-4f5e-9a51-1d2a3b4c5d6e";
const OLD: status.Status = { ...OURS, name: "old", message: "old" };

/**
 * Opens a client on a Core that streams the frames before it answers a write. With
 * read, a fetch that read the Core before the write lands after the frames.
 */
const openClient = async (frames: framer.Frame[], read?: status.Status) => {
  const { cache, push } = createStreamedCache();
  const send = vi.fn(async (endpoint: string) => {
    await statuses.store.track(async (since) => {
      for (const frame of frames) await push(frame);
      if (read != null) statuses.store.ingest([read], { mode: "set", since });
    });
    if (endpoint === "/batch") return { responses: [{}, {}] };
    return { statuses: [OURS], actions: [] };
  });
  const unary = { send: send as never, use: vi.fn() };
  const statuses = new status.Client({ unary, cache });
  await cache.ensureStreaming();
  return {
    statuses,
    batch: new batch.Client(unary),
    getCached: () => statuses.watch(KEY).getCached(),
  };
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

    it("should keep a later delete of another client", async () => {
      const { statuses, getCached } = await openClient([setFrame(OURS), deleteFrame]);
      statuses.store.set(OLD);
      await statuses.rename(KEY, "ours");
      expectDeleted(getCached());
    });

    it("should replace an older read that lands before the answer", async () => {
      const { statuses, getCached } = await openClient([], OLD);
      statuses.store.set(OLD);
      await statuses.rename(KEY, "ours");
      expect(expectLive(getCached()).name).toBe("ours");
    });
  });

  describe("delete", () => {
    it("should keep a status that another client sets after the delete", async () => {
      const { statuses, getCached } = await openClient([deleteFrame, setFrame(THEIRS)]);
      statuses.store.set(OURS);
      await statuses.delete(KEY);
      expect(expectLive(getCached()).message).toBe("theirs");
    });
  });

  describe("requests in a batch", () => {
    const requests = (statuses: status.Client) => [
      statuses.setRequest(OURS),
      statuses.setLabelsRequest(KEY, [LABEL]),
    ];

    it("should all replace an older read that lands before the answer", async () => {
      const { statuses, batch, getCached } = await openClient([], OLD);
      statuses.store.set(OLD);
      await batch.send(requests(statuses));
      const { message, labels } = expectLive(getCached());
      expect({ message, labels }).toEqual({ message: "ours", labels: [LABEL] });
    });

    it("should keep a later set of another client", async () => {
      const { statuses, batch, getCached } = await openClient([
        setFrame(OURS),
        setFrame(THEIRS),
      ]);
      await batch.send(requests(statuses));
      const { message, labels } = expectLive(getCached());
      expect({ message, labels }).toEqual({ message: "theirs", labels: [] });
    });

    it("should keep a later delete of another client", async () => {
      const { statuses, batch, getCached } = await openClient([
        setFrame(OURS),
        deleteFrame,
      ]);
      await batch.send(requests(statuses));
      expectDeleted(getCached());
    });

    it("should keep a status that another client sets after the delete", async () => {
      const { cache, push } = createStreamedCache();
      const unary = {
        use: vi.fn(),
        send: vi.fn(async () => {
          await push(deleteFrame);
          await push(setFrame(THEIRS));
          return { responses: [{}] };
        }) as never,
      };
      const statuses = new status.Client({ unary, cache });
      await cache.ensureStreaming();
      statuses.store.set(OURS);
      await new batch.Client(unary).send([
        {
          endpoint: "/status/delete",
          payload: { keys: [KEY] },
          table: statuses.store,
          apply: () => statuses.store.delete([KEY]),
        },
      ]);
      expect(expectLive(statuses.watch(KEY).getCached()).message).toBe("theirs");
    });
  });
});
