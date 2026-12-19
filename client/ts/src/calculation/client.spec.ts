// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, TimeSpan, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { calculation } from "@/calculation";
import type { channel } from "@/channel";
import { NotFoundError, PathError, type Synnax } from "@/index";
import { query } from "@/query";
import {
  createChannelGroup,
  createTestClient,
  expectLive,
  failRequests,
  holdChanges,
  holdResponses,
  isRetrieveOf,
  newVirtualChannel,
  requestsTo,
  spyOnSend,
  waitForCacheCurrent,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

const FAILED = "Failed to compile calculation";

const createCalculation = async (
  expression = "return 1",
): Promise<calculation.Calculation> =>
  await client.calculations.create({ name: id.create(), expression });

/** Reads c with a client that holds nothing in its cache. */
const storedOf = async (
  c: calculation.Calculation,
  includeStatus?: boolean,
): Promise<calculation.Calculation> =>
  await createTestClient().calculations.retrieve({ key: c.key, includeStatus });

/**
 * @returns a calculation that reads a channel. A delete of the channel makes the Core
 * write an error status to the calculation.
 */
const createReading = async (): Promise<{
  calc: calculation.Calculation;
  source: channel.Channel;
}> => {
  const source = await newVirtualChannel(client);
  const calc = await client.calculations.create({
    name: id.create(),
    expression: `return ${source.name} * 2`,
  });
  return { calc, source };
};

/**
 * @returns a client that holds output and fails each read of it with "read failed". A
 * fetch of a channel that another spec file changes can share the failed read, so the
 * client drops the internal error that the fetch reports.
 */
const createFailingReader = async (output: channel.Key): Promise<Synnax> => {
  const failed = new Error("read failed");
  const reader = createTestClient({
    onInternalError: (err) => {
      if (err.cause !== failed) console.error(err);
    },
  });
  await reader.connect();
  await waitForCacheCurrent(reader);
  await reader.channels.retrieve(output);
  failRequests(reader, (target, req) => isRetrieveOf(target, req, [output]), failed);
  return reader;
};

describe("calculation", () => {
  describe("create", () => {
    it("should create a calculation that writes a virtual channel", async () => {
      const output = await newVirtualChannel(client);
      const c = await client.calculations.create({
        output: output.key,
        expression: "return 2",
      });
      expect(c.output).toEqual(output.key);
      expect(c.expression).toEqual("return 2");
      expect(await storedOf(c)).toEqual(c);
      expect((await client.channels.retrieve(output.key)).calculated).toBe(true);
    });

    it("should make a virtual output that the create names, typed by the expression", async () => {
      const { calc, source } = await createReading();
      const output = await client.channels.retrieve(calc.output);
      expect(output.virtual).toBe(true);
      expect(output.calculated).toBe(true);
      expect(output.dataType.equals(source.dataType)).toBe(true);
      expect(calc.reads).toEqual([source.key]);
    });

    it("should mark a primary that the create names", async () => {
      const first = await newVirtualChannel(client);
      const second = await newVirtualChannel(client);
      const c = await client.calculations.create({
        name: id.create(),
        expression: `return ${first.name} + ${second.name}`,
        primary: second.key,
      });
      expect(c).toMatchObject({ primary: second.key, primaryNamed: true });
      expect(await storedOf(c)).toMatchObject({ primaryNamed: true });
    });

    it("should mark a primary that the Core picks as automatic", async () => {
      const { calc, source } = await createReading();
      expect(calc).toMatchObject({ primary: source.key, primaryNamed: false });
      expect(await storedOf(calc)).toMatchObject({ primaryNamed: false });
    });

    it("should make the output in a group", async () => {
      const folder = await createChannelGroup(client);
      const name = id.create();
      const c = await client.calculations.create({
        name,
        group: folder.key,
        expression: "return 1",
      });
      const output = await client.channels.retrieve({
        key: c.output,
        includePath: true,
      });
      expect(output.path).toEqual(`${folder.name}.${name}`);
    });

    it("should give the output it makes a description", async () => {
      const c = await client.calculations.create({
        name: id.create(),
        description: "Twice one",
        expression: "return 2",
      });
      expect((await client.channels.retrieve(c.output)).description).toEqual(
        "Twice one",
      );
    });

    it("should create several calculations in one request", async () => {
      const names = [id.create(), id.create()];
      const created = await client.calculations.create(
        names.map((name) => ({ name, expression: "return 1" })),
      );
      expect(created).toHaveLength(2);
      const outputs = await client.channels.retrieve(created.map((c) => c.output));
      expect(outputs.map((ch) => ch.name)).toEqual(names);
    });

    it("should cache an input that names both an output and a name until the Core refuses it", async () => {
      const output = await newVirtualChannel(client);
      const local = createTestClient();
      const { responded, release } = holdResponses(local, "/calculation/create");
      const key = uuid.create();
      const cachedExpression = () => {
        const cached = local.calculations.watch({ key }).getCached();
        return query.isLive(cached) ? cached.expression : undefined;
      };
      const created = local.calculations.create({
        key,
        output: output.key,
        name: id.create(),
        expression: "return 2",
      });
      await expect.poll(cachedExpression).toEqual("return 2");
      await responded;
      release();
      await expect(created).rejects.toThrow(PathError);
      expect(cachedExpression()).toBeUndefined();
    });

    it("should refuse an input that names neither an output nor a name", async () => {
      await expect(
        client.calculations.create({ expression: "return 2" }),
      ).rejects.toThrow(PathError);
    });
  });

  describe("retrieve", () => {
    it("should retrieve the calculation that writes an output", async () => {
      const c = await createCalculation();
      expect(await client.calculations.retrieve({ output: c.output })).toEqual([c]);
    });

    it("should hold the status only when the retrieve asks for it", async () => {
      const { calc, source } = await createReading();
      await client.channels.delete(source.key);
      await expect
        .poll(async () => (await storedOf(calc, true)).status?.message, {
          interval: 200,
        })
        .toEqual(FAILED);
      const local = createTestClient();
      expect((await local.calculations.retrieve({ key: calc.key })).status).toBe(
        undefined,
      );
      const withStatus = await local.calculations.retrieve({
        key: calc.key,
        includeStatus: true,
      });
      expect(withStatus.status?.owner).toEqual(calculation.resourceID(calc.key));
    });

    it("should show a new status to a watcher with no retrieve", async () => {
      const { calc, source } = await createReading();
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      await local.calculations.retrieve({ key: calc.key, includeStatus: true });
      const live = local.calculations.watch({ key: calc.key, includeStatus: true });
      await client.channels.delete(source.key);
      await expect
        .poll(() => {
          const cached = live.getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toEqual(FAILED);
    });
  });

  describe("dispatch", () => {
    it("should set the expression", async () => {
      const c = await createCalculation();
      await client.calculations.dispatch(
        c.key,
        calculation.setExpression({ expression: "return 2" }),
      );
      expect((await storedOf(c)).expression).toEqual("return 2");
    });

    it("should set the expression from a client that never retrieved the calculation", async () => {
      const c = await createCalculation();
      await createTestClient().calculations.dispatch(
        c.key,
        calculation.setExpression({ expression: "return 2" }),
      );
      expect((await storedOf(c)).expression).toEqual("return 2");
    });

    it("should throw NotFoundError for a calculation that does not exist", async () => {
      await expect(
        client.calculations.dispatch(
          uuid.create(),
          calculation.setExpression({ expression: "return 2" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });

    it("should show the new expression in the cache before the Core answers", async () => {
      const c = await createCalculation();
      const live = client.calculations.watch({ key: c.key });
      const sent = client.calculations.dispatch(
        c.key,
        calculation.setExpression({ expression: "return 2" }),
      );
      expect(expectLive(live.getCached()).expression).toEqual("return 2");
      await sent;
    });

    it("should keep the expression of the last set", async () => {
      const c = await createCalculation();
      await client.calculations.setExpression(c.key, "return 2");
      await createTestClient().calculations.setExpression(c.key, "return 3");
      expect((await storedOf(c)).expression).toEqual("return 3");
    });

    it("should set the operations", async () => {
      const c = await createCalculation();
      const operations: calculation.Operation[] = [
        { type: "avg", duration: TimeSpan.seconds(5) },
      ];
      await client.calculations.dispatch(
        c.key,
        calculation.set({ path: ["operations"], value: operations }),
      );
      expect((await storedOf(c)).operations).toEqual(operations);
    });

    it("should leave a watcher's calculation equal to the stored one after several actions", async () => {
      const { calc } = await createReading();
      const next = await newVirtualChannel(client);
      const watcher = createTestClient();
      await watcher.connect();
      await waitForStreamLive(watcher.connection);
      await watcher.calculations.retrieve({ key: calc.key });
      const live = watcher.calculations.watch({ key: calc.key });
      await client.calculations.dispatch(calc.key, [
        calculation.setExpression({ expression: `return ${next.name}` }),
        calculation.set({
          path: ["operations"],
          value: [{ type: "avg", duration: TimeSpan.seconds(5) }],
        }),
      ]);
      const stored = await storedOf(calc);
      expect(stored.reads).toEqual([next.key]);
      await expect.poll(() => live.getCached()).toEqual(stored);
    });

    it.each([undefined, null])(
      "should show the primary that the Core picks in both sessions after a set to %s",
      async (value) => {
        const first = await newVirtualChannel(client);
        const second = await newVirtualChannel(client);
        const c = await client.calculations.create({
          name: id.create(),
          expression: `return ${first.name} + ${second.name}`,
        });
        const watcher = createTestClient();
        await watcher.connect();
        await waitForStreamLive(watcher.connection);
        await watcher.calculations.retrieve({ key: c.key });
        const local = client.calculations.watch({ key: c.key });
        const remote = watcher.calculations.watch({ key: c.key });
        const setPrimary = async (
          primary: channel.Key | null | undefined,
          expected: channel.Key,
          named: boolean,
        ): Promise<void> => {
          await client.calculations.dispatch(
            c.key,
            calculation.set({ path: ["primary"], value: primary }),
          );
          expect(expectLive(local.getCached())).toMatchObject({
            primary: expected,
            primaryNamed: named,
          });
          await expect
            .poll(() => expectLive(remote.getCached()))
            .toMatchObject({ primary: expected, primaryNamed: named });
        };
        await setPrimary(second.key, second.key, true);
        await setPrimary(value, first.key, false);
      },
    );

    it("should apply the reads that the Core sets on the stream after an expression edit", async () => {
      const { calc, source } = await createReading();
      const next = await newVirtualChannel(client);
      const watcher = createTestClient();
      await watcher.connect();
      await waitForStreamLive(watcher.connection);
      await watcher.calculations.retrieve({ key: calc.key });
      const live = watcher.calculations.watch({ key: calc.key });
      expect(live.getCached()).toMatchObject({ reads: [source.key] });
      const send = spyOnSend(watcher);
      const expression = `return ${next.name}`;
      await client.calculations.dispatch(
        calc.key,
        calculation.setExpression({ expression }),
      );
      await expect
        .poll(() => live.getCached())
        .toMatchObject({ expression, reads: [next.key] });
      expect(requestsTo(send, "/calculation/retrieve")).toEqual([]);
    });
  });

  describe("delete", () => {
    it("should delete a calculation and keep its output", async () => {
      const c = await createCalculation();
      await client.calculations.delete(c.key);
      expect(await client.calculations.retrieve({ output: c.output })).toEqual([]);
      const output = await createTestClient().channels.retrieve(c.output);
      expect(output.calculated).toBe(false);
    });
  });

  describe("cached output", () => {
    it("should cache the new data type of the output before the echo", async () => {
      const streamed = createTestClient();
      const changes = holdChanges(streamed);
      await streamed.connect();
      await waitForCacheCurrent(streamed);
      const c = await createCalculation();
      await streamed.channels.retrieve(c.output);
      changes.engage();
      await streamed.calculations.setExpression(c.key, "return 1.5");
      const cached = await streamed.channels.retrieve(c.output);
      expect(cached.dataType).toEqual(DataType.FLOAT64);
    });

    it("should read no channel when the client does not cache the output", async () => {
      const fresh = createTestClient();
      const c = await createCalculation();
      const send = spyOnSend(fresh);
      await fresh.calculations.setExpression(c.key, "return 2");
      expect(
        send.mock.calls.filter(([target, req]) =>
          isRetrieveOf(target, req, [c.output]),
        ),
      ).toEqual([]);
      expect((await storedOf(c)).expression).toEqual("return 2");
    });

    it("should throw the error of the read of the output after the Core sets the expression", async () => {
      const c = await createCalculation();
      const reader = await createFailingReader(c.output);
      await expect(
        reader.calculations.setExpression(c.key, "return 2"),
      ).rejects.toThrow("read failed");
      expect((await storedOf(c)).expression).toEqual("return 2");
    });

    it("should cache the calculation and data type of an existing output before the echo of a create", async () => {
      const streamed = createTestClient();
      const changes = holdChanges(streamed);
      await streamed.connect();
      await waitForCacheCurrent(streamed);
      const output = await newVirtualChannel(client);
      await streamed.channels.retrieve(output.key);
      changes.engage();
      const c = await streamed.calculations.create({
        output: output.key,
        expression: "return 1",
      });
      const cached = await streamed.channels.retrieve(output.key);
      const stored = await createTestClient().channels.retrieve(output.key);
      expect(cached.calculated).toBe(true);
      expect(cached.payload.calculation).toEqual(c.key);
      expect(cached.dataType).toEqual(DataType.INT64);
      expect(cached.dataType).toEqual(stored.dataType);
      expect(stored.calculated).toBe(true);
    });

    it("should read no channel when the client does not cache the output of a create", async () => {
      const fresh = createTestClient();
      const output = await newVirtualChannel(client);
      const send = spyOnSend(fresh);
      await fresh.calculations.create({ output: output.key, expression: "return 1" });
      expect(
        send.mock.calls.filter(([target, req]) =>
          isRetrieveOf(target, req, [output.key]),
        ),
      ).toEqual([]);
    });

    it("should throw the error of the read of the output after the Core creates the calculation", async () => {
      const output = await newVirtualChannel(client);
      const reader = await createFailingReader(output.key);
      const input = { output: output.key, expression: "return 1" };
      await expect(reader.calculations.create(input)).rejects.toThrow("read failed");
      expect(
        await createTestClient().calculations.retrieve({ output: output.key }),
      ).toMatchObject([{ expression: "return 1" }]);
      await expect(createTestClient().calculations.create(input)).rejects.toThrow(
        "already writes",
      );
    });

    it("should cache the output with no calculation before the echo of a delete", async () => {
      const streamed = createTestClient();
      const changes = holdChanges(streamed);
      await streamed.connect();
      await waitForCacheCurrent(streamed);
      const c = await createCalculation();
      expect((await streamed.channels.retrieve(c.output)).calculated).toBe(true);
      changes.engage();
      await streamed.calculations.delete(c.key);
      const cached = await streamed.channels.retrieve(c.output);
      const stored = await createTestClient().channels.retrieve(c.output);
      expect(cached.calculated).toBe(false);
      expect(cached.payload.calculation).toBeUndefined();
      expect(cached.dataType).toEqual(stored.dataType);
      expect(stored.calculated).toBe(false);
    });

    it("should throw the error of the read of the output after the Core deletes the calculation", async () => {
      const c = await createCalculation();
      const reader = await createFailingReader(c.output);
      await expect(reader.calculations.delete(c.key)).rejects.toThrow("read failed");
      expect(
        await createTestClient().calculations.retrieve({ output: c.output }),
      ).toEqual([]);
      await expect(
        createTestClient().calculations.delete(c.key),
      ).resolves.toBeUndefined();
    });
  });
});

describe("windowZ", () => {
  it("should keep no duration when none is given", () => {
    expect(calculation.windowZ.parse({}).duration).toBeUndefined();
  });

  it.each([0, -1])("should refuse a duration of %d", (duration) => {
    expect(calculation.windowZ.safeParse({ duration }).success).toBe(false);
  });

  it("should keep a positive duration", () => {
    const { duration } = calculation.windowZ.parse({ duration: TimeSpan.seconds(5) });
    expect(duration?.equals(TimeSpan.seconds(5))).toBe(true);
  });
});
