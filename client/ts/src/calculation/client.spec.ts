// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, TimeSpan, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import { calculation } from "@/calculation";
import { channel } from "@/channel";
import { framer } from "@/framer";
import {
  AccessDeniedError,
  NotFoundError,
  PathError,
  type Synnax,
  ValidationError,
} from "@/index";
import { query } from "@/query";
import type { resource } from "@/resource";
import {
  createChannelGroup,
  createTestClient,
  createTestClientWithPolicy,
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
    expression: `return ${source.handle} * 2`,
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

// Retrieve on the framer type lets the reader stream, so its cache follows the Core.
const FRAMER = framer.TYPE_RESOURCE_ID;

const createReader = async (objects: resource.ID[], live = true): Promise<Synnax> => {
  const reader = await createTestClientWithPolicy(client, {
    name: "calculation reader",
    objects: live ? [...objects, FRAMER] : objects,
    actions: ["retrieve"],
  });
  if (live) await waitForStreamLive(reader.connection);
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
      expect(output.path).toEqual(`${folder.handle}.${name.toLowerCase()}`);
    });

    it("should give the output it makes a handle, a name, and a description", async () => {
      const handle = id.create();
      const c = await client.calculations.create({
        handle,
        name: "Two",
        description: "Twice one",
        expression: "return 2",
      });
      expect(await client.channels.retrieve(c.output)).toMatchObject({
        handle,
        name: "Two",
        description: "Twice one",
      });
    });

    it("should create several calculations in one request", async () => {
      const names = [id.create().toLowerCase(), id.create().toLowerCase()];
      const created = await client.calculations.create(
        names.map((name) => ({ name, expression: "return 1" })),
      );
      expect(created).toHaveLength(2);
      const outputs = await client.channels.retrieve(created.map((c) => c.output));
      expect(outputs.map((ch) => ch.handle)).toEqual(names);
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

    it("should refuse an input that names an output and a description", async () => {
      const output = await client.channels.create({
        name: id.create(),
        virtual: true,
        dataType: DataType.INT32,
      });
      await expect(
        client.calculations.create({
          output: output.key,
          expression: "return i32(1)",
          description: "Two",
        }),
      ).rejects.toThrow(
        "description: only a calculation that names no output makes one",
      );
      expect((await createTestClient().channels.retrieve(output.key)).description).toBe(
        "",
      );
    });

    it("should refuse an input that names an output and a name", async () => {
      const output = await client.channels.create({
        name: id.create(),
        virtual: true,
        dataType: DataType.INT32,
      });
      const made = id.create();
      const create = client.calculations.create([
        { name: made, expression: "return i32(1)" },
        { output: output.key, expression: "return i32(1)", name: "Two" },
      ]);
      const err = await create.then(() => null).catch((e: unknown) => e);
      expect(ValidationError.matches(err)).toBe(true);
      expect(err).toHaveProperty(
        "message",
        "calculations.1.name: only a calculation that names no output makes one",
      );
      // The refused create makes no output, though its first input made one.
      expect(await createTestClient().channels.retrieve([made])).toHaveLength(0);
    });

    it("should leave no calculation in the cache when the Core refuses it", async () => {
      const key = uuid.create();
      const watched = client.calculations.watch({ key });
      const answers: unknown[] = [];
      onTestFinished(watched.onChange((r) => answers.push(r)));
      let optimistic = false;
      await expect(
        client.calculations.create(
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

    it("should show the status to a watcher that never retrieves the output channel", async () => {
      const { calc: up } = await createReading();
      const upName = (await client.channels.retrieve(up.output)).handle;
      const down = await createCalculation(`return ${upName} + 1`);
      const watcher = createTestClient();
      await waitForStreamLive(watcher.connection);
      const send = spyOnSend(watcher);
      const first = await watcher.calculations.retrieve({
        key: down.key,
        includeStatus: true,
      });
      expect(first.status?.variant).not.toEqual("error");
      const live = watcher.calculations.watch({ key: down.key, includeStatus: true });
      onTestFinished(live.onChange(() => {}));
      await client.calculations.setExpression(up.key, `return "a"`);
      await expect
        .poll(() => expectLive(live.getCached()).status?.variant)
        .toEqual("error");
      const { status } = expectLive(live.getCached());
      expect(status?.message).toEqual(FAILED);
      expect(status?.description).toContain("type mismatch");
      // The upstream output changed its data type, so the channel cache may fetch
      // it. The watched output is never fetched.
      expect(JSON.stringify(requestsTo(send, "/channel/retrieve"))).not.toContain(
        String(down.output),
      );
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
        calculation.setExpression({ expression: `return ${next.handle}` }),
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
      "should show no primary in both sessions after a set to %s",
      async (value) => {
        const first = await newVirtualChannel(client);
        const second = await newVirtualChannel(client);
        const c = await client.calculations.create({
          name: id.create(),
          expression: `return ${first.handle} + ${second.handle}`,
        });
        const watcher = createTestClient();
        await watcher.connect();
        await waitForStreamLive(watcher.connection);
        await watcher.calculations.retrieve({ key: c.key });
        const local = client.calculations.watch({ key: c.key });
        const remote = watcher.calculations.watch({ key: c.key });
        const setPrimary = async (
          primary: channel.Key | null | undefined,
          expected: channel.Key | undefined,
        ): Promise<void> => {
          await client.calculations.dispatch(
            c.key,
            calculation.set({ path: ["primary"], value: primary }),
          );
          expect(expectLive(local.getCached()).primary).toBe(expected);
          await expect
            .poll(() => expectLive(remote.getCached()).primary)
            .toBe(expected);
        };
        await setPrimary(second.key, second.key);
        await setPrimary(value, undefined);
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
      const expression = `return ${next.handle}`;
      await client.calculations.dispatch(
        calc.key,
        calculation.setExpression({ expression }),
      );
      await expect
        .poll(() => live.getCached())
        .toMatchObject({ expression, reads: [next.key] });
      expect(requestsTo(send, "/calculation/retrieve")).toEqual([]);
    });

    it("should apply the units that the Core sets on the stream at a first unit", async () => {
      const source = await newVirtualChannel(client);
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.handle} + 1psi`,
      });
      const watcher = createTestClient();
      await watcher.connect();
      await waitForStreamLive(watcher.connection);
      await watcher.calculations.retrieve({ key: calc.key });
      const live = watcher.calculations.watch({ key: calc.key });
      expect(live.getCached()).toMatchObject({ units: [] });
      const send = spyOnSend(watcher);
      await client.channels.dispatch(
        source.key,
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "bar" }),
      );
      await expect
        .poll(() => live.getCached())
        .toMatchObject({ units: [{ channel: source.key, unit: 65535 }] });
      expect(requestsTo(send, "/calculation/retrieve")).toEqual([]);
    });

    it("should cache the expression and output data type that another client sets", async () => {
      const { calc, source } = await createReading();
      const reader = createTestClient();
      await waitForStreamLive(reader.connection);
      await reader.calculations.retrieve({ key: calc.key });
      await reader.channels.retrieve(calc.output);
      const calcs = reader.calculations.watch({ key: calc.key });
      const chans = reader.channels.watch({ key: calc.output });
      for (const w of [calcs, chans]) onTestFinished(w.onChange(() => {}));
      const next = `return ${source.handle} > 1`;
      await client.calculations.setExpression(calc.key, next);
      await expect.poll(() => expectLive(calcs.getCached()).expression).toEqual(next);
      await expect
        .poll(() => expectLive(chans.getCached()).dataType.toString())
        .toEqual(DataType.BOOLEAN.toString());
      expect(
        (await reader.calculations.retrieve({ key: calc.key })).expression,
      ).toEqual(next);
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

  describe("read by a reader that cannot retrieve it", () => {
    it("should show the output as calculated, with no calculation key", async () => {
      const { calc } = await createReading();
      const reader = await createReader([channel.TYPE_RESOURCE_ID]);
      const ch = await reader.channels.retrieve(calc.output);
      expect(ch.calculated).toBe(true);
      expect(ch.payload.calculation).toBeUndefined();
      await expect(reader.calculations.retrieve({ key: calc.key })).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should get no calculation key from the stream when it changes", async () => {
      const { calc, source } = await createReading();
      const reader = await createReader([channel.TYPE_RESOURCE_ID]);
      await reader.channels.retrieve(calc.output);
      const watched = reader.channels.watch({ key: calc.output });
      onTestFinished(watched.onChange(() => {}));
      await client.calculations.setExpression(calc.key, `return i64(${source.handle})`);
      await expect
        .poll(() => expectLive(watched.getCached()).dataType.toString())
        .toEqual(DataType.INT64.toString());
      const ch = expectLive(watched.getCached());
      expect(ch.calculated).toBe(true);
      expect(ch.payload.calculation).toBeUndefined();
    });

    it("should get no key without access to a channel that it reads", async () => {
      const { calc } = await createReading();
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
