// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type Connector,
  HTTPClient,
  REQUEST_SIZE_LIMIT,
  RequestTooLarge,
} from "@synnaxlabs/freighter";
import { binary, errors, url } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it } from "vitest";

import { impact } from "@/impact";
import { PlanChangedError, TooLargeError, ValidationError } from "@/index";
import { Transport } from "@/transport";

// A transport registers the decoders of every error the Core sends.
beforeAll(
  () =>
    new Transport({ url: new url.URL({ host: "localhost", port: 1 }), insecure: true }),
);

interface Sent {
  target: string;
  body: unknown;
}

// fakeCore answers each request with the next status and body, as a Core over HTTP. A
// success body is the plan of a delete, which the Core sends under the delete arm.
const fakeCore = (
  ...replies: Array<{ status: number; body: string }>
): { client: impact.Client; sent: Sent[] } => {
  const sent: Sent[] = [];
  const connector: Connector = {
    fetch: async (target, init) => {
      sent.push({
        target,
        body: JSON.parse(new TextDecoder().decode(init.body as Uint8Array)),
      });
      const reply = replies.shift();
      if (reply == null) throw new Error("fake Core has no reply left");
      const ok = reply.status >= 200 && reply.status < 300;
      const body = ok ? `{"type":"delete","plan":${reply.body}}` : reply.body;
      const data = new TextEncoder().encode(body);
      return {
        ok,
        status: reply.status,
        statusText: "",
        arrayBuffer: async () => data.buffer,
        body: null,
      };
    },
    dial: async () => {
      throw new Error("fake Core does not stream");
    },
  };
  const http = new HTTPClient({
    endpoint: new url.URL({ host: "localhost", port: 9999 }),
    codec: new binary.JSONCodec(),
    connector,
  });
  return {
    client: new impact.Client({ unary: http, unaryNoRetry: http, file: http }),
    sent,
  };
};

const change: impact.Change = impact.deleteChannels([1048577]);

// The plan that the apply route returns with no token or picks, encoded by the Core's
// JSON codec: a plan of the delete with no entries.
const EMPTY_APPLIED_PLAN =
  '{"entries":[],"kept":0,"token":"",' +
  '"records":[{"type":"channel","key":"1048577"}]}';

const CHANGED_PLAN = JSON.stringify({
  entries: [
    {
      record: { type: "task", key: "8c1b8c4e-6c1e-4a5e-9a39-4f1a3e0c2b11" },
      effect: "restrict",
      choices: ["cancel", "delete"],
      default: "cancel",
    },
  ],
  kept: 0,
  token: "0123456789abcdef",
  records: [{ type: "channel", key: "1048577" }],
});

describe("impact requests", () => {
  it("should resolve an apply with no options after the Core applies it", async () => {
    const { client } = fakeCore({ status: 200, body: EMPTY_APPLIED_PLAN });
    const plan = await client.apply(change);
    expect(plan.entries).toEqual([]);
    expect(plan.token).toEqual("");
  });

  it("should skip the token check when the token option is undefined", async () => {
    const { client, sent } = fakeCore({ status: 200, body: CHANGED_PLAN });
    const planned = undefined as impact.Plan | undefined;
    const plan = await client.apply(change, { token: planned?.token });
    expect(plan.token).toEqual("0123456789abcdef");
    expect(mustAt(sent, 0).body).toMatchObject({ token: "" });
  });

  it("should keep the plan of a plan-changed error through encode and decode", () => {
    const decoded = errors.decode({ type: PlanChangedError.TYPE, data: CHANGED_PLAN });
    expect(decoded).toSatisfy(PlanChangedError.matches);
    const again = errors.decode(errors.encode(decoded)) as PlanChangedError;
    expect(again).toSatisfy(PlanChangedError.matches);
    expect(again.plan).toEqual(CHANGED_PLAN);
    expect(impact.planOf(again).token).toEqual("0123456789abcdef");
  });

  it("should send a pick under the text form of its record", async () => {
    const { client, sent } = fakeCore({ status: 200, body: CHANGED_PLAN });
    const record = { type: "ni_device", key: "01A2B3C4" } as const;
    await client.plan(change, { picks: [{ record, effect: "delete" }] });
    expect(mustAt(sent, 0).body).toMatchObject({
      picks: { "ni_device:01A2B3C4": "delete" },
    });
  });

  it("should throw a validation error for two picks on one record", async () => {
    const { client, sent } = fakeCore({ status: 200, body: CHANGED_PLAN });
    const record = { type: "ni_device", key: "01A2B3C4" } as const;
    const picks: impact.Pick[] = [
      { record, effect: "delete" },
      { record, effect: "detach" },
    ];
    await expect(client.apply(change, { picks })).rejects.toThrow(
      new ValidationError("two picks for the record ni_device:01A2B3C4"),
    );
    expect(sent).toEqual([]);
  });

  it("should return the plan of the response", async () => {
    const { client } = fakeCore({ status: 200, body: CHANGED_PLAN });
    expect((await client.plan(change)).token).toEqual("0123456789abcdef");
  });
});

describe("impact too large", () => {
  const file = new TextEncoder().encode('{"version":2,"type":"log","channels":[]}');
  const imported = impact.importFile(file, { filename: "Pressures.json" });
  const changeMessage =
    "the Core or a proxy on the way refused the change as too large";
  const fileMessage = "the Core or a proxy on the way refused the file as too large";
  it.each([
    {
      name: "a plan",
      send: (c: impact.Client) => c.plan(change),
      message: changeMessage,
    },
    {
      name: "an apply",
      send: (c: impact.Client) => c.apply(change),
      message: changeMessage,
    },
    {
      name: "the plan of an import",
      send: (c: impact.Client) => c.plan(imported),
      message: fileMessage,
    },
    {
      name: "the apply of an import",
      send: (c: impact.Client) => c.apply(imported),
      message: fileMessage,
    },
  ])(
    "should throw a TooLargeError with the HTTP 413 as its cause for $name",
    async ({ send, message }) => {
      const { client, sent } = fakeCore({ status: 413, body: "" });
      const err = await send(client).then(
        () => null,
        (e: unknown) => e,
      );
      expect(err).toBeInstanceOf(TooLargeError);
      expect(err).toHaveProperty("message", message);
      expect(err).toHaveProperty("cause", expect.any(RequestTooLarge));
      expect(sent).toHaveLength(1);
    },
  );

  const large = impact.editChannel(1048577, { handle: "a".repeat(REQUEST_SIZE_LIMIT) });
  it.each([
    { name: "a plan", send: (c: impact.Client) => c.plan(large) },
    { name: "an apply", send: (c: impact.Client) => c.apply(large) },
  ])(
    "should throw a TooLargeError before it sends $name of a change larger than the " +
      "Core takes",
    async ({ send }) => {
      const { client, sent } = fakeCore();
      const err = await send(client).then(
        () => null,
        (e: unknown) => e,
      );
      expect(err).toBeInstanceOf(TooLargeError);
      expect(err).toHaveProperty(
        "message",
        "the change is larger than the Core takes in one request",
      );
      expect(err).toHaveProperty(
        "cause",
        expect.objectContaining({ limit: REQUEST_SIZE_LIMIT }),
      );
      expect(sent).toEqual([]);
    },
  );
});
