// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { auth } from "@/auth";
import { AuthError, BusyError, Unreachable, ValidationError } from "@/index";
import {
  createTestAuthClient,
  createTestClient,
  newVirtualChannel,
  TEST_CREDENTIALS,
} from "@/testutil";

const FAST = {
  retryBaseInterval: TimeSpan.milliseconds(1),
  retryMaxInterval: TimeSpan.milliseconds(4),
};

const NO_PASSWORD = { username: undefined, password: undefined };

const createKey = async (lifetime: TimeSpan) => {
  const { apiKeys } = createTestClient().auth;
  const created = await apiKeys.create({ name: "renewed", expiry: lifetime });
  onTestFinished(async () => await apiKeys.delete(created.key.key));
  return created;
};

// A save that records its tokens.
const createSave = () => {
  const tokens: string[] = [];
  const save = vi.fn((token: string) => {
    tokens.push(token);
  });
  return { tokens, save };
};

describe("APIKeyRenewer", () => {
  it("should keep a stream open past the first expiry, and wait out half of each new lifetime", async () => {
    const lifetime = TimeSpan.seconds(4);
    const { token, key } = await createKey(lifetime);
    const admin = createTestClient();
    const ch = await newVirtualChannel(admin);
    const saves: { at: TimeStamp; token: string }[] = [];
    const keyed = createTestClient({
      ...NO_PASSWORD,
      apiKey: token,
      apiKeyRenewLead: 0.5,
      saveAPIKey: (token) => {
        saves.push({ at: TimeStamp.now(), token });
      },
    });
    const streamer = await keyed.openStreamer(ch.key);
    const writer = await admin.openWriter({ channels: ch.key });
    let sent = 0;
    while (saves.length < 3 || !TimeStamp.now().after(key.expires)) {
      sent++;
      await writer.write(ch.key, new Float64Array([sent]));
      const frame = await streamer.read();
      expect(frame.get(ch.key).at(-1)).toEqual(sent);
    }
    await writer.close();
    streamer.close();
    await keyed.close();
    expect(saves[0].at.span(saves[2].at).greaterThan(lifetime.mult(0.75))).toBe(true);
    const { token: last } = saves[saves.length - 1];
    await createTestAuthClient({ apiKey: last }).sessions.retrieve();
  });

  it("should keep the old token in use while the save fails, and save again", async () => {
    const { token } = await createKey(TimeSpan.seconds(20));
    const keyed = createTestAuthClient({ apiKey: token });
    const { promise: saved, resolve } = Promise.withResolvers<string>();
    const onWarning = vi.fn();
    // The error of a request that the save sends must not end the renewal.
    const failures = [new Error("disk full"), new AuthError("refused")];
    const renewer = new auth.APIKeyRenewer(keyed, {
      ...FAST,
      renewLead: 0.99,
      onWarning,
      save: async (next) => {
        // The Core refuses the old token after the first login with the new one.
        await createTestAuthClient({ apiKey: token }).sessions.retrieve();
        const failure = failures.shift();
        if (failure != null) throw failure;
        resolve(next);
      },
    });
    renewer.start();
    const next = await saved;
    await renewer.stop();
    expect(onWarning.mock.calls.map(([m]) => m)).toEqual([
      expect.stringContaining("disk full"),
      expect.stringContaining("refused"),
    ]);
    await createTestAuthClient({ apiKey: next }).sessions.retrieve();
  });

  it("should stop between two tries of a save, and leave the old token working", async () => {
    const { token } = await createKey(TimeSpan.seconds(20));
    const keyed = createTestAuthClient({ apiKey: token });
    const { promise: tried, resolve } = Promise.withResolvers<void>();
    const renewer = new auth.APIKeyRenewer(keyed, {
      renewLead: 0.99,
      onWarning: () => {},
      save: () => {
        resolve();
        throw new Error("disk full");
      },
    });
    renewer.start();
    await tried;
    await renewer.stop();
    await createTestAuthClient({ apiKey: token }).sessions.retrieve();
  });

  it("should warn before the expiry when the client has no save", async () => {
    const { token, key } = await createKey(TimeSpan.seconds(20));
    const { promise: warning, resolve } = Promise.withResolvers<string>();
    const keyed = createTestClient({
      ...NO_PASSWORD,
      apiKey: token,
      apiKeyRenewLead: 0.99,
      onWarning: resolve,
    });
    await expect(warning).resolves.toContain(`expires at ${key.expires.toString()}`);
    await keyed.close();
    await createTestAuthClient({ apiKey: token }).sessions.retrieve();
  });

  it("should say how to use the next key when Synnax Desktop gave this one", async () => {
    const { token } = await createKey(TimeSpan.seconds(20));
    const keyed = createTestAuthClient({ loadAPIKey: async () => token });
    // The client loads the key at its first login.
    await keyed.sessions.retrieve();
    const { promise: warning, resolve } = Promise.withResolvers<string>();
    new auth.APIKeyRenewer(keyed, { renewLead: 0.99, onWarning: resolve }).start();
    const message = await warning;
    expect(message).toContain("create the client again");
    expect(message).not.toContain("save-api-key");
  });

  it("should warn and stop when the Core refuses the key", async () => {
    const { token, key } = await createKey(TimeSpan.days(1));
    await createTestClient().auth.apiKeys.delete(key.key);
    const { promise: warning, resolve } = Promise.withResolvers<string>();
    const keyed = createTestAuthClient({ apiKey: token });
    new auth.APIKeyRenewer(keyed, { onWarning: resolve }).start();
    await expect(warning).resolves.toContain("the Core refused the key");
  });

  it("should let the save close the client", async () => {
    const { token } = await createKey(TimeSpan.seconds(20));
    const { promise: closed, resolve } = Promise.withResolvers<string>();
    const keyed = createTestClient({
      ...NO_PASSWORD,
      apiKey: token,
      apiKeyRenewLead: 0.95,
      saveAPIKey: async (next) => {
        await keyed.close();
        resolve(next);
      },
    });
    await createTestAuthClient({ apiKey: await closed }).sessions.retrieve();
  });

  describe("answers that a live Core does not give on request", () => {
    const TOKEN = `syk_${"A".repeat(64)}`;

    const createAPIKey = (
      expires: TimeStamp,
      rotated: TimeStamp = TimeStamp.now(),
    ): auth.apiKey.APIKey => ({
      key: auth.apiKey.keyOf(TOKEN),
      subject: { type: "user", key: uuid.create() },
      name: "mock",
      created: rotated,
      expires,
      rotated,
    });

    // Answers each request with the next answer, and fails it with an Error.
    const createAuth = (answers: unknown[]): auth.Client => {
      const unary: UnaryClient = {
        use: () => {},
        send: async (_, __, ___, resZ) => {
          const answer = answers.shift();
          if (answer instanceof Error) throw answer;
          return resZ.parse(answer);
        },
      };
      return new auth.Client(unary, { apiKey: TOKEN });
    };

    it("should try again when the Core is not reached, is busy, or leaves out the key", async () => {
      const { save, tokens } = createSave();
      const onWarning = vi.fn();
      const answers = [
        { keys: [] },
        { keys: [createAPIKey(TimeStamp.now())] },
        new Unreachable(),
        new BusyError("busy"),
        { token: "syk_new", key: createAPIKey(TimeStamp.MAX) },
      ];
      const renewer = new auth.APIKeyRenewer(createAuth(answers), {
        ...FAST,
        save,
        onWarning,
      });
      renewer.start();
      await vi.waitFor(() => expect(tokens).toEqual(["syk_new"]));
      await renewer.stop();
      expect(onWarning).toHaveBeenCalledTimes(3);
      expect(answers).toEqual([]);
    });

    it.each([
      { clock: "ahead", skew: TimeSpan.hours(1) },
      { clock: "behind", skew: TimeSpan.hours(-1) },
    ])(
      "should renew at the lead by the clock of the Core when the host is $clock",
      async ({ skew }) => {
        const rotated = TimeStamp.now().sub(skew);
        const key = createAPIKey(rotated.add(TimeSpan.milliseconds(600)), rotated);
        const { promise: saved, resolve } = Promise.withResolvers<TimeStamp>();
        const answers = [
          { keys: [key] },
          { keys: [key] },
          { token: "syk_new", key: createAPIKey(TimeStamp.MAX) },
        ];
        const renewer = new auth.APIKeyRenewer(createAuth(answers), {
          renewLead: 0.5,
          clockSkew: () => skew,
          save: () => resolve(TimeStamp.now().sub(skew)),
          onWarning: () => {},
        });
        renewer.start();
        const at = await saved;
        await renewer.stop();
        expect(at.before(rotated.add(TimeSpan.milliseconds(300)))).toBe(false);
        expect(answers).toEqual([]);
      },
    );

    it("should measure the lifetime from the last rotation, not from the creation", async () => {
      const rotated = TimeStamp.now();
      const key = {
        ...createAPIKey(rotated.add(TimeSpan.milliseconds(600)), rotated),
        created: rotated.sub(TimeSpan.days(1)),
      };
      const { promise: saved, resolve } = Promise.withResolvers<TimeStamp>();
      const answers = [
        { keys: [key] },
        { keys: [key] },
        { token: "syk_new", key: createAPIKey(TimeStamp.MAX) },
      ];
      const renewer = new auth.APIKeyRenewer(createAuth(answers), {
        ...FAST,
        renewLead: 0.5,
        save: () => resolve(TimeStamp.now()),
        onWarning: () => {},
      });
      renewer.start();
      const at = await saved;
      await renewer.stop();
      expect(at.before(rotated.add(TimeSpan.milliseconds(300)))).toBe(false);
      expect(answers).toEqual([]);
    });

    it("should not warn when another client renewed the key during the wait", async () => {
      const onWarning = vi.fn();
      const soon = TimeStamp.now().add(TimeSpan.milliseconds(100));
      const answers = [
        { keys: [createAPIKey(soon)] },
        { keys: [createAPIKey(TimeStamp.MAX)] },
      ];
      const renewer = new auth.APIKeyRenewer(createAuth(answers), { onWarning });
      renewer.start();
      await vi.waitFor(() => expect(answers).toEqual([]));
      await renewer.stop();
      expect(onWarning).not.toHaveBeenCalled();
    });

    it("should stop when new credentials replace the key", async () => {
      const { save } = createSave();
      const answers = [{ keys: [createAPIKey(TimeStamp.now())] }];
      const client = createAuth(answers);
      const onWarning = vi.fn(() => client.setCredentials(TEST_CREDENTIALS));
      answers.push(new Unreachable() as never);
      const renewer = new auth.APIKeyRenewer(client, { ...FAST, save, onWarning });
      renewer.start();
      await vi.waitFor(() => expect(onWarning).toHaveBeenCalledOnce());
      await renewer.stop();
      expect(save).not.toHaveBeenCalled();
    });
  });

  it("should send nothing for a client that logged in with a password", async () => {
    const onWarning = vi.fn();
    const owner = createTestAuthClient({ credentials: TEST_CREDENTIALS });
    const renewer = new auth.APIKeyRenewer(owner, { onWarning });
    renewer.start();
    await renewer.stop();
    expect(owner.authenticated).toBe(false);
    expect(onWarning).not.toHaveBeenCalled();
  });

  it("should refuse a save without the API key", () => {
    expect(() => createTestClient({ ...NO_PASSWORD, saveAPIKey: () => {} })).toThrow(
      ValidationError,
    );
  });

  it.each([0, 1, -0.5, NaN])("should refuse a renew lead of %s", (apiKeyRenewLead) => {
    expect(() => createTestClient({ apiKeyRenewLead })).toThrow("apiKeyRenewLead");
  });

  it("should keep the old token when the save of a rotation fails", async () => {
    const { token } = await createKey(TimeSpan.days(1));
    const keyed = createTestAuthClient({ apiKey: token });
    const failure = new Error("disk full");
    await expect(
      keyed.rotateAPIKey(async () => await Promise.reject(failure)),
    ).rejects.toThrow("disk full");
    await keyed.sessions.delete(keyed.session?.key ?? "");
    await keyed.sessions.retrieve();
    await createTestAuthClient({ apiKey: token }).sessions.retrieve();
  });
});
