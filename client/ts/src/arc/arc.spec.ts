// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { crdt, id, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { assert, beforeAll, describe, expect, it, vi } from "vitest";

import { arc } from "@/arc";
import { channel } from "@/channel";
import { AccessDeniedError, NotFoundError, ValidationError } from "@/index";
import { query } from "@/query";
import { status } from "@/status";
import { task } from "@/task";
import {
  createTestClient,
  createTestClientWithPolicy,
  expectLive,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

const textOf = (a: arc.Arc): arc.text.Text => {
  if (a.source.mode !== "text") throw new Error("expected a text-mode Arc");
  return a.source.text;
};

const newTextArc = (name: string): arc.New => ({
  name,
  type: "automation",
  source: { mode: "text" },
});

describe("arc", () => {
  describe("retrieve", () => {
    it("should retrieve an arc by its name", async () => {
      const created = await client.arcs.create(newTextArc(`named-arc-${id.create()}`));
      const retrieved = await client.arcs.retrieve(created.name);
      expect(retrieved.key).toEqual(created.key);
    });

    it("should retrieve arcs by search term", async () => {
      const prefix = `searchable-arc-${id.create()}`;
      const names = [`${prefix}-1`, `${prefix}-2`];
      await client.arcs.create(names.map((name) => newTextArc(name)));
      const results = await client.arcs.retrieve({ searchTerm: prefix });
      expect(results.map((a) => a.name).sort()).toEqual(names);
    });

    it("should retrieve arcs by where", async () => {
      const prefix = `where-arc-${id.create()}`;
      const [a, b] = await client.arcs.create([
        newTextArc(`${prefix}-a`),
        newTextArc(`${prefix}-b`),
      ]);
      const res = await client.arcs.retrieve({
        where: { name: { regex: `^${prefix}` }, not: { key: { eq: a.key } } },
      });
      expect(res.map(({ key }) => key)).toEqual([b.key]);
    });

    it("should store a module's compile status under its status key", async () => {
      // The Core writes the status after the create commits, and the cached answer
      // reaches it through the change stream.
      const created = await client.arcs.create({
        name: `status_module_${id.create()}`,
        type: "module",
        source: { mode: "text", text: { raw: "export func f() i64 { return 1 }" } },
      });
      await expect
        .poll(async () => await client.arcs.status.retrieve(created.key))
        .toMatchObject({ message: "Compiled", name: created.name });
    });

    it("should throw a NotFoundError for a missing key in a key list", async () => {
      const created = await client.arcs.create(newTextArc(`missing-${id.create()}`));
      const missing = uuid.create();
      await expect(client.arcs.retrieve([created.key, missing])).rejects.toThrow(
        new NotFoundError(`Arc with key ${missing} not found`),
      );
    });

    it("should retrieve Arcs by a list of names in a flat filter", async () => {
      const names = [`flat-${id.create()}`, `flat-${id.create()}`];
      const created = await Promise.all(
        names.map(async (n) => await client.arcs.create(newTextArc(n))),
      );
      const res = await client.arcs.retrieve({ name: names });
      expect(res.map(({ key }) => key).sort()).toEqual(
        created.map(({ key }) => key).sort(),
      );
    });

    it("should omit missing keys from a filter on keys", async () => {
      const created = await client.arcs.create(newTextArc(`missing-${id.create()}`));
      const res = await client.arcs.retrieve({ key: [created.key, uuid.create()] });
      expect(res.map(({ key }) => key)).toEqual([created.key]);
    });
  });

  // A dispatch posts its ops to the Core, and the materialized text reaches this
  // client's cache through the change stream, so reads after one poll. The stream must
  // be live before the first dispatch: a missed echo leaves the dispatch outstanding
  // and the cache pinned to the pre-dispatch document.
  describe("dispatch", () => {
    beforeAll(async () => {
      await waitForStreamLive(client.connection);
    });

    it("materializes insert_char ops into the document's raw text", async () => {
      const created = await client.arcs.create(newTextArc(`dispatch-${id.create()}`));
      const gen = new crdt.Text(2);
      const ops = gen.insert(0, "hello").map((op) => arc.insertChar(op));
      await client.arcs.dispatch(created.key, ops);
      await expect
        .poll(async () => {
          const res = await client.arcs.retrieve(created.key);
          return textOf(res).raw;
        })
        .toEqual("hello");
    });

    it("replaces the text of a text-mode Arc", async () => {
      const created = await client.arcs.create({
        ...newTextArc(`set-text-${id.create()}`),
        source: { mode: "text", text: { raw: "export func f() i64 { return 1 }" } },
      });
      const next = "export func g() i64 { return 2 }";
      await client.arcs.setText(created.key, next);
      await expect
        .poll(
          async () => textOf(await createTestClient().arcs.retrieve(created.key)).raw,
        )
        .toEqual(next);
      await client.arcs.setText(created.key, "");
      await expect
        .poll(
          async () => textOf(await createTestClient().arcs.retrieve(created.key)).raw,
        )
        .toEqual("");
    });

    it("throws NotFoundError when setting the text of a missing Arc", async () => {
      await expect(client.arcs.setText(uuid.create(), "x")).rejects.toThrow(
        NotFoundError,
      );
    });

    it("refuses to set the text of a graph-mode Arc", async () => {
      const created = await client.arcs.create({
        name: `set-text-graph-${id.create()}`,
        type: "automation",
        source: { mode: "graph" },
      });
      await expect(client.arcs.setText(created.key, "x")).rejects.toThrow(
        ValidationError,
      );
    });

    it("drops deleted characters from the materialized raw text", async () => {
      const created = await client.arcs.create(newTextArc(`dispatch-${id.create()}`));
      const gen = new crdt.Text(2);
      const insertOps = gen.insert(0, "hello").map((op) => arc.insertChar(op));
      const deleteOps = gen.delete(0, 1).map((op) => arc.deleteChar(op));
      await client.arcs.dispatch(created.key, [...insertOps, ...deleteOps]);
      await expect
        .poll(async () => textOf(await client.arcs.retrieve(created.key)).raw)
        .toEqual("ello");
    });

    it("reclaims tombstoned characters via a forget_chars dispatch", async () => {
      const created = await client.arcs.create(newTextArc(`dispatch-${id.create()}`));
      const gen = new crdt.Text(2);
      const insertOps = gen.insert(0, "hello").map((op) => arc.insertChar(op));
      const deletes = gen.delete(4, 1); // delete the trailing "o" (a leaf tombstone)
      await client.arcs.dispatch(created.key, [
        ...insertOps,
        ...deletes.map((op) => arc.deleteChar(op)),
      ]);
      await client.arcs.dispatch(created.key, [
        arc.forgetChars({ ids: deletes.map((op) => op.id) }),
      ]);
      await expect
        .poll(async () => {
          const text = textOf(await client.arcs.retrieve(created.key));
          return {
            raw: text.raw,
            deletes: text.doc.deletes.length,
            inserts: text.doc.inserts.length,
          };
        })
        .toEqual({ raw: "hell", deletes: 0, inserts: 4 });
    });
  });

  describe("task", () => {
    const attachTask = async (arcKey: arc.Key): Promise<task.Task> => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      return await rack.createTask({
        name: `arc-task-${id.create()}`,
        type: "arc",
        config: { arcKey },
      });
    };

    it("resolves null for an arc with no task", async () => {
      const created = await client.arcs.create(newTextArc(`task-none-${id.create()}`));
      expect(await client.arcs.task.retrieve(created.key)).toBeNull();
    });

    it("resolves null for an arc that does not exist", async () => {
      expect(await client.arcs.task.retrieve(uuid.create())).toBeNull();
    });

    it("resolves null for an arc whose task runs another arc", async () => {
      const owner = await client.arcs.create(newTextArc(`task-own-${id.create()}`));
      const other = await client.arcs.create(newTextArc(`task-other-${id.create()}`));
      await attachTask(owner.key);
      expect(await client.arcs.task.retrieve(other.key)).toBeNull();
    });

    it("retrieves the task attached to an arc and caches the answer", async () => {
      const created = await client.arcs.create(newTextArc(`task-${id.create()}`));
      const tsk = await attachTask(created.key);
      const res = await client.arcs.task.retrieve(created.key);
      expect(res?.key).toEqual(tsk.key);
      expect(res?.config).toMatchObject({ key: expect.any(String) });
      const cached = client.arcs.task.watch(created.key).getCached();
      expect(expectLive(cached)?.key).toEqual(tsk.key);
    });

    it("delivers a task attached while subscribed", async () => {
      const created = await client.arcs.create(newTextArc(`task-sub-${id.create()}`));
      const off = client.arcs.task.watch(created.key).onChange(vi.fn());
      try {
        expect(await client.arcs.task.retrieve(created.key)).toBeNull();
        await waitForStreamLive(client.connection);
        const tsk = await attachTask(created.key);
        await expect
          .poll(() => {
            const cached = client.arcs.task.watch(created.key).getCached();
            return query.isLive(cached) && cached?.key === tsk.key;
          })
          .toBe(true);
      } finally {
        off();
      }
    });

    it("recomposes the cached answer when the task's status changes", async () => {
      const created = await client.arcs.create(
        newTextArc(`task-status-${id.create()}`),
      );
      const tsk = await attachTask(created.key);
      const off = client.arcs.task.watch(created.key).onChange(vi.fn());
      try {
        const res = await client.arcs.task.retrieve(created.key);
        expect(res?.key).toEqual(tsk.key);
        await waitForStreamLive(client.connection);
        await client.statuses.set(
          status.create<ReturnType<typeof task.statusDetailsZ>>({
            owner: task.resourceID(tsk.key),
            variant: "error",
            message: "Task failed",
            details: {
              running: false,
              cmd: "",
              configHash: "",
              data: {},
            },
          }),
        );
        await expect
          .poll(() => {
            const cached = client.arcs.task.watch(created.key).getCached();
            return (
              query.isLive(cached) &&
              cached?.status?.variant === "error" &&
              cached.status.message === "Task failed"
            );
          })
          .toBe(true);
      } finally {
        off();
      }
    });
  });

  describe("retrieveChanges", () => {
    it("should return nothing before the task is deployed", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`changes-${id.create()}`));
      await client.arcs.updateTask(created.key, { rack: rack.key });
      expect(await client.arcs.retrieveChanges(created.key)).toEqual([]);
    });

    it("should name the automation edited after its deploy", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`changes-${id.create()}`));
      const tsk = await client.arcs.updateTask(created.key, { rack: rack.key });
      assert(tsk != null);
      await client.statuses.set(
        status.create<ReturnType<typeof task.statusDetailsZ>>({
          owner: task.resourceID(tsk.key),
          variant: "success",
          message: "Task running",
          details: {
            running: true,
            cmd: "",
            configHash: tsk.configHash,
            rack: rack.key,
            data: {},
          },
        }),
      );
      const gen = new crdt.Text(2);
      const ops = gen.insert(0, "on -> off").map((op) => arc.insertChar(op));
      await client.arcs.dispatch(created.key, ops);
      await expect
        .poll(async () => await client.arcs.retrieveChanges(created.key))
        .toEqual([{ type: "automation", path: "", kind: "changed" }]);
    });

    it("should return nothing for a module", async () => {
      const created = await client.arcs.create({
        name: `changes_module_${id.create()}`,
        type: "module",
        source: { mode: "text", text: { raw: "export func f() i64 { return 1 }" } },
      });
      expect(await client.arcs.retrieveChanges(created.key)).toEqual([]);
    });
  });

  describe("retrieveAffectedPrograms", () => {
    // An automation that compares a channel in psi with 50psi.
    const createReader = async (): Promise<[channel.Channel, arc.Arc]> => {
      const [input, output] = await client.channels.create([
        { name: `p_${id.create()}`, dataType: "float32", virtual: true, unit: "psi" },
        { name: `high_${id.create()}`, dataType: "boolean", virtual: true },
      ]);
      const reader = await client.arcs.create({
        name: `reader-${id.create()}`,
        type: "automation",
        source: {
          mode: "text",
          text: { raw: `${input.handle} > 50psi -> ${output.handle}` },
        },
      });
      return [input, reader];
    };

    it("should name what a corrected label changes", async () => {
      const [input, reader] = await createReader();
      const actions = [channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "bar" })];
      await expect
        .poll(
          async () =>
            await client.arcs.retrieveAffectedPrograms({ channel: input.key, actions }),
        )
        .toEqual({
          programs: [
            {
              record: arc.resourceID(reader.key),
              name: reader.name,
              changes: [
                {
                  line: 1,
                  message: "50psi is 3.44738 bar",
                  refused: false,
                  blocking: false,
                },
              ],
            },
          ],
          hidden: 0,
          unitMoves: [],
        });
      expect((await client.channels.retrieve(input.key)).unit).toBe("psi");
    });

    it("should name what a new unit stops, and nothing for one that converts", async () => {
      const [input, reader] = await createReader();
      const retrieve = async (unit: string) =>
        await client.arcs.retrieveAffectedPrograms({
          channel: input.key,
          actions: [channel.setUnit({ unit })],
        });
      await expect
        .poll(async () => await retrieve("V"))
        .toEqual({
          programs: [
            {
              record: arc.resourceID(reader.key),
              name: reader.name,
              changes: [
                {
                  line: 0,
                  message: "skips each new sample, since V does not convert to psi",
                  refused: false,
                  blocking: false,
                },
              ],
            },
          ],
          hidden: 0,
          unitMoves: [{ channel: input.key, name: input.name, old: "psi", new: "V" }],
        });
      expect(await retrieve("bar")).toMatchObject({ programs: [], hidden: 0 });
      expect((await client.channels.retrieve(input.key)).unit).toBe("psi");
    });

    describe("of another data type", () => {
      // A task on an int16 channel that an automation copies to another int16 channel.
      const createCopier = async (): Promise<[channel.Channel, arc.Arc, task.Task]> => {
        const [input, output] = await client.channels.create(
          ["level", "copy"].map((name) => ({
            name: `${name}_${id.create()}`,
            dataType: "int16",
            virtual: true,
          })),
        );
        const copier = await client.arcs.create({
          name: `copier-${id.create()}`,
          type: "automation",
          source: {
            mode: "text",
            text: { raw: `${input.handle} -> ${output.handle}` },
          },
        });
        const { key: rack } = await client.racks.create({
          name: `rack-${id.create()}`,
        });
        const { key: device } = await client.labjack.devices.create({
          rack,
          name: `t7-${id.create()}`,
          serial: Math.floor(Math.random() * 0xfffffffe) + 1,
          connection: "LJM_ctUSB",
          model: "t7",
        });
        const read = await client.tasks.create({
          name: `read-${id.create()}`,
          type: "labjack_read",
          config: {
            device,
            channels: [
              { key: "a", type: "analog", port: "AIN0", range: 10, channel: input.key },
            ],
          },
        });
        return [input, copier, read];
      };

      // The list that names only the copier.
      const refuses = ([input, copier]: [channel.Channel, arc.Arc, ...unknown[]]) => ({
        programs: [
          {
            record: arc.resourceID(copier.key),
            name: copier.name,
            changes: [
              {
                line: 1,
                message: expect.stringContaining(`type mismatch: ${input.handle}`),
                refused: true,
                blocking: false,
              },
            ],
          },
        ],
        hidden: 0,
        unitMoves: [],
      });

      it("should name what an edit of the type stops", async () => {
        const made = await createCopier();
        await expect
          .poll(
            async () =>
              await client.arcs.retrieveAffectedPrograms({
                channel: made[0].key,
                actions: [channel.set({ path: ["data_type"], value: "float64" })],
              }),
          )
          .toEqual(refuses(made));
      });

      it("should name what a deploy of a task stops, and change nothing", async () => {
        const made = await createCopier();
        await expect
          .poll(
            async () =>
              await client.arcs.retrieveAffectedPrograms({ tasks: [made[2].key] }),
          )
          .toEqual(refuses(made));
        const { dataType } = await client.channels.retrieve(made[0].key);
        expect(dataType.toString()).toBe("int16");
      });
    });

    it("should name nothing for an Arc that reads its channels in their units", async () => {
      const [, reader] = await createReader();
      expect(await client.arcs.retrieveAffectedPrograms({ arc: reader.key })).toEqual({
        programs: [],
        hidden: 0,
        unitMoves: [],
      });
    });
  });

  describe("updateTask", () => {
    it("should make the arc read its channels in their units", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const [input, output] = await client.channels.create([
        { name: `p_${id.create()}`, dataType: "float32", virtual: true },
        { name: `high_${id.create()}`, dataType: "boolean", virtual: true },
      ]);
      const { key } = await client.arcs.create({
        name: `before-units-${id.create()}`,
        type: "automation",
        source: {
          mode: "text",
          text: { raw: `${input.handle} > 50psi -> ${output.handle}` },
        },
      });
      await client.arcs.updateTask(key, { rack: rack.key });
      await client.channels.dispatch(
        input.key,
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "bar" }),
      );
      const read = async () => await createTestClient().arcs.retrieve(key);
      expect(arc.ignoresUnits(await read())).toBe(true);
      await client.arcs.updateTask(key, { useUnits: true });
      expect(arc.ignoresUnits(await read())).toBe(false);
    });

    it("creates the task stamped with the arc's hash", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`set-rack-${id.create()}`));
      const tsk = await client.arcs.updateTask(created.key, { rack: rack.key });
      expect(tsk).not.toBeNull();
      expect(tsk?.rack).toEqual(rack.key);
      expect(tsk?.type).toEqual("arc");
      expect(tsk?.config.arcKey).toEqual(created.key);
      expect(tsk?.config.hash).not.toEqual("");
      expect((await client.arcs.task.retrieve(created.key))?.key).toEqual(tsk?.key);
    });

    it("finds the task through the task client by its Arc", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const deployed = await client.arcs.create(newTextArc(`by-arc-${id.create()}`));
      const other = await client.arcs.create(newTextArc(`by-arc-${id.create()}`));
      const tsk = await client.arcs.updateTask(deployed.key, { rack: rack.key });
      await client.arcs.updateTask(other.key, { rack: rack.key });
      const found = await client.tasks.retrieve({ arcs: [deployed.key] });
      expect(found.map(({ key }) => key)).toEqual([tsk?.key]);
    });

    it("reuses the task across rebinds and rack moves", async () => {
      const rackA = await client.racks.create({ name: `rack-${id.create()}` });
      const rackB = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`move-${id.create()}`));
      const first = await client.arcs.updateTask(created.key, { rack: rackA.key });
      const moved = await client.arcs.updateTask(created.key, { rack: rackB.key });
      expect(moved?.key).toEqual(first?.key);
      expect(moved?.rack).toEqual(rackB.key);
    });

    it("restamps the hash when the program changed", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`restamp-${id.create()}`));
      const first = await client.arcs.updateTask(created.key, { rack: rack.key });
      const gen = new crdt.Text(2);
      const ops = gen.insert(0, "on -> off").map((op) => arc.insertChar(op));
      await client.arcs.dispatch(created.key, ops);
      const second = await client.arcs.updateTask(created.key, { rack: rack.key });
      expect(second?.key).toEqual(first?.key);
      expect(second?.config.hash).not.toEqual(first?.config.hash);
    });

    it("unbinds the Arc by deleting its task", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`clear-rack-${id.create()}`));
      const tsk = await client.arcs.updateTask(created.key, { rack: rack.key });
      if (tsk == null) throw new Error("expected a deployment task");
      await client.arcs.updateTask(created.key, { unbind: true });
      // The task cache may briefly serve the deleted task until the delete signal
      // lands, so poll for the rejection.
      await expect
        .poll(async () => {
          try {
            await client.tasks.retrieve(tsk.key);
            return false;
          } catch {
            return true;
          }
        })
        .toBe(true);
      expect((await client.arcs.retrieve(created.key)).key).toEqual(created.key);
    });

    it("stops serving the unbound task from the cache", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`uncache-${id.create()}`));
      const tsk = await client.arcs.updateTask(created.key, { rack: rack.key });
      if (tsk == null) throw new Error("expected a deployment task");
      // Caching both the task and its status arms the cached fast-path, so a
      // retrieve after the rack is cleared answers locally instead of asking the Core.
      await client.tasks.retrieve(tsk.key);
      await client.arcs.updateTask(created.key, { unbind: true });
      await expect(client.tasks.retrieve(tsk.key)).rejects.toThrow();
    });

    it("defaults a new task to auto performance", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`auto-${id.create()}`));
      const tsk = await client.arcs.updateTask(created.key, { rack: rack.key });
      expect(tsk?.config.performance).toEqual("auto");
    });

    it("sets the performance and keeps it across a rack move", async () => {
      const rackA = await client.racks.create({ name: `rack-${id.create()}` });
      const rackB = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`perf-${id.create()}`));
      const first = await client.arcs.updateTask(created.key, { rack: rackA.key });
      const set = await client.arcs.updateTask(created.key, { performance: "high" });
      expect(set?.key).toEqual(first?.key);
      expect(set?.config.performance).toEqual("high");
      expect(set?.configHash).not.toEqual(first?.configHash);
      const moved = await client.arcs.updateTask(created.key, { rack: rackB.key });
      expect(moved?.config.performance).toEqual("high");
    });

    it("rejects the performance of an arc with no rack", async () => {
      const created = await client.arcs.create(newTextArc(`no-rack-${id.create()}`));
      await expect(
        client.arcs.updateTask(created.key, { performance: "low" }),
      ).rejects.toThrow("cannot set the task settings of an arc with no rack");
    });

    it("rejects a rack of 0", async () => {
      const created = await client.arcs.create(newTextArc(`rack-0-${id.create()}`));
      await expect(client.arcs.updateTask(created.key, { rack: 0 })).rejects.toThrow();
    });

    it("rejects an unbind with a rack", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(
        newTextArc(`unbind-rack-${id.create()}`),
      );
      await expect(
        client.arcs.updateTask(created.key, { unbind: true, rack: rack.key }),
      ).rejects.toThrow("must be empty when unbinding");
    });

    it("sets auto start and keeps the performance", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`auto-${id.create()}`));
      const first = await client.arcs.updateTask(created.key, {
        rack: rack.key,
        performance: "high",
      });
      expect(first?.config.autoStart).toBe(false);
      const set = await client.arcs.updateTask(created.key, { autoStart: true });
      expect(set?.key).toEqual(first?.key);
      expect(set?.config.autoStart).toBe(true);
      expect(set?.config.performance).toEqual("high");
    });

    it("caches new task settings before the Core answers", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`early-${id.create()}`));
      await client.arcs.updateTask(created.key, { rack: rack.key });
      await client.arcs.task.retrieve(created.key);
      const pending = client.arcs.updateTask(created.key, {
        autoStart: true,
        performance: "high",
      });
      const cached = expectLive(client.arcs.task.watch(created.key).getCached());
      expect(cached?.config.autoStart).toBe(true);
      expect(cached?.config.performance).toEqual("high");
      await pending;
    });

    it("restores the cached task settings when the Core rejects them", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`undo-${id.create()}`));
      await client.arcs.updateTask(created.key, { rack: rack.key });
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [arc.resourceID(""), task.resourceID("")],
        actions: ["retrieve"],
      });
      await userClient.arcs.task.retrieve(created.key);
      await expect(
        userClient.arcs.updateTask(created.key, { autoStart: true }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
      const cached = expectLive(userClient.arcs.task.watch(created.key).getCached());
      expect(cached?.config.autoStart).toBe(false);
    });

    it("restores each setting of two rejected updates that overlap", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`overlap-${id.create()}`));
      await client.arcs.updateTask(created.key, { rack: rack.key });
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [arc.resourceID(""), task.resourceID("")],
        actions: ["retrieve"],
      });
      const before = await userClient.arcs.task.retrieve(created.key);
      const first = userClient.arcs.updateTask(created.key, { autoStart: true });
      const second = userClient.arcs.updateTask(created.key, { performance: "high" });
      await Promise.all([
        expect(first).rejects.toSatisfy(AccessDeniedError.matches),
        expect(second).rejects.toSatisfy(AccessDeniedError.matches),
      ]);
      const cached = expectLive(userClient.arcs.task.watch(created.key).getCached());
      expect(cached?.config.autoStart).toBe(false);
      expect(cached?.config.performance).toBe(before?.config.performance);
    });

    it("leaves the task untouched when the subject may not set the rack", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`denied-${id.create()}`));
      const tsk = await client.arcs.updateTask(created.key, { rack: rack.key });
      if (tsk == null) throw new Error("expected a deployment task");
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [arc.resourceID(""), task.resourceID("")],
        actions: ["retrieve"],
      });
      await expect(
        userClient.arcs.updateTask(created.key, { rack: rack.key }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
      const surviving = await client.tasks.retrieve(tsk.key);
      expect(surviving.rack).toEqual(rack.key);
    });
  });

  describe("rename", () => {
    beforeAll(async () => {
      await waitForStreamLive(client.connection);
    });

    it("renames the arc and its task", async () => {
      const fresh = createTestClient();
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`rename-${id.create()}`));
      const deployed = await client.arcs.updateTask(created.key, { rack: rack.key });
      if (deployed == null) throw new Error("expected a deployment task");
      const name = `renamed-${id.create()}`;
      await client.arcs.rename(created.key, name);
      expect((await fresh.arcs.retrieve(created.key)).name).toEqual(name);
      await expect
        .poll(async () => (await fresh.tasks.retrieve(deployed.key)).name)
        .toEqual(name);
    });

    it("leaves the arc and its task unchanged when the name is used", async () => {
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const taken = await client.arcs.create(newTextArc(`taken-${id.create()}`));
      const created = await client.arcs.create(newTextArc(`rename-${id.create()}`));
      const deployed = await client.arcs.updateTask(created.key, { rack: rack.key });
      if (deployed == null) throw new Error("expected a deployment task");
      await expect(client.arcs.rename(created.key, taken.name)).rejects.toThrow(
        "is already used in this folder",
      );
      const fresh = createTestClient();
      expect((await fresh.arcs.retrieve(created.key)).name).toEqual(created.name);
      expect((await fresh.tasks.retrieve(deployed.key)).name).toEqual(deployed.name);
    });
  });

  describe("module", () => {
    const newModule = (name: string): arc.New => ({
      name,
      type: "module",
      source: { mode: "text" },
    });

    it("should make the handle of a module from its name", async () => {
      const suffix = id.create();
      const created = await client.arcs.create(newModule(`Pump Start ${suffix}`));
      expect(created.handle).toEqual(`pump_start_${suffix.toLowerCase()}`);
      expect(await client.arcs.retrieve({ handle: created.handle })).toEqual([created]);
    });

    it("should refuse a handle that another module has in other letters", async () => {
      const handle = `m_${id.create()}`;
      await client.arcs.create({ ...newModule(id.create()), handle });
      const created = client.arcs.create({
        ...newModule(id.create()),
        handle: handle.toUpperCase(),
      });
      await expect(created).rejects.toSatisfy(ValidationError.matches);
      await expect(created).rejects.toThrow(`handle "${handle}" is already used`);
    });

    it("should drop the channel lists that a record holds, as the Core sets them", async () => {
      const name = `listed-arc-${id.create()}`;
      const created = await client.arcs.create({
        ...newTextArc(name),
        reads: [1],
        writes: [2],
      });
      expect(created.name).toEqual(name);
      expect(created.reads).toEqual([]);
      expect(created.writes).toEqual([]);
    });

    it("should follow the name with the handle of a module that is renamed", async () => {
      const created = await client.arcs.create(newModule(uniqueName("m")));
      const name = uniqueName("Pump Start");
      await client.arcs.rename(created.key, name);
      const renamed = await createTestClient().arcs.retrieve(created.key);
      expect(renamed.name).toEqual(name);
      expect(renamed.handle).toEqual(name.toLowerCase().replaceAll(" ", "_"));
    });
  });

  describe("task sync", () => {
    // The writing client's task cache still holds the pre-dispatch copy, so assertions
    // read through a fresh client to reach the Core. That client learns of a rewrite
    // through the task set signal.
    it("rewrites the task config when a dispatch changes the content", async () => {
      const fresh = createTestClient();
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`sync-${id.create()}`));
      const deployed = await client.arcs.updateTask(created.key, { rack: rack.key });
      if (deployed == null) throw new Error("expected a deployment task");
      const gen = new crdt.Text(2);
      const ops = gen.insert(0, "x -> y").map((op) => arc.insertChar(op));
      await client.arcs.dispatch(created.key, ops);
      await expect
        .poll(async () => (await fresh.tasks.retrieve(deployed.key)).configHash)
        .not.toEqual(deployed.configHash);
      const synced = await fresh.tasks.retrieve(deployed.key);
      expect(synced.config.hash).not.toEqual(deployed.config.hash);
    });

    it("restores the deployed config when an edit is undone", async () => {
      const fresh = createTestClient();
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const created = await client.arcs.create(newTextArc(`undo-${id.create()}`));
      const deployed = await client.arcs.updateTask(created.key, { rack: rack.key });
      if (deployed == null) throw new Error("expected a deployment task");
      const gen = new crdt.Text(2);
      const [op] = gen.insert(0, "x");
      await client.arcs.dispatch(created.key, [arc.insertChar(op)]);
      // Waiting for the edit to reach the task keeps the undo assertion from passing
      // against a config the insert has not touched yet.
      await expect
        .poll(async () => (await fresh.tasks.retrieve(deployed.key)).configHash)
        .not.toEqual(deployed.configHash);
      await client.arcs.dispatch(created.key, [arc.deleteChar({ id: op.id })]);
      await expect
        .poll(async () => (await fresh.tasks.retrieve(deployed.key)).configHash)
        .toEqual(deployed.configHash);
    });
  });

  describe("cache", () => {
    it("should report a Arc that another client deletes", async () => {
      const created = await client.arcs.create(
        newTextArc(`deleted-arc-${id.create()}`),
      );
      const other = createTestClient();
      await other.arcs.retrieve({ key: created.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.arcs.onDelete((key) => deleted.push(key));
      await client.arcs.delete(created.key);
      await expect.poll(() => deleted).toContain(created.key);
      stop();
    });
  });
});
