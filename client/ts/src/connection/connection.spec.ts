// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type Context,
  Interrupted,
  KeyExchangeRefused,
  type Middleware,
  NoTLS,
  REQUEST_SIZE_LIMIT,
  RequiresTLS,
  Timeout,
  type UnaryClient,
  unaryWithBreaker,
  Unreachable,
  UntrustedCertificate,
} from "@synnaxlabs/freighter";
import { type breaker, observe, sleep, TimeSpan, TimeStamp, url } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

import { auth } from "@/auth";
import { connection } from "@/connection";
import { lifecycle } from "@/connection/lifecycle";
import {
  AccessDeniedError,
  APIKeyUnavailableError,
  AuthError,
  BusyError,
  DisconnectedError,
  ExpiredLicenseError,
  InProgressError,
  InvalidCredentialsError,
  LinkDownError,
  LinkReleaseError,
  MissingCredentialsError,
  MissingLicenseError,
  SessionEndedError,
  ValidationError,
} from "@/index";
import { license } from "@/license";
import { query } from "@/query";
import { TEST_CREDENTIALS, testClientParams } from "@/testutil";
import { Transport } from "@/transport";

const liveUnary = (): UnaryClient => {
  const transport = new Transport({
    url: new url.URL({
      host: testClientParams().host,
      port: Number(testClientParams().port),
    }),
    insecure: true,
  });
  const client = new auth.Client(transport.unary, { credentials: TEST_CREDENTIALS });
  transport.use(client.middleware());
  return transport.unary;
};

const mockUnary = (nodeTime: () => TimeStamp): UnaryClient => ({
  send: vi.fn().mockImplementation(async () => ({
    clusterKey: "test-cluster",
    nodeVersion: __VERSION__,
    nodeTime: nodeTime(),
    license: "ok",
  })),
  use: vi.fn(),
});

const failingUnary = (): UnaryClient => ({
  send: vi.fn().mockRejectedValue(new Unreachable({ message: "server down" })),
  use: vi.fn(),
});

interface ScriptedUnary extends UnaryClient {
  /** Marks the cluster unreachable (or reachable again) for later checks. */
  setFailing: (failing: boolean) => void;
  /** Changes the cluster key answered by later checks. */
  setClusterKey: (key: string) => void;
  /** Changes the license state answered by later checks. */
  setLicense: (state: license.State) => void;
  /** Changes how far this host's clock appears ahead of the cluster's. */
  setSkew: (skew: TimeSpan) => void;
}

/** A unary whose reachability and cluster identity change mid-test. */
const createScriptedUnary = ({
  clusterKey = "test-cluster",
  failing = false,
  license = "ok",
}: {
  clusterKey?: string;
  failing?: boolean;
  license?: license.State;
} = {}): ScriptedUnary => {
  let key = clusterKey;
  let down = failing;
  let state = license;
  let skew = TimeSpan.ZERO;
  return {
    send: vi.fn().mockImplementation(async () => {
      if (down) throw new Unreachable({ message: "server down" });
      return {
        clusterKey: key,
        nodeVersion: __VERSION__,
        nodeTime: TimeStamp.now().sub(skew),
        license: state,
      };
    }),
    use: vi.fn(),
    setFailing: (next) => (down = next),
    setClusterKey: (next) => (key = next),
    setLicense: (next) => (state = next),
    setSkew: (next) => (skew = next),
  };
};

/** A release client version on a newer minor than the 0.60 Core. */
const CLIENT_061 = "0.61.0";

interface Core060 {
  /** Whether the Core was upgraded to {@link CLIENT_061}. */
  upgraded: boolean;
  /** Whether the Core stopped answering. */
  down?: boolean;
}

/**
 * A Core 0.60 that answers a login and a check with the shapes it sends. Responses
 * parse after the middleware runs, as in an HTTP client. Once `core.upgraded` is set,
 * it answers checks as a Core of {@link CLIENT_061}.
 */
const createCore060Unary = (core: Core060 = { upgraded: false }): UnaryClient => {
  const responses: Record<string, unknown> = {
    "/auth/session/create": {
      token: "token",
      session: {
        key: "6f9619ff-8b86-4011-b42d-00cf4fc964ff",
        subject: { type: "user", key: "7f9619ff-8b86-4011-b42d-00cf4fc964ff" },
        credential: "8f9619ff-8b86-4011-b42d-00cf4fc964ff",
        lastActive: TimeStamp.now().valueOf(),
      },
      user: {
        key: "7f9619ff-8b86-4011-b42d-00cf4fc964ff",
        username: "synnax",
        firstName: "",
        lastName: "",
        rootUser: true,
      },
    },
    "/connectivity/check": {
      clusterKey: "core-060",
      nodeVersion: "0.60.1",
      nodeKey: 1,
      nodeTime: TimeStamp.now().valueOf(),
      license: "ok",
    },
  };
  const middleware: Middleware[] = [];
  const run = async (ctx: Context, i: number): Promise<Context> =>
    i === middleware.length
      ? ctx
      : await middleware[i](ctx, async (next) => await run(next, i + 1));
  return {
    use: (...mw) => middleware.push(...mw),
    send: async (target, _req, _reqZ, resZ, params = {}) => {
      if (core.down === true) throw new Unreachable({ message: "server down" });
      if (core.upgraded)
        return resZ.parse({
          ...(responses["/connectivity/check"] as object),
          nodeVersion: CLIENT_061,
          nodeTime: TimeStamp.now().valueOf(),
        });
      await run({ target, role: "client", protocol: "http", params }, 0);
      return resZ.parse(responses[target]);
    },
  };
};

const POLL = { timeout: 10_000, interval: 1 };

const FAST_RETRY: breaker.Config = { baseInterval: TimeSpan.milliseconds(1), scale: 1 };

const createConfig = (
  overrides: Partial<connection.Config> = {},
): connection.Config => ({
  clientVersion: __VERSION__,
  name: "test-cluster",
  escalateAfter: 4,
  clockSkewThreshold: TimeSpan.seconds(1),
  requiresStream: false,
  ...overrides,
});

const createInfo = (overrides: Partial<connection.Info> = {}): connection.Info => ({
  clusterKey: "test-cluster",
  nodeVersion: __VERSION__,
  nodeKey: 1,
  clockSkew: TimeSpan.ZERO,
  roundTrip: TimeSpan.ZERO,
  license: "ok",
  ...overrides,
});

/** Folds events over an initial status, mirroring the client's dispatch. */
const apply = (
  config: connection.Config,
  ...events: lifecycle.Event[]
): connection.Status =>
  events.reduce(
    (status, event) => lifecycle.reduce(status, event, config),
    lifecycle.createInitialStatus(config),
  );

/** Reads the error reason, or undefined when the status is not an error. */
const reasonOf = (status: connection.Status): connection.Reason | undefined =>
  status.variant === "error" ? status.details.reason : undefined;

const createClient = (
  unary: UnaryClient,
  overrides: Partial<connection.ClientParams> = {},
  retry: breaker.Config = FAST_RETRY,
  heartbeatInterval: TimeSpan = TimeSpan.milliseconds(20),
): connection.Client =>
  new connection.Client({
    unary,
    address: "localhost:9090",
    name: "test-cluster",
    retry,
    heartbeatInterval,
    ...overrides,
  });

const untilStatus = async (
  client: connection.Client,
  predicate: (status: connection.Status) => boolean,
): Promise<connection.Status> =>
  await observe.until(client, () => client.status, predicate);

describe("connection", () => {
  describe("version compatibility", () => {
    // A Core built without an injected version reports 0.0.0, which pairs with
    // anything, so the mismatch cases carry their own node version.
    it("should adjust status if the server is too old", () => {
      const config = createConfig({ clientVersion: "50000.0.0" });
      const info = createInfo({ nodeVersion: "1.0.0" });
      const status = apply(config, { type: "check.success", info });
      expect(status.details.clientServerCompatible).toBe(false);
      expect(status.details.clientVersion).toBe("50000.0.0");
    });

    it("should adjust status if the server is too new", () => {
      const config = createConfig({ clientVersion: "0.1.0" });
      const info = createInfo({ nodeVersion: "1.0.0" });
      const status = apply(config, { type: "check.success", info });
      expect(status.details.clientServerCompatible).toBe(false);
    });

    it.each([
      ["a check that succeeds", undefined],
      ["a check that fails", new Error("cannot parse")],
    ])("should take a Core version that is not valid as too old in %s", (_, error) => {
      const config = createConfig({ clientVersion: "0.63.0" });
      const info = createInfo({ nodeVersion: "latest" });
      const status = apply(
        config,
        error == null
          ? { type: "check.success", info }
          : { type: "check.failure", error, attempt: 1, info },
      );
      expect(status.details.clientServerCompatible).toBe(false);
      expect(reasonOf(status)).toBe(error == null ? undefined : "incompatible");
    });

    it("should send one warning about an incompatible Core to onWarning", async () => {
      const onWarning = vi.fn();
      const unary: UnaryClient = {
        send: vi.fn().mockImplementation(async () => ({
          clusterKey: "test-cluster",
          nodeVersion: "1.0.0",
          nodeTime: TimeStamp.now(),
          license: "ok",
        })),
        use: vi.fn(),
      };
      const client = createClient(unary, { clientVersion: "50000.0.0", onWarning });
      await expect
        .poll(() => client.status.details.clientServerCompatible, POLL)
        .toBe(false);
      await client.close();
      expect(onWarning).toHaveBeenCalledOnce();
      expect(onWarning).toHaveBeenCalledWith(expect.stringContaining("is too old"));
    });

    it("should treat a Core on another patch as compatible", () => {
      const config = createConfig({ clientVersion: "1.2.0" });
      const info = createInfo({ nodeVersion: "1.2.3" });
      const status = apply(config, { type: "check.success", info });
      expect(status.details.clientServerCompatible).toBe(true);
    });

    it("should treat a 0.0 build on either side as compatible", () => {
      const config = createConfig({ clientVersion: "0.0.0" });
      const info = createInfo({ nodeVersion: "50000.0.0" });
      let status = apply(config, { type: "check.success", info });
      expect(status.details.clientServerCompatible).toBe(true);
      status = apply(createConfig({ clientVersion: "50000.0.0" }), {
        type: "check.success",
        info: { ...info, nodeVersion: "0.0.0-abc1234" },
      });
      expect(status.details.clientServerCompatible).toBe(true);
    });
  });

  describe("check", () => {
    it("should return a success status against a live cluster", async () => {
      const status = await connection.check({
        host: testClientParams().host,
        port: testClientParams().port,
        insecure: true,
        name: "test-cluster",
      });
      expect(status.variant).toEqual("success");
      expect(status.details.authenticated).toBe(true);
      expect(z.validate(z.uuid(), status.details.clusterKey)).toBe(true);
    });

    it("should include the client version in the check", async () => {
      const status = await connection.check({
        host: testClientParams().host,
        port: testClientParams().port,
        insecure: true,
      });
      expect(status.details.clientVersion).toBe(__VERSION__);
      expect(status.details.clientServerCompatible).toBe(true);
    });

    it("should return an error status against an unreachable host", async () => {
      const status = await connection.check({
        host: "invalid-host-that-does-not-exist",
        port: 9999,
      });
      expect(status.variant).toEqual("error");
      expect(reasonOf(status)).toEqual("unreachable");
    });

    it("should return an error status against a dead port", async () => {
      const status = await connection.check({
        host: testClientParams().host,
        port: 9999,
        insecure: true,
      });
      expect(status.variant).toEqual("error");
    });

    it("should use TLS when insecure is left out", async () => {
      const { host, port } = testClientParams();
      const status = await connection.check({ host, port });
      expect(status.variant).toEqual("error");
    });

    it.each([
      ["alone", { secure: false }],
      ["next to an agreeing insecure", { insecure: true, secure: false }],
    ])("should read the deprecated secure %s as its inverse", async (_, tls) => {
      const { host, port } = testClientParams();
      const status = await connection.check({ host, port, ...tls });
      expect(status.variant).toEqual("success");
    });

    it("should not warn about the deprecated secure on repeated checks", async () => {
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      const { host, port } = testClientParams();
      const tls = { secure: false };
      for (let i = 0; i < 3; i++)
        expect((await connection.check({ host, port, ...tls })).variant).toEqual(
          "success",
        );
      expect(warn).not.toHaveBeenCalled();
      warn.mockRestore();
    });

    it("should return an error status when insecure and the deprecated secure disagree", async () => {
      const { host, port } = testClientParams();
      const tls = { insecure: true, secure: true };
      const status = await connection.check({ host, port, ...tls });
      expect(status.variant).toEqual("error");
      expect(status.description).toContain("Insecure and secure disagree");
      expect(ValidationError.matches(status.details.error)).toBe(true);
    });
  });

  describe("clock skew", () => {
    it("should detect and warn about clock skew exceeding threshold", async () => {
      const onWarning = vi.fn();
      const unary = mockUnary(() => TimeStamp.now().add(TimeSpan.hours(1)));
      const client = createClient(unary, {
        clockSkewThreshold: TimeSpan.seconds(1),
        onWarning,
      });
      const status = await client.connect(TimeSpan.seconds(5));
      expect(status.details.clockSkewExceeded).toBe(true);
      expect(status.details.clockSkew.valueOf()).not.toBe(0n);
      await client.close();
      expect(onWarning).toHaveBeenCalledWith(
        expect.stringContaining("excessive clock skew"),
      );
    });

    it("should send warnings to console.warn by default", async () => {
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      onTestFinished(() => warn.mockRestore());
      const unary = mockUnary(() => TimeStamp.now().add(TimeSpan.hours(1)));
      const client = createClient(unary, { clockSkewThreshold: TimeSpan.seconds(1) });
      await client.connect(TimeSpan.seconds(5));
      await client.close();
      expect(warn).toHaveBeenCalledWith(
        expect.stringContaining("excessive clock skew"),
      );
    });

    it("should not log to the console when onWarning is set", async () => {
      const warn = vi.spyOn(console, "warn");
      const info = vi.spyOn(console, "info");
      onTestFinished(() => {
        warn.mockRestore();
        info.mockRestore();
      });
      const unary = mockUnary(() => TimeStamp.now().add(TimeSpan.hours(1)));
      const client = createClient(unary, {
        clockSkewThreshold: TimeSpan.seconds(1),
        onWarning: () => {},
      });
      await client.connect(TimeSpan.seconds(5));
      await client.close();
      expect(warn).not.toHaveBeenCalled();
      expect(info).not.toHaveBeenCalled();
    });

    it("should send an error that onWarning throws to onInternalError", async () => {
      const onInternalError = vi.fn();
      const unary = mockUnary(() => TimeStamp.now().add(TimeSpan.hours(1)));
      const client = createClient(unary, {
        clockSkewThreshold: TimeSpan.seconds(1),
        onWarning: () => {
          throw new Error("logger closed");
        },
        onInternalError,
      });
      const variants: string[] = [];
      client.onChange(({ variant }) => variants.push(variant));
      await client.connect(TimeSpan.seconds(5));
      await client.close();
      expect(variants).not.toContain("error");
      expect(onInternalError).toHaveBeenCalledWith(
        new Error("onWarning failed", { cause: new Error("logger closed") }),
      );
    });

    const createSkewed = () => {
      const onWarning = vi.fn<(message: string) => void>();
      const unary = createScriptedUnary();
      const send = vi.mocked(unary.send);
      const client = createClient(unary, { onWarning });
      const warnings = (text: string): string[] =>
        onWarning.mock.calls.map(([m]) => m).filter((m) => m.includes(text));
      const skewWarnings = () => warnings("excessive clock skew").length;
      const syncNotices = () => warnings("back in sync").length;
      // checks run in sequence, so the second check sent after a change starts only
      // once the first has finished
      const passChecks = async (skew?: TimeSpan): Promise<void> => {
        if (skew != null) unary.setSkew(skew);
        const target = send.mock.calls.length + 2;
        await expect
          .poll(() => send.mock.calls.length, POLL)
          .toBeGreaterThanOrEqual(target);
      };
      const close = async (): Promise<void> => await client.close();
      return { skewWarnings, syncNotices, unary, client, passChecks, close };
    };

    it("should warn only when skew starts and log once when it ends", async () => {
      const { skewWarnings, syncNotices, passChecks, close } = createSkewed();
      await passChecks(TimeSpan.hours(1));
      await passChecks(TimeSpan.hours(2));
      await passChecks(TimeSpan.hours(3));
      expect(skewWarnings()).toBe(1);
      expect(syncNotices()).toBe(0);
      await passChecks(TimeSpan.ZERO);
      await passChecks();
      expect(syncNotices()).toBe(1);
      await passChecks(TimeSpan.hours(1));
      expect(skewWarnings()).toBe(2);
      await close();
    });

    it("should stay skewed until skew falls below half the threshold", async () => {
      const { skewWarnings, syncNotices, passChecks, close } = createSkewed();
      for (const ms of [1500, 900, 1100, 800, 650, 1050, 600])
        await passChecks(TimeSpan.milliseconds(ms));
      expect(skewWarnings()).toBe(1);
      expect(syncNotices()).toBe(0);
      await passChecks(TimeSpan.milliseconds(300));
      expect(syncNotices()).toBe(1);
      await close();
    });

    it("should warn again when a new Core answers with skew", async () => {
      const { skewWarnings, unary, passChecks, close } = createSkewed();
      await passChecks(TimeSpan.hours(1));
      expect(skewWarnings()).toBe(1);
      unary.setClusterKey("other");
      await passChecks();
      expect(skewWarnings()).toBe(2);
      await close();
    });

    it("should not warn again on a reconnect to the same Core", async () => {
      const { skewWarnings, syncNotices, unary, client, passChecks, close } =
        createSkewed();
      await passChecks(TimeSpan.hours(1));
      unary.setFailing(true);
      await expect.poll(() => client.status.variant, POLL).toEqual("error");
      unary.setFailing(false);
      await expect.poll(() => client.status.variant, POLL).toEqual("success");
      await passChecks();
      expect(client.status.details.clockSkewExceeded).toBe(true);
      expect(skewWarnings()).toBe(1);
      expect(syncNotices()).toBe(0);
      await close();
    });

    it("should not flag skew within threshold", async () => {
      const unary = mockUnary(() => TimeStamp.now());
      const client = createClient(unary, { clockSkewThreshold: TimeSpan.seconds(1) });
      const status = await client.connect(TimeSpan.seconds(5));
      expect(status.details.clockSkewExceeded).toBe(false);
      await client.close();
    });

    it("should not flag skew within half the round trip", () => {
      const config = createConfig({ clockSkewThreshold: TimeSpan.seconds(1) });
      const status = apply(config, {
        type: "check.success",
        info: createInfo({
          clockSkew: TimeSpan.milliseconds(-1500),
          roundTrip: TimeSpan.seconds(2),
        }),
      });
      expect(status.details.clockSkewExceeded).toBe(false);
    });

    it("should flag skew beyond half the round trip", () => {
      const config = createConfig({ clockSkewThreshold: TimeSpan.seconds(1) });
      const status = apply(config, {
        type: "check.success",
        info: createInfo({
          clockSkew: TimeSpan.milliseconds(-2500),
          roundTrip: TimeSpan.seconds(2),
        }),
      });
      expect(status.details.clockSkewExceeded).toBe(true);
    });

    /** Folds a check for each skew and round trip, both in milliseconds. */
    const applyChecks = (
      config: connection.Config,
      ...checks: [skew: number, roundTrip: number][]
    ): connection.StatusDetails =>
      apply(
        config,
        ...checks.map(([skew, roundTrip]): lifecycle.Event => ({
          type: "check.success",
          info: createInfo({
            clockSkew: TimeSpan.milliseconds(skew),
            roundTrip: TimeSpan.milliseconds(roundTrip),
          }),
        })),
      ).details;

    it("should keep the last skew after a stalled check", () => {
      const details = applyChecks(createConfig(), [20, 2], [9500, 19000]);
      expect(details.clockSkewExceeded).toBe(false);
      expect(details.clockSkew).toEqual(TimeSpan.milliseconds(20));
    });

    it("should report no skew when the first check stalls", () => {
      const details = applyChecks(createConfig(), [9500, 19000]);
      expect(details.clockSkewExceeded).toBe(false);
      expect(details.clockSkew).toEqual(TimeSpan.ZERO);
    });

    it("should keep excessive skew that a stalled check hides", () => {
      const details = applyChecks(createConfig(), [9600, 2], [100, 19000]);
      expect(details.clockSkewExceeded).toBe(true);
      expect(details.clockSkew).toEqual(TimeSpan.milliseconds(9600));
    });

    it("should clear the skew of a slow link when the clocks agree again", () => {
      const details = applyChecks(createConfig(), [3600000, 3000], [1200, 3000]);
      expect(details.clockSkewExceeded).toBe(false);
      expect(details.clockSkew).toEqual(TimeSpan.milliseconds(1200));
    });

    it("should flag and clear skew with a zero threshold", () => {
      const config = createConfig({ clockSkewThreshold: TimeSpan.ZERO });
      expect(applyChecks(config, [1, 4]).clockSkewExceeded).toBe(false);
      expect(applyChecks(config, [10, 4]).clockSkewExceeded).toBe(true);
      expect(applyChecks(config, [10, 4], [1, 4]).clockSkewExceeded).toBe(false);
    });
  });

  describe("reduce", () => {
    it("should start in loading", () => {
      const initial = lifecycle.createInitialStatus(createConfig());
      expect(initial.variant).toEqual("loading");
      expect(initial.message).toEqual("Connecting");
    });

    it("should track an in-flight check without moving the variant", () => {
      const config = createConfig({ escalateAfter: 1 });
      const error = new Unreachable({ message: "server down" });
      const parked = apply(config, { type: "check.failure", error, attempt: 1 });
      expect(parked.variant).toEqual("error");
      const checking = lifecycle.reduce(parked, { type: "check.started" }, config);
      expect(checking.variant).toEqual("error");
      expect(checking.details.checking).toBe(true);
      const failed = lifecycle.reduce(
        checking,
        { type: "check.failure", error, attempt: 2 },
        config,
      );
      expect(failed.details.checking).toBe(false);
      const succeeded = lifecycle.reduce(
        checking,
        { type: "check.success", info: createInfo() },
        config,
      );
      expect(succeeded.details.checking).toBe(false);
      expect(succeeded.variant).toEqual("success");
    });

    it("should reach success on a check when no stream is required", () => {
      const status = apply(createConfig({ name: "Lab Core" }), {
        type: "check.success",
        info: createInfo(),
      });
      expect(status.variant).toEqual("success");
      expect(status.name).toEqual("Lab Core");
      expect(status.message).toEqual("Connected");
      expect(status.details.clusterKey).toEqual("test-cluster");
    });

    it("should stay loading until the stream comes up when one is required", () => {
      const config = createConfig({ requiresStream: true });
      const checked = apply(config, { type: "check.success", info: createInfo() });
      expect(checked.variant).toEqual("loading");
      expect(checked.details.authenticated).toBe(true);
      const live = lifecycle.reduce(checked, { type: "stream.live" }, config);
      expect(live.variant).toEqual("success");
      expect(live.details.streamLive).toBe(true);
    });

    it("should lift error(unreachable) to reconnecting on check success with a dark stream", () => {
      const config = createConfig({ requiresStream: true, escalateAfter: 1 });
      const error = new Unreachable({ message: "server down" });
      const parked = apply(config, { type: "check.failure", error, attempt: 1 });
      expect(parked.variant).toEqual("error");
      // reachable again: the error must lift, or its short circuit starves
      // the stream reopen that success waits on
      const checked = lifecycle.reduce(
        parked,
        { type: "check.success", info: createInfo() },
        config,
      );
      expect(checked.variant).toEqual("loading");
      expect(checked.message).toEqual("Reconnecting");
      expect(reasonOf(checked)).toBeUndefined();
      const live = lifecycle.reduce(checked, { type: "stream.live" }, config);
      expect(live.variant).toEqual("success");
    });

    it("should escalate to error(unreachable) after the escalation budget", () => {
      const config = createConfig({ escalateAfter: 2 });
      const error = new Unreachable({ message: "server down" });
      const first = apply(config, { type: "check.failure", error, attempt: 1 });
      expect(first.variant).toEqual("loading");
      const second = lifecycle.reduce(
        first,
        { type: "check.failure", error, attempt: 2 },
        config,
      );
      expect(second.variant).toEqual("error");
      expect(reasonOf(second)).toEqual("unreachable");
    });

    it("should escalate when a finite retry budget exhausts", () => {
      const config = createConfig({ escalateAfter: 100 });
      const error = new Unreachable({ message: "server down" });
      const failed = apply(config, { type: "check.failure", error, attempt: 1 });
      const exhausted = lifecycle.reduce(failed, { type: "retry.exhausted" }, config);
      expect(exhausted.variant).toEqual("error");
      expect(exhausted.message).toEqual("Cannot reach Core");
      expect(exhausted.description).toEqual("Server down");
      expect(reasonOf(exhausted)).toEqual("unreachable");
      expect(exhausted.details.retry).toBeNull();
    });

    it("should transition success -> reconnecting on stream drop and back on reopen", () => {
      const config = createConfig({ requiresStream: true });
      const connected = apply(
        config,
        { type: "check.success", info: createInfo() },
        { type: "stream.live" },
      );
      expect(connected.variant).toEqual("success");
      const dropped = lifecycle.reduce(
        connected,
        { type: "stream.drop", error: new Error("socket died") },
        config,
      );
      expect(dropped.variant).toEqual("loading");
      expect(dropped.message).toEqual("Reconnecting");
      expect(dropped.details.streamLive).toBe(false);
      const reopened = lifecycle.reduce(dropped, { type: "stream.live" }, config);
      expect(reopened.variant).toEqual("success");
    });

    it("should settle on warning when the cluster denies the stream", () => {
      const config = createConfig({ requiresStream: true });
      const denied = apply(
        config,
        { type: "check.success", info: createInfo() },
        { type: "stream.denied" },
      );
      expect(denied.variant).toEqual("warning");
      expect(denied.message).toEqual("No live updates");
      expect(denied.description).toEqual(
        "This user cannot receive live updates, so lists and statuses do not change " +
          "on their own. Reload the window to see the latest data, and ask an Owner " +
          "for access to live updates.",
      );
      expect(denied.details.streamDenied).toBe(true);
      expect(denied.details.streamLive).toBe(false);
      // later checks must not drag the settled denial back into loading
      const checked = lifecycle.reduce(
        denied,
        { type: "check.success", info: createInfo() },
        config,
      );
      expect(checked.variant).toEqual("warning");
      expect(checked.details.streamDenied).toBe(true);
    });

    describe("a stream refused for the release of a linked Core", () => {
      const config = createConfig({ requiresStream: true });
      const error = new LinkReleaseError("Turbines runs 0.63.0. Update it.");
      const info = createInfo({ nodeVersion: "0.63.0" });
      const check: lifecycle.Event = { type: "check.success", info };
      const refused: lifecycle.Event = { type: "stream.denied", error };

      it.each([
        ["after the first check", [check, refused, check]],
        ["before the first check", [refused, check]],
      ])("should settle with what to do when it comes %s", (_, events) => {
        const { variant, message, description, details } = apply(config, ...events);
        expect(variant).toEqual("warning");
        expect(message).toEqual("No live updates");
        expect(description).toEqual("Turbines runs 0.63.0. Update it.");
        expect(details.streamDenied).toBe(true);
      });

      it("should try the stream again when the release changes", () => {
        const updated = createInfo({ nodeVersion: "0.64.0" });
        const { variant, description, details } = apply(config, check, refused, {
          type: "check.success",
          info: updated,
        });
        expect(variant).toEqual("loading");
        expect(description).toEqual("");
        expect(details.streamDenied).toBe(false);
        expect(details.error).toBeUndefined();
      });

      it("should try the stream again after the Core was away", () => {
        const down = new LinkDownError("Turbines is off");
        const away = apply(config, check, refused, {
          type: "check.failure",
          error: down,
          attempt: 1,
        });
        expect(away.details.streamDenied).toBe(false);
        expect(lifecycle.reduce(away, check, config).variant).toEqual("loading");
      });
    });

    it("should hold connecting on a denied stream until a check names the cluster", () => {
      const config = createConfig({ requiresStream: true });
      const denied = apply(config, { type: "stream.denied" });
      expect(denied.variant).toEqual("loading");
      expect(denied.message).toEqual("Connecting");
      expect(denied.details.streamDenied).toBe(true);
      const info = createInfo();
      const checked = lifecycle.reduce(denied, { type: "check.success", info }, config);
      expect(checked.variant).toEqual("warning");
      expect(checked.message).toEqual("No live updates");
      expect(checked.details.clusterKey).toEqual(info.clusterKey);
    });

    it("should reconnect when the Core stops answering a denied connection", () => {
      const config = createConfig({ requiresStream: true, escalateAfter: 2 });
      const denied = apply(
        config,
        { type: "check.success", info: createInfo() },
        { type: "stream.denied" },
      );
      const error = new Unreachable({ message: "server down" });
      const reconnecting = lifecycle.reduce(
        denied,
        { type: "check.failure", error, attempt: 1 },
        config,
      );
      expect(reconnecting.variant).toEqual("loading");
      expect(reconnecting.message).toEqual("Reconnecting");
      const unreachable = lifecycle.reduce(
        reconnecting,
        { type: "check.failure", error, attempt: 2 },
        config,
      );
      expect(unreachable.variant).toEqual("error");
      const recovered = lifecycle.reduce(
        unreachable,
        { type: "check.success", info: createInfo() },
        config,
      );
      expect(recovered.variant).toEqual("warning");
      expect(recovered.details.streamDenied).toBe(true);
    });

    it("should clear a denial when the stream comes up or credentials change", () => {
      const config = createConfig({ requiresStream: true });
      const denied = apply(
        config,
        { type: "check.success", info: createInfo() },
        { type: "stream.denied" },
      );
      const live = lifecycle.reduce(denied, { type: "stream.live" }, config);
      expect(live.variant).toEqual("success");
      expect(live.details.streamDenied).toBe(false);
      expect(live.description).toEqual("");
      const replaced = lifecycle.reduce(
        denied,
        { type: "credentials.replaced" },
        config,
      );
      expect(replaced.variant).toEqual("loading");
      expect(replaced.details.streamDenied).toBe(false);
    });

    it("should hold connecting on a live stream until the new credentials log in", () => {
      const config = createConfig({ requiresStream: true });
      const replaced = apply(
        config,
        { type: "check.success", info: createInfo() },
        { type: "credentials.replaced" },
      );
      expect(replaced.details.authenticated).toBe(false);
      const live = lifecycle.reduce(replaced, { type: "stream.live" }, config);
      expect(live.variant).toEqual("loading");
      expect(live.details.streamLive).toBe(true);
      const checked = lifecycle.reduce(
        live,
        { type: "check.success", info: createInfo() },
        config,
      );
      expect(checked.variant).toEqual("success");
    });

    it("should degrade to reconnecting when a heartbeat fails while connected", () => {
      const config = createConfig();
      const connected = apply(config, { type: "check.success", info: createInfo() });
      const degraded = lifecycle.reduce(
        connected,
        {
          type: "check.failure",
          error: new Unreachable({ message: "gone" }),
          attempt: 1,
        },
        config,
      );
      expect(degraded.variant).toEqual("loading");
      expect(degraded.message).toEqual("Reconnecting");
    });

    it("should enter error(auth) on auth failure and recover on new credentials", () => {
      const config = createConfig();
      const rejected = apply(config, {
        type: "auth.failure",
        error: new AuthError("invalid credentials"),
      });
      expect(rejected.variant).toEqual("error");
      expect(rejected.message).toEqual("Failed to authenticate");
      expect(rejected.description).toEqual("Invalid credentials");
      expect(reasonOf(rejected)).toEqual("auth");
      expect(rejected.details.authenticated).toBe(false);
      const retrying = lifecycle.reduce(rejected, { type: "retry.requested" }, config);
      expect(retrying.variant).toEqual("error");
      expect(reasonOf(retrying)).toEqual("auth");
      const replaced = lifecycle.reduce(
        rejected,
        { type: "credentials.replaced" },
        config,
      );
      expect(replaced.variant).toEqual("loading");
      expect(reasonOf(replaced)).toBeUndefined();
    });

    it("should come back up when a login succeeds after an auth failure", () => {
      const status = apply(
        createConfig(),
        { type: "auth.failure", error: new AuthError("no key") },
        { type: "auth.success", session: "a" },
      );
      expect(status.variant).toEqual("loading");
      expect(reasonOf(status)).toBeUndefined();
      expect(status.details.error).toBeUndefined();
      expect(status.details.session).toEqual("a");
    });

    it("should replace the reason of an auth failure when a key fails to load", () => {
      const status = apply(
        createConfig(),
        { type: "auth.failure", error: new InvalidCredentialsError("bad key") },
        { type: "auth.failure", error: new APIKeyUnavailableError("not running") },
      );
      expect(reasonOf(status)).toEqual("auth");
      expect(status.description).toEqual("Not running");
    });

    it("should keep checking when the Core is too busy to log in", () => {
      const config = createConfig({ escalateAfter: 2 });
      const error = new BusyError("too many password checks");
      const busy = apply(config, { type: "check.failure", error, attempt: 1 });
      expect(busy.variant).toEqual("loading");
      expect(busy.details.error).toBe(error);
      const parked = lifecycle.reduce(
        busy,
        { type: "check.failure", error, attempt: 2 },
        config,
      );
      expect(reasonOf(parked)).toEqual("unreachable");
      expect(parked.message).toEqual("Core is busy");
      expect(parked.description).toContain("too many passwords");
    });

    it("should say the Core is busy when an unreachable Core comes back busy", () => {
      const config = createConfig({ escalateAfter: 1 });
      const down = new Unreachable({ message: "server down" });
      const unreachable = apply(config, {
        type: "check.failure",
        error: down,
        attempt: 1,
      });
      expect(unreachable.message).toEqual("Cannot reach Core");
      const error = new BusyError("too many password checks");
      const busy = lifecycle.reduce(
        unreachable,
        { type: "check.failure", error, attempt: 2 },
        config,
      );
      expect(reasonOf(busy)).toEqual("unreachable");
      expect(busy.message).toEqual("Core is busy");
      expect(busy.description).toContain("too many passwords");
      expect(busy.details.error).toBe(error);
    });

    it("should say the Core is unreachable when a busy Core goes down", () => {
      const config = createConfig({ escalateAfter: 1 });
      const busy = apply(config, {
        type: "check.failure",
        error: new BusyError("too many password checks"),
        attempt: 1,
      });
      expect(busy.message).toEqual("Core is busy");
      const error = new Unreachable({ message: "server down" });
      const down = lifecycle.reduce(
        busy,
        { type: "check.failure", error, attempt: 2 },
        config,
      );
      expect(reasonOf(down)).toEqual("unreachable");
      expect(down.message).toEqual("Cannot reach Core");
      expect(down.description).toEqual("Server down");
      expect(down.details.error).toBe(error);
    });

    it("should store the session key on auth success", () => {
      const status = apply(createConfig(), { type: "auth.success", session: "a" });
      expect(status.details.authenticated).toBe(true);
      expect(status.details.session).toEqual("a");
    });

    it("should clear the session key on auth failure", () => {
      const status = apply(
        createConfig(),
        { type: "auth.success", session: "a" },
        { type: "auth.failure", error: new AuthError("session ended") },
      );
      expect(status.details.session).toBeUndefined();
    });

    it("should clear the session key when credentials are replaced", () => {
      const status = apply(
        createConfig(),
        { type: "auth.success", session: "a" },
        { type: "credentials.replaced" },
      );
      expect(status.details.session).toBeUndefined();
    });

    it("should keep why a session ended when a later login has nothing to send", () => {
      const ended = new SessionEndedError("session ended");
      const status = apply(
        createConfig(),
        { type: "auth.failure", error: ended },
        { type: "auth.failure", error: new MissingCredentialsError("no credentials") },
      );
      expect(reasonOf(status)).toEqual("auth");
      expect(status.details.error).toBe(ended);
    });

    it("should treat an auth error from the check as an auth failure", () => {
      const status = apply(createConfig(), {
        type: "check.failure",
        error: new AuthError("bad password"),
        attempt: 1,
      });
      expect(reasonOf(status)).toEqual("auth");
    });

    it("should enter error(unlicensed) when the Core reports no license", () => {
      const config = createConfig();
      const status = apply(config, {
        type: "check.success",
        info: createInfo({ license: "missing" }),
      });
      expect(reasonOf(status)).toEqual("unlicensed");
      expect(status.details.license).toEqual("missing");
      expect(status.details.authenticated).toBe(true);
      expect(MissingLicenseError.matches(status.details.error)).toBe(true);
    });

    it("should report an expired license with its own error", () => {
      const status = apply(createConfig(), {
        type: "check.success",
        info: createInfo({ license: "expired" }),
      });
      expect(reasonOf(status)).toEqual("unlicensed");
      expect(ExpiredLicenseError.matches(status.details.error)).toBe(true);
    });

    it("should leave error(unlicensed) once a check reports a license", () => {
      const config = createConfig();
      const unlicensed = apply(config, {
        type: "check.success",
        info: createInfo({ license: "missing" }),
      });
      const licensed = lifecycle.reduce(
        unlicensed,
        { type: "check.success", info: createInfo() },
        config,
      );
      expect(licensed.variant).toEqual("success");
      expect(licensed.details.license).toEqual("ok");
      expect(licensed.details.error).toBeUndefined();
    });

    it("should lift error(unlicensed) to reconnecting with a dark stream", () => {
      const config = createConfig({ requiresStream: true });
      const unlicensed = apply(config, {
        type: "check.success",
        info: createInfo({ license: "missing" }),
      });
      const checked = lifecycle.reduce(
        unlicensed,
        { type: "check.success", info: createInfo() },
        config,
      );
      expect(checked.variant).toEqual("loading");
      expect(reasonOf(checked)).toBeUndefined();
    });

    it("should escalate an unlicensed Core that stops answering to unreachable", () => {
      const config = createConfig({ escalateAfter: 2 });
      const unlicensed = apply(config, {
        type: "check.success",
        info: createInfo({ license: "missing" }),
      });
      const error = new Unreachable({ message: "server down" });
      const once = lifecycle.reduce(
        unlicensed,
        { type: "check.failure", error, attempt: 1 },
        config,
      );
      expect(once.variant).toEqual("loading");
      const twice = lifecycle.reduce(
        once,
        { type: "check.failure", error, attempt: 2 },
        config,
      );
      expect(reasonOf(twice)).toEqual("unreachable");
      expect(twice.message).toEqual("Cannot reach Core");
      expect(twice.description).toEqual("Server down");
      expect(twice.details.error).toBe(error);
    });

    it("should clear error(unlicensed) on retry.requested", () => {
      const config = createConfig();
      const unlicensed = apply(config, {
        type: "check.success",
        info: createInfo({ license: "missing" }),
      });
      const retrying = lifecycle.reduce(
        unlicensed,
        { type: "retry.requested" },
        config,
      );
      expect(retrying.variant).toEqual("loading");
    });

    it("should clear error(unreachable) on retry.requested", () => {
      const config = createConfig({ escalateAfter: 1 });
      const failed = apply(config, {
        type: "check.failure",
        error: new Unreachable({ message: "server down" }),
        attempt: 1,
      });
      expect(reasonOf(failed)).toEqual("unreachable");
      const retrying = lifecycle.reduce(failed, { type: "retry.requested" }, config);
      expect(retrying.variant).toEqual("loading");
    });

    it("should publish retry progress", () => {
      const nextAt = TimeStamp.now().add(TimeSpan.seconds(5));
      const status = apply(createConfig(), {
        type: "retry.scheduled",
        attempt: 3,
        nextAt,
      });
      expect(status.details.retry?.attempt).toEqual(3);
      expect(status.details.retry?.nextAt.valueOf()).toEqual(nextAt.valueOf());
    });

    it("should mirror epochs into the status", () => {
      const config = createConfig();
      expect(lifecycle.createInitialStatus(config).details.epoch).toBe(0);
      expect(apply(config, { type: "epoch.advanced", epoch: 2 }).details.epoch).toBe(2);
    });

    it("should return to first contact when a check answers with a new cluster", () => {
      const config = createConfig({ requiresStream: true });
      const connected = apply(
        config,
        { type: "check.success", info: createInfo() },
        { type: "stream.live" },
        { type: "epoch.advanced", epoch: 1 },
      );
      expect(connected.variant).toEqual("success");
      const replaced = lifecycle.reduce(
        connected,
        {
          type: "check.success",
          info: createInfo({ clusterKey: "other-cluster" }),
        },
        config,
      );
      expect(replaced.variant).toEqual("loading");
      expect(replaced.message).toEqual("Connecting");
      expect(replaced.details.clusterKey).toEqual("other-cluster");
      expect(replaced.details.epoch).toBe(0);
      expect(replaced.details.streamLive).toBe(false);
      expect(replaced.details.retry).toBeNull();
    });

    it("should clear a parked error on cluster replacement", () => {
      const config = createConfig();
      const parked = apply(
        config,
        { type: "check.success", info: createInfo() },
        { type: "check.failure", error: new Error("gone"), attempt: 10 },
        { type: "retry.exhausted" },
      );
      expect(parked.variant).toEqual("error");
      const replaced = lifecycle.reduce(
        parked,
        {
          type: "check.success",
          info: createInfo({ clusterKey: "other-cluster" }),
        },
        config,
      );
      expect(replaced.variant).toEqual("loading");
      expect(reasonOf(replaced)).toBeUndefined();
      expect(replaced.details.error).toBeUndefined();
    });

    it("should become disabled on close and stay there", () => {
      const config = createConfig();
      const closed = apply(config, { type: "closed" });
      expect(closed.variant).toEqual("disabled");
      const after = lifecycle.reduce(
        closed,
        { type: "check.success", info: createInfo() },
        config,
      );
      expect(after).toBe(closed);
    });
  });

  describe("advance", () => {
    const config = createConfig();
    const stale = (status: connection.Status): connection.Status => ({
      ...status,
      time: TimeStamp.ZERO,
    });
    const base = stale(apply(config, { type: "check.success", info: createInfo() }));
    const authenticated = stale(
      apply(
        config,
        { type: "check.success", info: createInfo() },
        { type: "auth.success", session: "a" },
      ),
    );
    const nextAt = TimeStamp.now();
    const scheduled = stale(
      apply(config, { type: "retry.scheduled", attempt: 1, nextAt }),
    );

    const expectQuiet = (
      prev: connection.Status,
      event: lifecycle.Event,
    ): connection.Status => {
      const [next, changed] = lifecycle.advance(prev, event, config);
      expect(changed).toBe(false);
      expect(next.time).toBe(prev.time);
      return next;
    };

    it("should not notify on repeated identical checks", () => {
      expectQuiet(base, { type: "check.success", info: createInfo() });
    });

    it("should not notify on a repeat of the same session", () => {
      expectQuiet(authenticated, { type: "auth.success", session: "a" });
    });

    it("should ignore raw clock skew jitter", () => {
      const info = createInfo({ clockSkew: TimeSpan.milliseconds(7) });
      const next = expectQuiet(base, { type: "check.success", info });
      expect(next.details.clockSkew).toEqual(TimeSpan.milliseconds(7));
    });

    it("should ignore error identity churn", () => {
      const failure = (attempt: number): lifecycle.Event => ({
        type: "check.failure",
        error: new Unreachable({ message: "down" }),
        attempt,
      });
      expectQuiet(stale(apply(config, failure(1))), failure(2));
    });

    it("should ignore value-equal timestamps in retry", () => {
      expectQuiet(scheduled, {
        type: "retry.scheduled",
        attempt: 1,
        nextAt: new TimeStamp(nextAt),
      });
    });

    it("should notify and stamp the time on every material change", () => {
      const unreachable = stale(
        apply(
          config,
          { type: "check.failure", error: new Error("down"), attempt: 1 },
          { type: "retry.exhausted" },
        ),
      );
      const changes: [string, connection.Status, lifecycle.Event][] = [
        ["variant", base, { type: "stream.drop" }],
        ["checking", base, { type: "check.started" }],
        ["streamLive", base, { type: "stream.live" }],
        ["streamDenied", base, { type: "stream.denied" }],
        ["authenticated", base, { type: "credentials.replaced" }],
        ["session", authenticated, { type: "auth.success", session: "b" }],
        ["epoch", base, { type: "epoch.advanced", epoch: 7 }],
        [
          "clusterKey",
          base,
          { type: "check.success", info: createInfo({ clusterKey: "other" }) },
        ],
        [
          "nodeVersion",
          base,
          { type: "check.success", info: createInfo({ nodeVersion: "9.9.9" }) },
        ],
        [
          "clockSkewExceeded",
          base,
          {
            type: "check.success",
            info: createInfo({ clockSkew: TimeSpan.hours(1) }),
          },
        ],
        [
          "license",
          base,
          { type: "check.success", info: createInfo({ license: "missing" }) },
        ],
        [
          "error",
          stale(apply(config)),
          { type: "check.failure", error: new Error("appeared"), attempt: 1 },
        ],
        [
          "reason",
          unreachable,
          { type: "auth.failure", error: new AuthError("bad password") },
        ],
        ["nodeKey", base, { type: "check.success", info: createInfo({ nodeKey: 2 }) }],
        [
          "coreName",
          base,
          { type: "check.success", info: createInfo({ coreName: "Core A" }) },
        ],
        ["retry", base, { type: "retry.scheduled", attempt: 1, nextAt }],
        ["retry.attempt", scheduled, { type: "retry.scheduled", attempt: 2, nextAt }],
        [
          "retry.nextAt",
          scheduled,
          {
            type: "retry.scheduled",
            attempt: 1,
            nextAt: nextAt.add(TimeSpan.seconds(5)),
          },
        ],
      ];
      changes.forEach(([field, prev, event]) => {
        const [next, changed] = lifecycle.advance(prev, event, config);
        expect(changed, field).toBe(true);
        expect(next.time.after(prev.time), field).toBe(true);
      });
    });

    // forces every new Details field to be classified as material or excluded
    it("should account for every details field", () => {
      const classified = [
        "error",
        "authenticated",
        "session",
        "streamLive",
        "streamDenied",
        "epoch",
        "clusterKey",
        "coreName",
        "clientVersion",
        "nodeVersion",
        "nodeKey",
        "clientServerCompatible",
        "clockSkew",
        "clockSkewExceeded",
        "retry",
        "checking",
        "license",
      ];
      const authError = lifecycle.reduce(
        authenticated,
        { type: "auth.failure", error: new AuthError("bad password") },
        config,
      );
      expect(Object.keys(authenticated.details).sort()).toEqual([...classified].sort());
      expect(Object.keys(authError.details).sort()).toEqual(
        [...classified, "reason"].sort(),
      );
    });
  });

  describe("Client", () => {
    it("should reach success against a live cluster", async () => {
      const client = createClient(liveUnary());
      const status = await client.connect(TimeSpan.seconds(5));
      expect(status.variant).toEqual("success");
      expect(status.details.authenticated).toBe(true);
      expect(z.validate(z.uuid(), status.details.clusterKey)).toBe(true);
      expect(status.details.nodeVersion).not.toEqual("");
      expect(status.details.nodeKey).toBe(1);
      expect(status.details.clientVersion).toBe(__VERSION__);
      expect(status.details.clientServerCompatible).toBe(true);
      await client.close();
    });

    it("should escalate to error(unreachable) after the escalation budget", async () => {
      const client = createClient(failingUnary(), { escalateAfter: 2 });
      await expect(client.connect(TimeSpan.seconds(5))).rejects.toThrow(Unreachable);
      expect(client.status.variant).toEqual("error");
      expect(reasonOf(client.status)).toEqual("unreachable");
      await client.close();
    });

    it("should keep checking after escalation and self-heal", async () => {
      const unary = createScriptedUnary({ failing: true });
      const client = createClient(unary, { escalateAfter: 1 });
      await untilStatus(client, (s) => s.variant === "error");
      unary.setFailing(false);
      const status = await untilStatus(client, (s) => s.variant === "success");
      expect(reasonOf(status)).toBeUndefined();
      await client.close();
    });

    it("should park in error(unreachable) when a finite budget exhausts", async () => {
      const unary = failingUnary();
      const client = createClient(
        unary,
        { escalateAfter: 2 },
        { ...FAST_RETRY, maxRetries: 3 },
      );
      await untilStatus(client, (s) => s.variant === "error");
      await untilStatus(client, (s) => s.details.retry == null);
      const send = unary.send as ReturnType<typeof vi.fn>;
      const calls = send.mock.calls.length;
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(send.mock.calls.length).toBe(calls);
      client.retryNow();
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(send.mock.calls.length).toBeGreaterThan(calls);
      await client.close();
    });

    it("should check immediately on retryNow while in heartbeat mode", async () => {
      const unary = mockUnary(() => TimeStamp.now());
      const client = createClient(unary, {}, FAST_RETRY, TimeSpan.seconds(60));
      await untilStatus(client, (s) => s.variant === "success");
      const send = unary.send as ReturnType<typeof vi.fn>;
      // the mode switch into heartbeat may fire one buffered check; settle
      // before measuring quiescence
      await sleep.sleep(TimeSpan.milliseconds(30));
      const calls = send.mock.calls.length;
      await sleep.sleep(TimeSpan.milliseconds(30));
      expect(send.mock.calls.length).toBe(calls);
      client.retryNow();
      await sleep.sleep(TimeSpan.milliseconds(30));
      expect(send.mock.calls.length).toBeGreaterThan(calls);
      await client.close();
    });

    it("should stop checking once the connection is closed", async () => {
      const unary = failingUnary();
      const client = createClient(unary, { escalateAfter: 1 });
      await untilStatus(client, (s) => s.variant === "error");
      await client.close();
      expect(client.status.variant).toEqual("disabled");
      const send = unary.send as ReturnType<typeof vi.fn>;
      const calls = send.mock.calls.length;
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(send.mock.calls.length).toBe(calls);
    });

    it("should report a Core on another minor whose login fails to parse", async () => {
      const unary = createCore060Unary();
      const authClient = new auth.Client(unary, { credentials: TEST_CREDENTIALS });
      unary.use(authClient.middleware());
      const client = createClient(unary, {
        clientVersion: CLIENT_061,
        tokenless: createCore060Unary(),
      });
      const status = await untilStatus(client, (s) => s.variant === "error");
      expect(reasonOf(status)).toBe("incompatible");
      expect(status.details.nodeVersion).toBe("0.60.1");
      expect(status.details.clientServerCompatible).toBe(false);
      await client.close();
    });

    it("should report an incompatible Core again after new credentials", async () => {
      const unary = createCore060Unary();
      const authClient = new auth.Client(unary, { credentials: TEST_CREDENTIALS });
      unary.use(authClient.middleware());
      const client = createClient(unary, {
        clientVersion: CLIENT_061,
        tokenless: createCore060Unary(),
      });
      await untilStatus(client, (s) => reasonOf(s) === "incompatible");
      client.notify({ type: "credentials.replaced" });
      const status = await untilStatus(client, (s) => s.variant === "error");
      expect(reasonOf(status)).toBe("incompatible");
      await client.close();
    });

    it("should lift the incompatible error once the Core is upgraded", async () => {
      const core: Core060 = { upgraded: false };
      const unary = createCore060Unary(core);
      const authClient = new auth.Client(unary, { credentials: TEST_CREDENTIALS });
      unary.use(authClient.middleware());
      const client = createClient(unary, {
        clientVersion: CLIENT_061,
        tokenless: createCore060Unary(core),
      });
      await untilStatus(client, (s) => reasonOf(s) === "incompatible");
      core.upgraded = true;
      const status = await untilStatus(client, (s) => s.variant === "success");
      expect(status.details.nodeVersion).toBe(CLIENT_061);
      expect(status.details.clientServerCompatible).toBe(true);
      await client.close();
    });

    it("should reconnect when an incompatible Core stops answering", async () => {
      const core: Core060 = { upgraded: false };
      const unary = createCore060Unary(core);
      const authClient = new auth.Client(unary, { credentials: TEST_CREDENTIALS });
      unary.use(authClient.middleware());
      const client = createClient(unary, {
        clientVersion: CLIENT_061,
        tokenless: createCore060Unary(core),
      });
      await untilStatus(client, (s) => reasonOf(s) === "incompatible");
      core.down = true;
      const status = await untilStatus(client, (s) => s.variant === "loading");
      expect(status.message).toBe("Reconnecting");
      expect(status.details.nodeVersion).toBe("0.60.1");
      expect(status.details.clientServerCompatible).toBe(false);
      await client.close();
    });

    it("should count a downed incompatible Core from its first failure", async () => {
      const core: Core060 = { upgraded: false };
      const unary = createCore060Unary(core);
      const authClient = new auth.Client(unary, { credentials: TEST_CREDENTIALS });
      unary.use(authClient.middleware());
      const send = vi.spyOn(unary, "send");
      const client = createClient(unary, {
        clientVersion: CLIENT_061,
        escalateAfter: 4,
        tokenless: createCore060Unary(core),
      });
      await untilStatus(client, (s) => reasonOf(s) === "incompatible");
      await expect.poll(() => send.mock.calls.length).toBeGreaterThan(8);
      core.down = true;
      const calls = send.mock.calls.length;
      await untilStatus(client, (s) => reasonOf(s) === "unreachable");
      expect(send.mock.calls.length - calls).toBeGreaterThanOrEqual(4);
      await client.close();
    });

    it("should not check without auth when the Core is unreachable", async () => {
      const tokenless = mockUnary(() => TimeStamp.now());
      const client = createClient(failingUnary(), { escalateAfter: 2, tokenless });
      const status = await untilStatus(client, (s) => s.variant === "error");
      expect(reasonOf(status)).toBe("unreachable");
      expect(tokenless.send).not.toHaveBeenCalled();
      await client.close();
    });

    it.each([
      new NoTLS("no TLS"),
      new RequiresTLS("uses TLS"),
      new UntrustedCertificate("not trusted"),
      new Timeout("timed out"),
      new DisconnectedError("disconnected"),
    ])("should not check without auth after a connection error: %s", async (err) => {
      const unary: UnaryClient = {
        send: vi.fn().mockRejectedValue(err),
        use: vi.fn(),
      };
      const tokenless = mockUnary(() => TimeStamp.now());
      const client = createClient(unary, { escalateAfter: 2, tokenless });
      const status = await untilStatus(client, (s) => s.variant === "error");
      expect(reasonOf(status)).toBe("unreachable");
      expect(tokenless.send).not.toHaveBeenCalled();
      await client.close();
    });

    it("should not check without auth when the login is rejected", async () => {
      const unary: UnaryClient = {
        send: vi.fn().mockRejectedValue(new AuthError("bad password")),
        use: vi.fn(),
      };
      const tokenless = mockUnary(() => TimeStamp.now());
      const client = createClient(unary, { tokenless });
      const status = await untilStatus(client, (s) => s.variant === "error");
      expect(reasonOf(status)).toBe("auth");
      expect(tokenless.send).not.toHaveBeenCalled();
      await client.close();
    });

    it("should report the failed check when the Core is compatible", async () => {
      const unary: UnaryClient = {
        send: vi.fn().mockRejectedValue(new Error("bad response")),
        use: vi.fn(),
      };
      const tokenless = mockUnary(() => TimeStamp.now());
      const client = createClient(unary, { escalateAfter: 2, tokenless });
      const status = await untilStatus(client, (s) => s.variant === "error");
      expect(reasonOf(status)).toBe("unreachable");
      expect(status.details.error?.message).toBe("bad response");
      expect(tokenless.send).toHaveBeenCalled();
      await client.close();
    });

    it("should report the failed check when the check without auth fails", async () => {
      const unary: UnaryClient = {
        send: vi.fn().mockRejectedValue(new Error("bad response")),
        use: vi.fn(),
      };
      const tokenless = failingUnary();
      const client = createClient(unary, { escalateAfter: 2, tokenless });
      const status = await untilStatus(client, (s) => s.variant === "error");
      expect(reasonOf(status)).toBe("unreachable");
      expect(status.details.error?.message).toBe("bad response");
      expect(tokenless.send).toHaveBeenCalled();
      await client.close();
    });

    it("should idle rather than check while parked on an auth error", async () => {
      const unary = mockUnary(() => TimeStamp.now());
      const client = createClient(unary);
      await untilStatus(client, (s) => s.variant === "success");
      client.notify({ type: "auth.failure", error: new AuthError("bad password") });
      const send = unary.send as ReturnType<typeof vi.fn>;
      const calls = send.mock.calls.length;
      await sleep.sleep(TimeSpan.milliseconds(60));
      expect(send.mock.calls.length).toBe(calls);
      await client.close();
    });

    it("should resume checking when credentials are replaced", async () => {
      const unary = mockUnary(() => TimeStamp.now());
      const client = createClient(unary);
      await untilStatus(client, (s) => s.variant === "success");
      client.notify({ type: "auth.failure", error: new AuthError("bad password") });
      const send = unary.send as ReturnType<typeof vi.fn>;
      const calls = send.mock.calls.length;
      await sleep.sleep(TimeSpan.milliseconds(30));
      expect(send.mock.calls.length).toBe(calls);
      client.notify({ type: "credentials.replaced" });
      await untilStatus(client, (s) => s.variant === "success");
      expect(send.mock.calls.length).toBeGreaterThan(calls);
      await client.close();
    });

    it("should check again when a login succeeds after an auth failure", async () => {
      const unary = mockUnary(() => TimeStamp.now());
      const client = createClient(unary);
      await untilStatus(client, (s) => s.variant === "success");
      client.notify({ type: "auth.failure", error: new AuthError("no key") });
      const send = vi.mocked(unary.send);
      const calls = send.mock.calls.length;
      client.notify({ type: "auth.success", session: "a" });
      await untilStatus(client, (s) => s.variant === "success");
      expect(send.mock.calls.length).toBeGreaterThan(calls);
      await client.close();
    });

    it("should discard an in-flight check from before a mode change", async () => {
      let rejectCheck: ((error: Error) => void) | undefined;
      const unary: UnaryClient = {
        send: vi.fn().mockImplementation(
          async () =>
            await new Promise((_, reject) => {
              rejectCheck = reject;
            }),
        ),
        use: vi.fn(),
      };
      const client = createClient(
        unary,
        { requiresStream: true },
        FAST_RETRY,
        TimeSpan.seconds(60),
      );
      const send = unary.send as ReturnType<typeof vi.fn>;
      await expect.poll(() => send.mock.calls.length, POLL).toBeGreaterThan(0);
      // the stream opens behind the auth middleware, so a login lands first
      client.notify({ type: "auth.success", session: "session" });
      client.notify({ type: "stream.live" });
      expect(client.status.variant).toEqual("success");
      // the check issued before the stream came up fails late: it was aimed
      // at the old state and must not degrade the new one
      rejectCheck?.(new Unreachable({ message: "stale" }));
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(client.status.variant).toEqual("success");
      const closing = client.close();
      rejectCheck?.(new Unreachable({ message: "shutdown" }));
      await closing;
    });

    it("should stop checking when an auth failure discards the check", async () => {
      let rejectCheck: ((error: Error) => void) | undefined;
      const unary: UnaryClient = {
        send: vi.fn().mockImplementation(
          async () =>
            await new Promise((_, reject) => {
              rejectCheck = reject;
            }),
        ),
        use: vi.fn(),
      };
      const client = createClient(unary);
      await expect.poll(() => client.status.details.checking, POLL).toBe(true);
      // the auth middleware reports the rejected login before the check rejects
      const error = new AuthError("bad password");
      client.notify({ type: "auth.failure", error });
      rejectCheck?.(error);
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(client.status.variant).toEqual("error");
      expect(client.status.details.checking).toBe(false);
      await client.close();
    });

    it("should reset then re-demand the stream on cluster replacement", async () => {
      const calls: string[] = [];
      const unary = createScriptedUnary({ clusterKey: "first" });
      const client = createClient(
        unary,
        {
          stream: {
            reset: async () => {
              calls.push("reset");
            },
            ensure: async () => {
              calls.push("ensure");
            },
          },
        },
        FAST_RETRY,
        TimeSpan.milliseconds(5),
      );
      await untilStatus(client, (s) => s.details.clusterKey === "first");
      unary.setClusterKey("second");
      await untilStatus(client, (s) => s.details.clusterKey === "second");
      await expect.poll(() => calls.length, POLL).toBeGreaterThanOrEqual(2);
      expect(calls.slice(0, 2)).toEqual(["reset", "ensure"]);
      await client.close();
    });

    it("should re-demand a dark stream on each check", async () => {
      const ensured = vi.fn(async () => {});
      const unary = mockUnary(() => TimeStamp.now());
      const client = createClient(unary, {
        requiresStream: true,
        stream: { reset: async () => {}, ensure: ensured },
      });
      await untilStatus(client, (s) => s.details.authenticated);
      await expect.poll(() => ensured.mock.calls.length, POLL).toBeGreaterThan(0);
      expect(client.status.variant).toEqual("loading");
      client.notify({ type: "stream.live" });
      expect(client.status.variant).toEqual("success");
      await client.close();
    });

    it("should not spend a finite budget on checks that succeed", async () => {
      const unary = mockUnary(() => TimeStamp.now());
      const client = createClient(
        unary,
        {
          requiresStream: true,
          stream: { reset: async () => {}, ensure: async () => {} },
        },
        { baseInterval: TimeSpan.milliseconds(5), scale: 1, maxRetries: 2 },
      );
      const send = unary.send as ReturnType<typeof vi.fn>;
      await expect.poll(() => send.mock.calls.length, POLL).toBeGreaterThanOrEqual(6);
      expect(client.status.variant).toEqual("loading");
      client.notify({ type: "stream.live" });
      expect(client.status.variant).toEqual("success");
      await client.close();
    });

    it("should not exhaust a zero budget on checks that succeed", async () => {
      const unary = mockUnary(() => TimeStamp.now());
      const client = createClient(
        unary,
        {
          requiresStream: true,
          stream: { reset: async () => {}, ensure: async () => {} },
        },
        { baseInterval: TimeSpan.milliseconds(5), scale: 1, maxRetries: 0 },
      );
      const send = unary.send as ReturnType<typeof vi.fn>;
      await expect.poll(() => send.mock.calls.length, POLL).toBeGreaterThanOrEqual(3);
      expect(client.status.variant).toEqual("loading");
      await client.close();
    });

    it("should back off to maxInterval while the stream stays dark", async () => {
      const unary = mockUnary(() => TimeStamp.now());
      const client = createClient(
        unary,
        {
          requiresStream: true,
          stream: { reset: async () => {}, ensure: async () => {} },
        },
        {
          baseInterval: TimeSpan.milliseconds(5),
          maxInterval: TimeSpan.milliseconds(40),
          scale: 2,
          jitter: 0,
        },
      );
      const intervals: number[] = [];
      client.onChange(({ time, details: { retry } }) => {
        if (retry != null) intervals.push(retry.nextAt.span(time).milliseconds);
      });
      await expect.poll(() => Math.max(0, ...intervals), POLL).toBeGreaterThan(35);
      expect(client.status.variant).toEqual("loading");
      await client.close();
    });

    it("should back off and park an unlicensed Core on a finite budget", async () => {
      const unary = createScriptedUnary({ license: "missing" });
      const client = createClient(unary, {}, { ...FAST_RETRY, maxRetries: 3 });
      const send = unary.send as ReturnType<typeof vi.fn>;
      await expect.poll(() => send.mock.calls.length, POLL).toBeGreaterThanOrEqual(4);
      await sleep.sleep(TimeSpan.milliseconds(30));
      const calls = send.mock.calls.length;
      await sleep.sleep(TimeSpan.milliseconds(30));
      expect(send.mock.calls.length).toBe(calls);
      expect(reasonOf(client.status)).toEqual("unlicensed");
      await client.close();
    });

    it("should not demand the stream until the Core is licensed", async () => {
      const ensured = vi.fn(async () => {});
      const unary = createScriptedUnary({ license: "missing" });
      const client = createClient(unary, {
        requiresStream: true,
        stream: { reset: async () => {}, ensure: ensured },
      });
      const send = unary.send as ReturnType<typeof vi.fn>;
      await expect.poll(() => send.mock.calls.length, POLL).toBeGreaterThanOrEqual(3);
      expect(ensured).not.toHaveBeenCalled();
      unary.setLicense("ok");
      await expect.poll(() => ensured.mock.calls.length, POLL).toBeGreaterThan(0);
      await client.close();
    });

    it("should know its cluster once connected when the denial comes before the first check", async () => {
      const unary = mockUnary(() => {
        client.notify({ type: "stream.denied" });
        return TimeStamp.now();
      });
      const client: connection.Client = createClient(
        unary,
        { requiresStream: true },
        FAST_RETRY,
        TimeSpan.hours(1),
      );
      const { variant, details } = await client.connect(TimeSpan.seconds(5));
      expect(variant).toEqual("warning");
      expect(details.clusterKey).toEqual("test-cluster");
      await client.close();
    });

    it("should probe a denied stream on a slow cadence and report it in the status only", async () => {
      const internal: Error[] = [];
      let checks = 0;
      let probes = 0;
      const unary = mockUnary(() => {
        checks += 1;
        return TimeStamp.now();
      });
      const client: connection.Client = createClient(unary, {
        requiresStream: true,
        deniedStreamProbeAfter: 3,
        stream: {
          reset: async () => {},
          ensure: async () => {
            probes += 1;
            client.notify({ type: "stream.denied" });
            throw new AccessDeniedError("no permission to stream");
          },
        },
        onInternalError: (error) => internal.push(error),
      });
      await untilStatus(client, (s) => s.details.streamDenied);
      expect(client.status.variant).toEqual("warning");
      expect(probes).toEqual(1);
      const checksAtDenial = checks;
      await expect.poll(() => probes, POLL).toBeGreaterThanOrEqual(2);
      expect(checks - checksAtDenial).toBeGreaterThanOrEqual(3);
      expect(client.status.description).not.toEqual("");
      expect(internal).toEqual([]);
      await client.close();
    });

    describe("a client whose stream is refused for the release", () => {
      /** Opens a client whose stream is refused until core.refuses is false. */
      const openRefused = async (deniedStreamProbeAfter: number) => {
        const core = { nodeVersion: "0.63.0", refuses: true, checks: 0, probes: 0 };
        const internal: Error[] = [];
        const unary: UnaryClient = {
          send: vi.fn().mockImplementation(async () => {
            core.checks += 1;
            const { nodeVersion } = core;
            const nodeTime = TimeStamp.now();
            return { clusterKey: "test-cluster", nodeVersion, nodeTime, license: "ok" };
          }),
          use: vi.fn(),
        };
        const client: connection.Client = createClient(unary, {
          requiresStream: true,
          deniedStreamProbeAfter,
          stream: {
            reset: async () => {},
            ensure: async () => {
              core.probes += 1;
              if (!core.refuses) {
                client.notify({ type: "stream.live" });
                return;
              }
              const error = new LinkReleaseError("Turbines runs 0.63.0");
              client.notify({ type: "stream.denied", error });
              throw error;
            },
          },
          onInternalError: (error) => internal.push(error),
        });
        onTestFinished(async () => await client.close());
        await untilStatus(client, (s) => s.details.streamDenied);
        return { client, core, internal };
      };

      it("should ask again at once when the release changes, and not before", async () => {
        const { client, core, internal } = await openRefused(1_000);
        const { checks } = core;
        await expect.poll(() => core.checks - checks, POLL).toBeGreaterThanOrEqual(5);
        expect(core.probes).toEqual(1);
        core.refuses = false;
        core.nodeVersion = "0.64.0";
        await untilStatus(client, (s) => s.variant === "success");
        expect(core.probes).toEqual(2);
        expect(internal).toEqual([]);
      });

      it("should go live on a slow try when no check shows a change", async () => {
        const { client, core, internal } = await openRefused(3);
        core.refuses = false;
        const { checks } = core;
        await untilStatus(client, (s) => s.variant === "success");
        expect(core.checks - checks).toBeGreaterThanOrEqual(3);
        expect(client.status.details.streamDenied).toBe(false);
        expect(client.status.details.error).toBeUndefined();
        expect(core.probes).toEqual(2);
        expect(internal).toEqual([]);
      });
    });

    it("should leave a failed login on the stream to the auth status", async () => {
      const internal: Error[] = [];
      const ensured = vi.fn(async () => {
        throw new AuthError("no credentials");
      });
      const unary = mockUnary(() => TimeStamp.now());
      const client = createClient(unary, {
        requiresStream: true,
        stream: { reset: async () => {}, ensure: ensured },
        onInternalError: (error) => internal.push(error),
      });
      await expect.poll(() => ensured.mock.calls.length, POLL).toBeGreaterThan(0);
      await sleep.sleep(TimeSpan.milliseconds(5));
      expect(internal).toEqual([]);
      await client.close();
    });

    it("should recover from escalated downtime without internal errors or a cache reset", async () => {
      const internal: Error[] = [];
      const streamCalls: string[] = [];
      const unary = createScriptedUnary({ failing: true });
      const client: connection.Client = createClient(unary, {
        escalateAfter: 2,
        requiresStream: true,
        stream: {
          reset: async () => {
            streamCalls.push("reset");
          },
          ensure: async () => {
            streamCalls.push("ensure");
            client.notify({ type: "stream.live" });
          },
        },
        onInternalError: (error) => internal.push(error),
      });
      await untilStatus(
        client,
        (s) => s.variant === "error" && s.details.reason === "unreachable",
      );
      // parked beneath the error, retries keep climbing
      await untilStatus(client, (s) => (s.details.retry?.attempt ?? 0) >= 3);
      unary.setFailing(false);
      const status = await untilStatus(
        client,
        (s) => s.variant === "success" && s.details.streamLive,
      );
      // same cluster returned: recovery must not take the replacement path
      expect(status.details.clusterKey).toEqual("test-cluster");
      expect(streamCalls).not.toContain("reset");
      expect(internal).toEqual([]);
      await client.close();
    });

    it("should surface a reset failure during cluster replacement", async () => {
      const internal: Error[] = [];
      const unary = createScriptedUnary({ clusterKey: "first" });
      const client = createClient(
        unary,
        {
          stream: {
            reset: async () => {
              throw new Error("cache reset failed");
            },
            ensure: async () => {},
          },
          onInternalError: (error) => internal.push(error),
        },
        FAST_RETRY,
        TimeSpan.milliseconds(5),
      );
      await untilStatus(client, (s) => s.details.clusterKey === "first");
      unary.setClusterKey("second");
      await untilStatus(client, (s) => s.details.clusterKey === "second");
      await expect.poll(() => internal.length, POLL).toBeGreaterThan(0);
      expect(internal[0].message).toEqual(
        "Failed to clear data from the previous Core",
      );
      const cause = internal[0].cause;
      if (!(cause instanceof Error)) throw new Error("cause is not an Error");
      expect(cause.message).toEqual("cache reset failed");
      await client.close();
    });

    // replaceThen replaces the cluster of a client whose stream opens until the
    // replacement, then fails with failure, and returns its internal errors.
    const replaceThen = async (failure: Error): Promise<Error[]> => {
      const internal: Error[] = [];
      let replaced = false;
      const unary = createScriptedUnary({ clusterKey: "first" });
      const client = createClient(
        unary,
        {
          stream: {
            reset: async () => {},
            ensure: async () => {
              if (replaced) throw failure;
            },
          },
          onInternalError: (error) => internal.push(error),
        },
        FAST_RETRY,
        TimeSpan.milliseconds(5),
      );
      await untilStatus(client, (s) => s.details.clusterKey === "first");
      replaced = true;
      unary.setClusterKey("second");
      await untilStatus(client, (s) => s.details.clusterKey === "second");
      await sleep.sleep(TimeSpan.milliseconds(100));
      await client.close();
      return internal;
    };

    it("should report a stream that fails to open after a cluster replacement", async () => {
      const internal = await replaceThen(new Error("stream open failed"));
      expect(internal).not.toHaveLength(0);
      expect(internal.map(({ message }) => message)).not.toContain(
        "Failed to clear data from the previous Core",
      );
      expect(internal[0].message).toEqual("Failed to start live updates");
      const cause = internal[0].cause;
      if (!(cause instanceof Error)) throw new Error("cause is not an Error");
      expect(cause.message).toEqual("stream open failed");
    });

    it("should not report a denied stream after a cluster replacement", async () => {
      const internal = await replaceThen(
        new AccessDeniedError("no permission to stream"),
      );
      expect(internal).toEqual([]);
    });
  });

  describe("middleware", () => {
    const createUnaryContext = (target: string): Context => ({
      target,
      role: "client",
      protocol: "http",
      params: {},
    });

    it("should short-circuit unary calls while the cluster is unreachable", async () => {
      const unary = createScriptedUnary({ failing: true });
      const client = createClient(unary, { escalateAfter: 1 });
      await untilStatus(
        client,
        (s) => s.variant === "error" && s.details.reason === "unreachable",
      );
      const next = vi.fn(async (ctx: Context) => ctx);
      await expect(
        client.middleware()(createUnaryContext("/channel/retrieve"), next),
      ).rejects.toThrow(DisconnectedError);
      expect(next).not.toHaveBeenCalled();
      await client.close();
    });

    it.each([
      new NoTLS("no TLS"),
      new RequiresTLS("uses TLS"),
      new UntrustedCertificate("not trusted"),
      new KeyExchangeRefused("refused"),
    ])(
      "should short-circuit with the TLS failure as the cause: $type",
      async (error) => {
        const unary = createScriptedUnary();
        vi.mocked(unary.send).mockRejectedValue(error);
        const client = createClient(unary, { escalateAfter: 1 });
        await untilStatus(
          client,
          (s) => s.variant === "error" && s.details.reason === "unreachable",
        );
        const next = vi.fn(async (ctx: Context) => ctx);
        const err = await client
          .middleware()(createUnaryContext("/channel/retrieve"), next)
          .catch((e: unknown) => e);
        expect(DisconnectedError.matches(err)).toBe(true);
        expect(err).toHaveProperty("message", "Cannot reach Core at localhost:9090");
        expect(err).toHaveProperty("cause", error);
        expect(next).not.toHaveBeenCalled();
        await client.close();
      },
    );

    it.each([new LinkDownError("Core A"), new LinkReleaseError("Core A")])(
      "should short-circuit with the error of the link: $type",
      async (error) => {
        const unary = createScriptedUnary();
        vi.mocked(unary.send).mockRejectedValue(error);
        const client = createClient(unary, { escalateAfter: 1 });
        await untilStatus(
          client,
          (s) => s.variant === "error" && s.details.reason === "unreachable",
        );
        const next = vi.fn(async (ctx: Context) => ctx);
        await expect(
          client.middleware()(createUnaryContext("/channel/retrieve"), next),
        ).rejects.toBe(error);
        expect(next).not.toHaveBeenCalled();
        await client.close();
      },
    );

    it("should drop the TLS failure when the connection recovers", async () => {
      const unary = createScriptedUnary();
      const respond = vi.mocked(unary.send).getMockImplementation();
      if (respond == null) throw new Error("the scripted unary has no response");
      vi.mocked(unary.send).mockRejectedValue(new UntrustedCertificate("not trusted"));
      const client = createClient(unary, { escalateAfter: 1 });
      const until = async (variant: connection.Status["variant"]) =>
        await untilStatus(client, (s) => s.variant === variant);
      const request = async (): Promise<unknown> =>
        await client
          .middleware()(createUnaryContext("/channel/retrieve"), async (ctx) => ctx)
          .catch((e: unknown) => e);
      await until("error");
      expect(await request()).toHaveProperty("cause");
      vi.mocked(unary.send).mockImplementation(respond);
      await until("success");
      expect(client.status.details.error).toBeUndefined();
      unary.setFailing(true);
      await until("error");
      const err = await request();
      expect(DisconnectedError.matches(err)).toBe(true);
      expect(err).not.toHaveProperty("cause");
      await client.close();
    });

    it("should exempt the check and session endpoints so the connection can heal", async () => {
      const unary = createScriptedUnary({ failing: true });
      const client = createClient(unary, { escalateAfter: 1 });
      await untilStatus(client, (s) => s.variant === "error");
      const mw = client.middleware();
      const next = vi.fn(async (ctx: Context) => ctx);
      await mw(createUnaryContext("/api/v1/connectivity/check"), next);
      await mw(createUnaryContext("/api/v1/auth/session/create"), next);
      await mw(createUnaryContext("/api/v1/auth/session/renew"), next);
      await mw(createUnaryContext("/api/v1/auth/session/retrieve"), next);
      await mw(createUnaryContext("/api/v1/auth/session/delete"), next);
      expect(next).toHaveBeenCalledTimes(5);
      await client.close();
    });

    it("should let session upkeep through while the Core is unlicensed", async () => {
      const client = createClient(createScriptedUnary({ license: "expired" }));
      await untilStatus(
        client,
        (s) => s.variant === "error" && s.details.reason === "unlicensed",
      );
      const mw = client.middleware();
      const next = vi.fn(async (ctx: Context) => ctx);
      await mw(createUnaryContext("/api/v1/auth/session/renew"), next);
      await mw(createUnaryContext("/api/v1/auth/session/retrieve"), next);
      await expect(mw(createUnaryContext("/channel/retrieve"), next)).rejects.toThrow(
        ExpiredLicenseError,
      );
      expect(next).toHaveBeenCalledTimes(2);
      await client.close();
    });

    it("should not demand the stream from an unlicensed replacement", async () => {
      const calls: string[] = [];
      const unary = createScriptedUnary({ clusterKey: "first" });
      const client = createClient(
        unary,
        {
          stream: {
            reset: async () => {
              calls.push("reset");
            },
            ensure: async () => {
              calls.push("ensure");
            },
          },
        },
        FAST_RETRY,
        TimeSpan.milliseconds(5),
      );
      await untilStatus(client, (s) => s.details.clusterKey === "first");
      unary.setLicense("missing");
      unary.setClusterKey("second");
      await untilStatus(client, (s) => s.details.clusterKey === "second");
      await expect.poll(() => calls.length, POLL).toBeGreaterThan(0);
      const send = unary.send as ReturnType<typeof vi.fn>;
      const sent = send.mock.calls.length;
      await expect
        .poll(() => send.mock.calls.length, POLL)
        .toBeGreaterThanOrEqual(sent + 3);
      expect(calls).toEqual(["reset"]);
      await client.close();
    });

    it("should short-circuit unary calls with the expired license error", async () => {
      const client = createClient(createScriptedUnary({ license: "expired" }));
      await untilStatus(
        client,
        (s) => s.variant === "error" && s.details.reason === "unlicensed",
      );
      const next = vi.fn(async (ctx: Context) => ctx);
      await expect(
        client.middleware()(createUnaryContext("/channel/retrieve"), next),
      ).rejects.toThrow(ExpiredLicenseError);
      expect(next).not.toHaveBeenCalled();
      await client.close();
    });

    it("should check again once a license is activated", async () => {
      const client = createClient(
        createScriptedUnary({ license: "missing" }),
        {},
        FAST_RETRY,
        TimeSpan.seconds(60),
      );
      await untilStatus(client, (s) => s.variant === "error");
      const retryNow = vi.spyOn(client, "retryNow");
      const licenses = new license.Client({
        unary: {
          send: vi
            .fn()
            .mockResolvedValue({ state: "ok", warning: "", fingerprint: [] }),
          use: vi.fn(),
        },
        connection: client,
        cache: new query.Cache({ openStreamer: null }),
      });
      await licenses.activate("key");
      expect(retryNow).toHaveBeenCalledOnce();
      await client.close();
    });

    it("should short-circuit unary calls with the license error while unlicensed", async () => {
      const client = createClient(createScriptedUnary({ license: "missing" }));
      await untilStatus(
        client,
        (s) => s.variant === "error" && s.details.reason === "unlicensed",
      );
      const next = vi.fn(async (ctx: Context) => ctx);
      await expect(
        client.middleware()(createUnaryContext("/channel/retrieve"), next),
      ).rejects.toThrow(MissingLicenseError);
      expect(next).not.toHaveBeenCalled();
      await client.close();
    });

    it("should exempt the license endpoints so a license can be activated", async () => {
      const client = createClient(createScriptedUnary({ license: "missing" }));
      await untilStatus(client, (s) => s.variant === "error");
      const mw = client.middleware();
      const next = vi.fn(async (ctx: Context) => ctx);
      await mw(createUnaryContext(`/api/v1${license.RETRIEVE_ENDPOINT}`), next);
      await mw(createUnaryContext(`/api/v1${license.ACTIVATE_ENDPOINT}`), next);
      await mw(createUnaryContext(`/api/v1${license.DEACTIVATE_ENDPOINT}`), next);
      expect(next).toHaveBeenCalledTimes(3);
      await client.close();
    });

    it("should pass calls through while the cluster is reachable", async () => {
      const client = createClient(createScriptedUnary());
      await untilStatus(client, (s) => s.variant === "success");
      const next = vi.fn(async (ctx: Context) => ctx);
      await client.middleware()(createUnaryContext("/channel/retrieve"), next);
      expect(next).toHaveBeenCalledTimes(1);
      await client.close();
    });
  });

  describe("handle", () => {
    it("should notify on transitions and support unsubscribe", async () => {
      const client = createClient(mockUnary(() => TimeStamp.now()));
      const observed: connection.Status[] = [];
      const detach = client.onChange((status) => observed.push(status));
      await untilStatus(client, (s) => s.variant === "success");
      expect(observed.some((s) => s.variant === "success")).toBe(true);
      const count = observed.length;
      detach();
      client.notify({ type: "stream.drop", error: new Error("dropped") });
      expect(observed.length).toBe(count);
      await client.close();
    });

    it("should reject connect with the stored auth error", async () => {
      const client = createClient(failingUnary());
      client.notify({ type: "auth.failure", error: new AuthError("bad password") });
      await expect(client.connect()).rejects.toThrow(AuthError);
      await client.close();
    });

    it("should time out connect against a dead cluster", async () => {
      const client = createClient(
        failingUnary(),
        { escalateAfter: Infinity },
        { ...FAST_RETRY, maxRetries: Infinity },
      );
      await expect(client.connect(TimeSpan.milliseconds(50))).rejects.toThrow(
        "timed out after 50ms",
      );
      await client.close();
    });
  });
});

describe("replays", () => {
  const KEY = { "Idempotency-Key": '"8e03978e-40d5-43e8-bc93-6e0a2d1b6d4b"' };

  it("should allow no request before the first check", async () => {
    const client = createClient(failingUnary());
    expect(client.replays("/label/retrieve")).toBe(false);
    await client.close();
  });

  it("should follow the routes that the Core lists", async () => {
    const client = createClient(liveUnary());
    await client.connect();
    expect(client.replays("/label/retrieve")).toBe(true);
    expect(client.replays("/label/delete")).toBe(false);
    expect(client.replays("/connectivity/check")).toBe(false);
    await client.close();
  });

  it("should allow a keyed route only with an idempotency key", async () => {
    const client = createClient(liveUnary());
    await client.connect();
    expect(client.replays("/label/create")).toBe(false);
    expect(client.replays("/label/create", KEY)).toBe(true);
    expect(
      client.replays("/label/create", { "idempotency-key": KEY["Idempotency-Key"] }),
    ).toBe(true);
    await client.close();
  });

  it("should allow no request against a Core that leaves out the routes", async () => {
    const client = createClient(createScriptedUnary());
    await client.connect();
    expect(client.replays("/channel/retrieve")).toBe(false);
    expect(client.replays("/channel/create", KEY)).toBe(false);
    await client.close();
  });

  const listingUnary = (): UnaryClient => ({
    send: vi.fn().mockImplementation(async (_t, _r, _rq, resZ: z.ZodType) =>
      resZ.parse({
        clusterKey: "test-cluster",
        nodeVersion: __VERSION__,
        nodeKey: 1,
        nodeTime: TimeStamp.now().valueOf(),
        license: "ok",
        replayableRoutes: [
          { path: "/label/create", keyed: true },
          { path: "/label/retrieve", keyed: false },
        ],
        largeRoutes: [{ path: "/table/dispatch", sizeLimit: 32 * 1024 * 1024 }],
        replayableHash: "0123456789abcdef",
      }),
    ),
    use: vi.fn(),
  });

  it("should take the size limit of each large route from a check", async () => {
    const client = createClient(listingUnary());
    expect(client.sizeLimit("/table/dispatch")).toBe(REQUEST_SIZE_LIMIT);
    await client.connect();
    expect(client.sizeLimit("/table/dispatch")).toBe(32 * 1024 * 1024);
    expect(client.sizeLimit("/channel/dispatch")).toBe(REQUEST_SIZE_LIMIT);
    await client.close();
  });

  it("should parse the routes from a check response", async () => {
    const client = createClient(listingUnary());
    await client.connect();
    expect(client.replays("/label/retrieve")).toBe(true);
    expect(client.replays("/label/create")).toBe(false);
    expect(client.replays("/label/create", KEY)).toBe(true);
    await client.close();
  });

  it("should send a keyed create again through the breaker while it is in progress", async () => {
    const client = createClient(listingUnary());
    await client.connect();
    const inProgress = new InProgressError("in progress");
    const send = vi
      .fn()
      .mockRejectedValue(inProgress)
      .mockRejectedValueOnce(inProgress)
      .mockResolvedValueOnce({ ok: true });
    const unary = unaryWithBreaker(
      { send, use: vi.fn() },
      { sleepFn: async () => {}, maxRetries: 2 },
      () => {},
      client.retries,
    );
    const resZ = z.object({ ok: z.boolean() });
    await expect(
      unary.send("/label/create", {}, z.object({}), resZ, KEY),
    ).resolves.toEqual({ ok: true });
    await expect(unary.send("/label/create", {}, z.object({}), resZ)).rejects.toThrow(
      InProgressError,
    );
    expect(send).toHaveBeenCalledTimes(3);
    await client.close();
  });

  it("should retry a listed request only on a lost or in-progress failure", async () => {
    const client = createClient(listingUnary());
    await client.connect();
    const inProgress = new InProgressError("in progress");
    expect(client.retries("/label/create", inProgress, KEY)).toBe(true);
    expect(client.retries("/label/create", new Timeout("slow"), KEY)).toBe(true);
    expect(client.retries("/label/retrieve", new Interrupted("stopped"))).toBe(true);
    expect(client.retries("/label/create", inProgress)).toBe(false);
    expect(client.retries("/label/create", new ValidationError("bad"), KEY)).toBe(
      false,
    );
    expect(client.retries("/label/delete", new Timeout("slow"))).toBe(false);
    await client.close();
  });

  interface Route {
    path: string;
    keyed: boolean;
  }

  interface FakeCore {
    unary: UnaryClient;
    /** The hash that each check sent, in order. */
    hashes: string[];
    /** Changes the routes and hash that later checks answer with. */
    set: (hash: string | null, routes: Route[]) => void;
  }

  // Answers each check like a Core: it sends its routes only when the request holds
  // another hash, and a null hash answers like a Core before replayable routes.
  const fakeCore = (hash: string | null, routes: Route[]): FakeCore => {
    const hashes: string[] = [];
    let current = { hash, routes };
    const unary: UnaryClient = {
      send: vi
        .fn()
        .mockImplementation(
          async (_t, req: { replayableHash: string }, _rq, resZ: z.ZodType) => {
            hashes.push(req.replayableHash);
            const hit = current.hash != null && req.replayableHash === current.hash;
            return resZ.parse({
              clusterKey: "test-cluster",
              nodeVersion: __VERSION__,
              nodeKey: 1,
              nodeTime: TimeStamp.now().valueOf(),
              license: "ok",
              replayableHash: current.hash,
              replayableRoutes: current.hash == null || hit ? null : current.routes,
            });
          },
        ),
      use: vi.fn(),
    };
    return {
      unary,
      hashes,
      set: (hash, routes) => {
        current = { hash, routes };
      },
    };
  };

  const RETRIEVE = { path: "/label/retrieve", keyed: false };
  const DELETE = { path: "/label/delete", keyed: false };

  it("should send the hash it holds and keep the routes on a hit", async () => {
    const core = fakeCore("aaaaaaaaaaaaaaaa", [RETRIEVE]);
    const client = createClient(core.unary);
    await client.connect();
    await expect.poll(() => core.hashes.length).toBeGreaterThan(2);
    expect(core.hashes[0]).toBe("");
    expect(core.hashes.slice(1).every((h) => h === "aaaaaaaaaaaaaaaa")).toBe(true);
    expect(client.replays("/label/retrieve")).toBe(true);
    await client.close();
  });

  it("should take the routes of a Core whose hash differs", async () => {
    const core = fakeCore("aaaaaaaaaaaaaaaa", [RETRIEVE]);
    const client = createClient(core.unary);
    await client.connect();
    core.set("bbbbbbbbbbbbbbbb", [DELETE]);
    await expect.poll(() => client.replays("/label/delete")).toBe(true);
    expect(client.replays("/label/retrieve")).toBe(false);
    await client.close();
  });

  it("should use the default size limit for a Core that lists none", async () => {
    const core = fakeCore("aaaaaaaaaaaaaaaa", [RETRIEVE]);
    const client = createClient(core.unary);
    await client.connect();
    expect(client.replays("/label/retrieve")).toBe(true);
    expect(client.sizeLimit("/table/dispatch")).toBe(REQUEST_SIZE_LIMIT);
    await client.close();
  });

  it("should drop the routes for a Core that sends no hash", async () => {
    const core = fakeCore("aaaaaaaaaaaaaaaa", [RETRIEVE]);
    const client = createClient(core.unary);
    await client.connect();
    expect(client.replays("/label/retrieve")).toBe(true);
    core.set(null, [RETRIEVE]);
    await expect.poll(() => client.replays("/label/retrieve")).toBe(false);
    await client.close();
  });

  it("should parse a new check response with the schema from before the routes", () => {
    // The check response schema on main, from before replayable routes.
    const oldCheckResZ = z.object({
      clusterKey: z.string(),
      nodeVersion: z.string(),
      nodeKey: z.number(),
      nodeTime: TimeStamp.z,
      license: license.stateZ.default("ok"),
    });
    const res = oldCheckResZ.parse({
      clusterKey: "test-cluster",
      nodeVersion: __VERSION__,
      nodeKey: 1,
      nodeTime: TimeStamp.now().valueOf(),
      license: "ok",
      replayableRoutes: [{ path: "/label/create", keyed: true }],
      replayableHash: "0123456789abcdef",
    });
    expect(res.clusterKey).toBe("test-cluster");
  });
});
