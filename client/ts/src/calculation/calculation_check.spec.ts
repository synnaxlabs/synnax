// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { calculation } from "@/calculation";
import { channel } from "@/channel";
import { framer } from "@/framer";
import { AccessDeniedError, type Synnax, ValidationError } from "@/index";
import { query } from "@/query";
import type { resource } from "@/resource";
import {
  createTestClient,
  createTestClientWithPolicy,
  expectLive,
  newVirtualChannel,
  requestsTo,
  spyOnSend,
  waitForStreamLive,
} from "@/testutil";

const root = createTestClient();

const createCalculation = async (
  expression: string,
): Promise<calculation.Calculation> =>
  await root.calculations.create({ name: id.create(), expression });

// Retrieve on the framer type lets the reader stream, so its cache follows the Core.
const FRAMER = framer.TYPE_RESOURCE_ID;

const createReader = async (objects: resource.ID[], live = true): Promise<Synnax> => {
  const reader = await createTestClientWithPolicy(root, {
    name: "check",
    objects: live ? [...objects, FRAMER] : objects,
    actions: ["retrieve"],
  });
  if (live) await waitForStreamLive(reader.connection);
  return reader;
};

const statusOf = (client: Synnax, key: calculation.Key) =>
  client.calculations.watch({ key, includeStatus: true }).getCached();

describe("Check: a calculation", () => {
  describe("read by a reader that cannot retrieve it", () => {
    it("should show the output as calculated, with no key or expression", async () => {
      const src = await newVirtualChannel(root);
      const calc = await createCalculation(`return ${src.name} * 2`);
      const reader = await createReader([channel.TYPE_RESOURCE_ID]);
      const ch = await reader.channels.retrieve(calc.output);
      expect(ch.calculated).toBe(true);
      expect(ch.payload.calculation).toBeUndefined();
      expect(ch.expression).toEqual("");
      await expect(reader.calculations.retrieve({ key: calc.key })).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should get no key or expression from the stream when it changes", async () => {
      const src = await newVirtualChannel(root);
      const calc = await createCalculation(`return ${src.name} * 2`);
      const reader = await createReader([channel.TYPE_RESOURCE_ID]);
      await reader.channels.retrieve(calc.output);
      const watched = reader.channels.watch({ key: calc.output });
      const stop = watched.onChange(() => {});
      try {
        await root.calculations.setExpression(calc.key, `return i64(${src.name})`);
        await expect
          .poll(() => expectLive(watched.getCached()).dataType.toString())
          .toEqual(DataType.INT64.toString());
        const ch = expectLive(watched.getCached());
        expect(ch.calculated).toBe(true);
        expect(ch.payload.calculation).toBeUndefined();
        expect(ch.expression).toEqual("");
      } finally {
        stop();
      }
    });

    it("should get no key without access to a channel that it reads", async () => {
      const src = await newVirtualChannel(root);
      const calc = await createCalculation(`return ${src.name} * 2`);
      const reader = await createReader(
        [channel.resourceID(calc.output), { type: "calculation", key: "" }],
        false,
      );
      const ch = await reader.channels.retrieve(calc.output);
      expect(ch.calculated).toBe(true);
      expect(ch.payload.calculation).toBeUndefined();
      await expect(reader.calculations.retrieve({ key: calc.key })).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });
  });

  describe("status", () => {
    it("should reach a watcher that never retrieves the output channel", async () => {
      const src = await newVirtualChannel(root);
      const up = await createCalculation(`return ${src.name} * 2`);
      const upName = (await root.channels.retrieve(up.output)).name;
      const down = await createCalculation(`return ${upName} + 1`);
      const watcher = createTestClient();
      await waitForStreamLive(watcher.connection);
      const send = spyOnSend(watcher);
      const first = await watcher.calculations.retrieve({
        key: down.key,
        includeStatus: true,
      });
      expect(first.status?.variant).not.toEqual("error");
      const stop = watcher.calculations
        .watch({ key: down.key, includeStatus: true })
        .onChange(() => {});
      try {
        await root.calculations.setExpression(up.key, `return "a"`);
        await expect
          .poll(() => expectLive(statusOf(watcher, down.key)).status?.variant)
          .toEqual("error");
        const { status } = expectLive(statusOf(watcher, down.key));
        expect(status?.message).toEqual("Failed to compile calculation");
        expect(status?.description).toContain("type mismatch");
        // The upstream output changed its data type, so the channel cache may fetch
        // it. The watched output is never fetched.
        expect(JSON.stringify(requestsTo(send, "/channel/retrieve"))).not.toContain(
          String(down.output),
        );
      } finally {
        stop();
      }
    });
  });

  describe("create refused by the Core", () => {
    it("should leave no calculation in the cache", async () => {
      const key = uuid.create();
      const watched = root.calculations.watch({ key });
      const answers: unknown[] = [];
      const stop = watched.onChange((r) => answers.push(r));
      let optimistic = false;
      try {
        await expect(
          root.calculations.create(
            { key, name: id.create(), expression: "return nope" },
            {
              onOptimistic: () => void (optimistic = query.isLive(watched.getCached())),
            },
          ),
        ).rejects.toSatisfy(ValidationError.matches);
        expect(optimistic).toBe(true);
        expect(query.isLive(watched.getCached())).toBe(false);
        expect(answers.some((a) => query.isLive(a as query.Cached<object>))).toBe(true);
        expect(query.isLive(answers.at(-1) as query.Cached<object>)).toBe(false);
      } finally {
        stop();
      }
    });
  });

  describe("cache after another client changes the expression", () => {
    it("should hold the new expression and the new output data type", async () => {
      const src = await newVirtualChannel(root);
      const calc = await createCalculation(`return ${src.name} * 2`);
      const reader = createTestClient();
      await waitForStreamLive(reader.connection);
      await reader.calculations.retrieve({ key: calc.key });
      await reader.channels.retrieve(calc.output);
      const calcs = reader.calculations.watch({ key: calc.key });
      const chans = reader.channels.watch({ key: calc.output });
      const stops = [calcs.onChange(() => {}), chans.onChange(() => {})];
      try {
        const next = `return ${src.name} > 1`;
        await root.calculations.setExpression(calc.key, next);
        await expect.poll(() => expectLive(calcs.getCached()).expression).toEqual(next);
        await expect
          .poll(() => expectLive(chans.getCached()).dataType.toString())
          .toEqual(DataType.BOOLEAN.toString());
        expect(
          (await reader.calculations.retrieve({ key: calc.key })).expression,
        ).toEqual(next);
      } finally {
        stops.forEach((s) => s());
      }
    });
  });
});
