// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Series } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { connection } from "@/connection";
import { framer } from "@/framer";
import { AccessDeniedError, InvalidLicenseError } from "@/index";
import { label } from "@/label";
import { license } from "@/license";
import { query } from "@/query";
import {
  createStreamedCache,
  createTestClient,
  createTestClientWithPolicy,
} from "@/testutil";

const client = createTestClient();

const ACTIVATED: license.Info = { state: "ok", warning: "", fingerprint: ["a"] };

/** A license client whose Core answers every request with info, or through send. */
const createClient = (
  info: license.Info,
  send = vi.fn().mockResolvedValue(info),
  cache = new query.Cache({ openStreamer: null }),
): license.Client =>
  new license.Client({
    unary: { send, use: vi.fn() },
    connection: {
      status: connection.DEFAULT_STATUS,
      onChange: () => () => {},
      retryNow: vi.fn(),
    },
    cache,
  });

describe("license", () => {
  it("should retrieve the Core's license state", async () => {
    const info = await client.license.retrieve();
    for (const hash of info.fingerprint) expect(hash).toMatch(/^(2:)?[0-9a-f]{64}$/);
    const pbkdf2 = info.fingerprint.filter((h) => h.startsWith("2:"));
    expect(pbkdf2).toHaveLength(info.fingerprint.length - pbkdf2.length);
    expect(info.license == null).toBe(info.state === "missing");
  });

  it("should keep the license when deactivating a key the Core does not hold", async () => {
    const before = await client.license.retrieve();
    const after = await client.license.deactivate(
      "8f0f3c52-4c6a-4d6c-9a33-2e4b6a1f7d10",
    );
    expect(after.state).toBe(before.state);
  });

  it("should reject a license key that cannot be verified", async () => {
    await expect(client.license.activate("not-a-license-key")).rejects.toThrow(
      InvalidLicenseError,
    );
  });

  describe("cache", () => {
    it("should cache nothing before the first read", () => {
      expect(createClient(ACTIVATED).watch().getCached()).toBeUndefined();
    });

    it("should cache the license a read returns", async () => {
      const licenses = createClient(ACTIVATED);
      const info = await licenses.retrieve();
      expect(info).toEqual(ACTIVATED);
      expect(licenses.watch().getCached()).toEqual(ACTIVATED);
    });

    it("should cache an activated license", async () => {
      const licenses = createClient(ACTIVATED);
      await licenses.activate("key");
      expect(licenses.watch().getCached()).toEqual(ACTIVATED);
    });

    it("should keep a license activated while the first read is in flight", async () => {
      const { promise: read, resolve: land } = Promise.withResolvers<license.Info>();
      const send = vi.fn().mockReturnValueOnce(read).mockResolvedValue(ACTIVATED);
      const licenses = createClient(ACTIVATED, send);
      const retrieved = licenses.retrieve();
      await expect.poll(() => send.mock.calls.length).toBe(1);
      await licenses.activate("key");
      land({ state: "missing", warning: "", fingerprint: ["a"] });
      await retrieved;
      expect(licenses.watch().getCached()).toEqual(ACTIVATED);
    });

    it("should cache the state a deactivation returns", async () => {
      const missing: license.Info = {
        state: "missing",
        warning: "",
        fingerprint: ["a"],
      };
      const licenses = createClient(missing);
      await licenses.deactivate("8f0f3c52-4c6a-4d6c-9a33-2e4b6a1f7d10");
      expect(licenses.watch().getCached()).toEqual(missing);
    });

    it.each(["activate", "deactivate"] as const)(
      "should keep a later license that another client sets before %s returns",
      async (method) => {
        const theirs: license.Info = { ...ACTIVATED, warning: "expires soon" };
        const { cache, push } = createStreamedCache();
        const send = vi.fn().mockResolvedValue(ACTIVATED);
        const licenses = createClient(ACTIVATED, send, cache);
        await cache.ensureStreaming();
        await licenses.retrieve();
        const cached = () => licenses.watch().getCached();
        send.mockImplementation(async (target: string) => {
          if (target === license.RETRIEVE_ENDPOINT) return theirs;
          await push(
            new framer.Frame({
              [license.SET_CHANNEL_NAME]: new Series([license.RESOURCE_ID.key]),
            }),
          );
          await expect.poll(cached).toEqual(theirs);
          return ACTIVATED;
        });
        await licenses[method]("8f0f3c52-4c6a-4d6c-9a33-2e4b6a1f7d10");
        await expect.poll(cached).toEqual(theirs);
      },
    );

    it("should notify subscribers of an activated license", async () => {
      const licenses = createClient(ACTIVATED);
      const handler = vi.fn();
      const disconnect = licenses.watch().onChange(handler);
      await licenses.activate("key");
      expect(handler).toHaveBeenCalledWith(ACTIVATED);
      disconnect();
    });
  });

  describe("access", () => {
    it("should read the license with a retrieve grant on its ID", async () => {
      const granted = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [license.RESOURCE_ID],
        actions: ["retrieve"],
      });
      await expect(granted.license.retrieve()).resolves.toEqual(
        await client.license.retrieve(),
      );
    });

    it("should deny the license without a grant on its ID", async () => {
      const denied = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [label.TYPE_RESOURCE_ID],
        actions: ["retrieve"],
      });
      await expect(denied.license.retrieve()).rejects.toThrow(AccessDeniedError);
    });
  });
});
