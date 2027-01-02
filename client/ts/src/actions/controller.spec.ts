// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  RequestTooLarge,
  Timeout,
  type UnaryClient,
  Unreachable,
} from "@synnaxlabs/freighter";
import {
  type destructor,
  errors,
  observe,
  scheduler,
  Series,
  sleep,
  TimeSpan,
  TimeStamp,
  zod,
} from "@synnaxlabs/x";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";
import * as z from "zod";

import { actions } from "@/actions";
import { batch } from "@/batch";
import { framer } from "@/framer";
import {
  AccessDeniedError,
  InternalError,
  MissingCredentialsError,
  NotCachedError,
  NotFoundError,
  QueryError,
  ReversalTooLargeError,
  TooLargeError,
  ValidationError,
} from "@/index";
import { query } from "@/query";
import { PushStreamer } from "@/testutil";

interface Doc {
  values: Record<string, number>;
}

type Action =
  | { type: "set"; key: string; value: number }
  | { type: "tag"; key: string; tag: string }
  | { type: "child"; key: string; value: number }
  | { type: "create"; doc: Doc }
  | { type: "invalid" }
  | { type: "noop" };

const reducer: actions.Reducer<Doc, Action> = (state, actions) => {
  let next = state;
  const inverse: Action[] = [];
  const targets = new Set<string>();
  for (const a of actions)
    if (a.type === "set") {
      const prev = next.values[a.key] ?? 0;
      next = { values: { ...next.values, [a.key]: a.value } };
      inverse.unshift({ type: "set", key: a.key, value: prev });
      targets.add(a.key);
    } else if (a.type === "child") {
      // Fails without its parent, as a set inside a field that another edit made does.
      if (next.values[a.key] == null) throw new Error(`no value at ${a.key}`);
      next = { values: { ...next.values, [`${a.key}.child`]: a.value } };
      targets.add(`${a.key}.child`);
    } else if (a.type === "tag")
      // Touches a target but contributes no inverse — covers the "marks
      // targets without producing reversible work" branch.
      targets.add(a.key);
    else if (a.type === "create") next = a.doc;
    else if (a.type === "invalid") throw new Error("the doc cannot hold the action");
  return { next, inverse, targets: [...targets] };
};

const frameZ = z.object({
  key: z.string(),
  dispatchKey: z.string(),
  seq: z.number().int().nonnegative(),
  actions: z.array(z.any()),
}) as unknown as z.ZodType<actions.Frame<string, Action>>;

/** A manually advanced clock, so coalesce-window tests need no real sleeps. */
const createFakeClock = () => {
  let current = TimeStamp.now();
  return {
    now: () => current,
    advance: (span: TimeSpan) => {
      current = current.add(span);
    },
  };
};

const setupStore = (
  opts: Partial<{
    isUndoable: (a: Action) => boolean;
    kindOf: (acts: Action[]) => string;
    compact: (acts: Action[]) => Action[];
    coalesceWindow: TimeSpan;
    stackCap: number;
    now: () => TimeStamp;
    fetch: (keys: string[]) => Promise<Fetched[] | query.Answer<Fetched>>;
    encode: (doc: Doc, actions: Action[]) => Action[];
    reduce: actions.Reducer<Doc, Action>;
    send: actions.SendDispatch<string, Action>;
    listed: (a: Action) => boolean;
  }> = {},
) => {
  const errors: Error[] = [];
  const onError = (error: Error) => errors.push(error);
  const docs = new query.Table<string, Doc>({
    name: "documents",
    onError,
    fetch: opts.fetch,
  });
  const epochs = new observe.Observer<number>();
  const downs = new observe.Observer<void>();
  const misses = new observe.Observer<void>();
  const send = vi.fn<actions.SendDispatch<string, Action>>(
    opts.send ?? (async () => []),
  );
  Object.assign(send, { check: opts.send?.check });
  const controller = new actions.Controller<string, Doc, Action>({
    store: docs,
    onError,
    onEpoch: (callback) => epochs.onChange(callback),
    onStreamDown: (callback) => downs.onChange(callback),
    onMissed: (callback) => misses.onChange(callback),
    applied: async () => {},
    reduce: opts.reduce ?? reducer,
    send,
    encode: opts.encode,
    isUndoable: opts.isUndoable,
    kindOf: opts.kindOf,
    compact: opts.compact,
    createOf: (a) => (a.type === "create" ? a.doc : undefined),
    coalesceWindow: opts.coalesceWindow,
    stackCap: opts.stackCap,
    now: opts.now,
    listed: opts.listed,
  });
  // A live change stream, so echoes arrive.
  epochs.notify(1);
  return { errors, docs, epochs, downs, misses, controller, send };
};

const set = (key: string, value: number): Action => ({ type: "set", key, value });

type Fetched = Doc & { key: string };

/**
 * A fetch that answers or fails only when the spec says, to hold a read in flight. The
 * nth fetch resolves through calls[n] and rejects through fails[n].
 */
const createHeldFetch = () => {
  const calls: Array<(answer: query.Answer<Fetched>) => void> = [];
  const fails: Array<(error: Error) => void> = [];
  const fetch = async (): Promise<query.Answer<Fetched>> =>
    await new Promise((resolve, reject) => {
      calls.push(resolve);
      fails.push(reject);
    });
  return { fetch, calls, fails };
};

/** A read of doc "k" at the seq. */
const readOf = (
  seq: number,
  values: Record<string, number>,
): query.Answer<Fetched> => ({ records: [{ key: "k", values }], seq });

interface HeldCall {
  actions: Action[];
  dispatchKey: string;
  /** Resolves the send with the actions the Core added to the dispatch. */
  resolve: (added?: Action[]) => void;
  reject: (error: Error) => void;
  refuse: (error: Error) => void;
}

/** A send that settles only when the spec says, to hold a dispatch pending. */
const createHeldSend = () => {
  const calls: HeldCall[] = [];
  const send: actions.SendDispatch<string, Action> = async (
    _,
    actions,
    dispatchKey,
    onResponseError,
  ) =>
    await new Promise<Action[]>((resolve, reject) =>
      calls.push({
        actions,
        dispatchKey,
        resolve: (added = []) => resolve(added),
        reject,
        refuse: (error) => {
          onResponseError?.(error);
          reject(error);
        },
      }),
    );
  return { send, calls };
};

const prime = (
  docs: query.Table<string, Doc>,
  key: string,
  values: Record<string, number> = {},
) => docs.set(key, { values });

/** The text that the Console shows for a reported InternalError. */
const statusOf = (error: Error) => {
  if (!InternalError.matchExact(error)) throw new Error("not an InternalError");
  const { message, subject, description } = error;
  return { message, subject, description };
};

const REFRESHES_ON_THEIR_OWN =
  "Views of documents refresh from the Core on their own. No action is needed.";

/** Records an undo entry that sets the field to value, with an inverse to previous. */
const recordSet = (
  controller: actions.Controller<string, Doc, Action>,
  key: string,
  field: string,
  value: number,
  previous: number,
  kind?: string,
): destructor.Destructor =>
  controller.recordEntry(
    key,
    [{ type: "set", key: field, value }],
    [{ type: "set", key: field, value: previous }],
    [field],
    kind,
  );

describe("actions.Controller", () => {
  describe("dispatch", () => {
    it("throws and sends nothing when the doc is not cached", async () => {
      const { controller, send } = setupStore();
      await expect(controller.dispatch("missing", [set("a", 1)])).rejects.toThrow(
        NotCachedError,
      );
      expect(send).not.toHaveBeenCalled();
    });

    it("applies the actions, sends them with a dispatch key, and records an undo entry", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 5 });
      expect(await controller.dispatch("k", [set("a", 9)])).toBe(true);
      expect(docs.get("k")).toEqual({ values: { a: 9 } });
      expect(send).toHaveBeenCalledWith("k", [set("a", 9)], expect.any(String));
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 5)]);
    });

    describe("an edit too large to send", () => {
      // refusing returns a sender whose transport refuses a value over 100.
      const refusing = () => {
        const refuse = (req: unknown) => {
          const { actions } = req as { actions: Action[] };
          if (actions.some((a) => a.type === "set" && a.value > 100))
            throw new RequestTooLarge("too large", { size: 2, limit: 1 });
        };
        const unary: UnaryClient = {
          use: () => {},
          checkSize: (_, req) => refuse(req),
          send: async (_, req, __, resZ) => {
            refuse(req);
            return resZ.parse({ actions: [] });
          },
        };
        return actions.sender<string, Action>(
          unary,
          "/dispatch",
          z.any(),
          z.object({ actions: z.array(z.any()) }),
        );
      };

      it("is refused before the doc or the undo stack changes", async () => {
        const { docs, controller, send } = setupStore({ send: refusing() });
        prime(docs, "k", { a: 5 });
        const changed = vi.fn();
        docs.subscribe(changed, "k");
        const edited = vi.fn();
        controller.onEdit(edited, "k");
        const error = await controller
          .dispatch("k", [set("a", 101)])
          .catch((e: unknown) => e);
        expect(TooLargeError.matches(error)).toBe(true);
        expect(changed).not.toHaveBeenCalled();
        expect(docs.get("k")).toEqual({ values: { a: 5 } });
        expect(controller.hasUndo("k")).toBe(false);
        expect(controller.hasPending("k")).toBe(false);
        expect(edited).not.toHaveBeenCalled();
        expect(send).not.toHaveBeenCalled();
      });

      it("is refused by send before the doc changes", async () => {
        const { docs, controller, send } = setupStore({ send: refusing() });
        prime(docs, "k", { a: 5 });
        const changed = vi.fn();
        docs.subscribe(changed, "k");
        await expect(controller.send("k", [set("a", 101)])).rejects.toThrow(
          TooLargeError,
        );
        expect(changed).not.toHaveBeenCalled();
        expect(controller.hasPending("k")).toBe(false);
        expect(send).not.toHaveBeenCalled();
      });

      it("drops a refused undo and skips to an entry on another part", async () => {
        const clock = createFakeClock();
        const { docs, controller } = setupStore({ send: refusing(), now: clock.now });
        prime(docs, "k", { a: 200, b: 1 });
        await controller.dispatch("k", [set("b", 2)]);
        clock.advance(TimeSpan.seconds(1));
        await controller.dispatch("k", [set("a", 1)]);
        clock.advance(TimeSpan.seconds(1));
        await controller.dispatch("k", [set("a", 3)]);
        await controller.undo("k");
        await expect(controller.undo("k")).rejects.toMatchObject({
          droppedOthers: false,
          othersLeft: true,
        });
        expect(docs.get("k")).toEqual({ values: { a: 1, b: 2 } });
        expect(await controller.undo("k")).toBe(true);
        expect(docs.get("k")).toEqual({ values: { a: 1, b: 1 } });
        expect(controller.hasUndo("k")).toBe(false);
      });

      it("skips an older entry on the part of a refused undo", async () => {
        const clock = createFakeClock();
        const { docs, controller } = setupStore({ send: refusing(), now: clock.now });
        prime(docs, "k", { a: 5 });
        controller.recordEntry("k", [set("a", 200)], [set("a", 5)], ["a"]);
        clock.advance(TimeSpan.seconds(1));
        prime(docs, "k", { a: 200 });
        await controller.dispatch("k", [set("a", 1)]);
        await expect(controller.undo("k")).rejects.toMatchObject({
          droppedOthers: true,
          othersLeft: false,
        });
        expect(await controller.undo("k")).toBe(false);
        expect(docs.get("k")).toEqual({ values: { a: 1 } });
      });

      it("drops a refused redo", async () => {
        const { docs, controller } = setupStore({ send: refusing() });
        prime(docs, "k", { a: 200 });
        controller.recordEntry("k", [set("a", 200)], [set("a", 5)], ["a"]);
        await controller.undo("k");
        await expect(controller.redo("k")).rejects.toMatchObject({
          droppedOthers: false,
          othersLeft: false,
        });
        expect(docs.get("k")).toEqual({ values: { a: 5 } });
        expect(controller.hasRedo("k")).toBe(false);
      });

      it("keeps the redo entries on the part of a refused undo", async () => {
        const clock = createFakeClock();
        const { docs, controller } = setupStore({ send: refusing(), now: clock.now });
        prime(docs, "k", { a: 200 });
        await controller.dispatch("k", [set("a", 1)]);
        clock.advance(TimeSpan.seconds(1));
        await controller.dispatch("k", [set("a", 3)]);
        await controller.undo("k");
        await expect(controller.undo("k")).rejects.toMatchObject({
          droppedOthers: false,
          othersLeft: false,
        });
        expect(await controller.redo("k")).toBe(true);
        expect(docs.get("k")).toEqual({ values: { a: 3 } });
      });

      it("keeps the undo entries on the part of a refused redo", async () => {
        const { docs, controller } = setupStore({ send: refusing() });
        prime(docs, "k", { a: 200 });
        controller.recordEntry("k", [set("a", 5)], [set("a", 4)], ["a"], "first");
        controller.recordEntry("k", [set("a", 200)], [set("a", 5)], ["a"], "second");
        await controller.undo("k");
        await expect(controller.redo("k")).rejects.toMatchObject({
          droppedOthers: false,
          othersLeft: false,
        });
        expect(await controller.undo("k")).toBe(true);
        expect(docs.get("k")).toEqual({ values: { a: 4 } });
      });

      it("counts no entry that another writer made stale", async () => {
        const { docs, controller } = setupStore({ send: refusing() });
        prime(docs, "k", { a: 200, b: 1, c: 1 });
        controller.recordEntry("k", [set("b", 1)], [set("b", 0)], ["b"], "first");
        controller.recordEntry("k", [set("a", 1)], [set("a", 200)], ["a"], "second");
        controller.applyRemote("k", 1, "foreign", [set("b", 7)]);
        await expect(controller.undo("k")).rejects.toMatchObject({
          droppedOthers: false,
          othersLeft: false,
        });
      });

      it("keeps the entry when the check fails for another reason", async () => {
        const { docs, controller } = setupStore({
          send: Object.assign(async () => [], {
            check: () => {
              throw new ValidationError("no such field");
            },
          }),
        });
        prime(docs, "k", { a: 1 });
        controller.recordEntry("k", [set("a", 1)], [set("a", 0)], ["a"]);
        await expect(controller.undo("k")).rejects.toThrow(ValidationError);
        expect(controller.hasUndo("k")).toBe(true);
      });

      it("drops an undo that only the send refuses", async () => {
        const { send, calls } = createHeldSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 1, b: 1 });
        controller.recordEntry("k", [set("b", 1)], [set("b", 0)], ["b"], "first");
        controller.recordEntry("k", [set("a", 1)], [set("a", 0)], ["a"], "second");
        const undone = controller.undo("k");
        calls[0].reject(new TooLargeError("too large"));
        const error = await undone.catch((e: unknown) => e);
        expect(ReversalTooLargeError.matchExact(error)).toBe(true);
        expect(TooLargeError.matches(error)).toBe(true);
        expect(error).toMatchObject({ droppedOthers: false, othersLeft: true });
        expect(docs.get("k")).toEqual({ values: { a: 1, b: 1 } });
        expect(controller.prepareUndo("k")?.actions).toEqual([set("b", 0)]);
        expect(controller.hasRedo("k")).toBe(false);
      });

      it("keeps an undo that is refused in a batch with other edits", async () => {
        const { send, calls } = createHeldSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 1 });
        controller.recordEntry("k", [set("a", 1)], [set("a", 0)], ["a"]);
        const first = controller.send("k", [set("c", 1)]);
        const undone = controller.undo("k");
        const last = controller.send("k", [set("d", 1)]);
        const settled = Promise.allSettled([undone, last]);
        calls[0].resolve();
        await first;
        await expect.poll(() => calls.length).toBe(2);
        calls[1].reject(new TooLargeError("too large"));
        const [{ reason }] = (await settled) as PromiseRejectedResult[];
        expect(TooLargeError.matches(reason)).toBe(true);
        expect(ReversalTooLargeError.matchExact(reason)).toBe(false);
        expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
      });

      it("throws a TooLargeError when only the send refuses it", async () => {
        const send = refusing();
        await expect(send("k", [set("a", 101)], "d")).rejects.toThrow(TooLargeError);
        expect(await send("k", [set("a", 1)], "d")).toEqual([]);
      });
    });

    it("sends nothing when no action changes the doc", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 5 });
      const before = docs.get("k");
      expect(await controller.dispatch("k", [{ type: "noop" }])).toBe(true);
      expect(send).not.toHaveBeenCalled();
      expect(docs.get("k")).toBe(before);
      expect(controller.hasPending("k")).toBe(false);
    });

    it("runs the preprocess option against the cached doc", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 3 });
      await controller.dispatch("k", [set("a", 4)], {
        preprocess: (doc, acts) => [...acts, set("b", doc.values.a)],
      });
      expect(docs.get("k")).toEqual({ values: { a: 4, b: 3 } });
      expect(send).toHaveBeenCalledWith(
        "k",
        [set("a", 4), set("b", 3)],
        expect.any(String),
      );
    });

    describe("unrecorded", () => {
      it("applies and sends the actions without an undo entry", async () => {
        const { docs, controller, send } = setupStore();
        prime(docs, "k", { a: 5 });
        expect(
          await controller.dispatch("k", [set("a", 9)], { unrecorded: true }),
        ).toBe(true);
        expect(docs.get("k")).toEqual({ values: { a: 9 } });
        expect(send).toHaveBeenCalledWith("k", [set("a", 9)], expect.any(String));
        expect(controller.hasUndo("k")).toBe(false);
      });

      it("makes an earlier entry that it touches stale, and leaves the others", async () => {
        const { docs, controller } = setupStore();
        prime(docs, "k", { a: 0, b: 0 });
        await controller.dispatch("k", [set("a", 1)]);
        await controller.dispatch("k", [set("b", 1)]);
        await controller.dispatch("k", [set("b", 2)], { unrecorded: true });
        expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
      });

      it("takes back its stale marks when the send fails", async () => {
        const { send, calls } = createHeldSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0 });
        const recorded = controller.dispatch("k", [set("a", 1)]);
        calls[0].resolve();
        await recorded;
        const unrecorded = controller.dispatch("k", [set("a", 2)], {
          unrecorded: true,
        });
        calls[1].reject(new Error("boom"));
        await expect(unrecorded).rejects.toThrow("boom");
        expect(docs.get("k")).toEqual({ values: { a: 1 } });
        expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
      });

      it("keeps the stale marks of a foreign change when its send fails", async () => {
        const { send, calls } = createHeldSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0, b: 0 });
        const recorded = controller.dispatch("k", [set("b", 1)]);
        calls[0].resolve();
        await recorded;
        controller.applyRemote("k", 1, calls[0].dispatchKey, calls[0].actions);
        const unrecorded = controller.dispatch("k", [set("a", 2)], {
          unrecorded: true,
        });
        controller.applyRemote("k", 2, "foreign", [set("b", 7)]);
        calls[1].reject(new Error("boom"));
        await expect(unrecorded).rejects.toThrow("boom");
        expect(controller.prepareUndo("k")).toBeNull();
      });
    });

    it("removes the local apply and the undo entry when the send fails", async () => {
      const { docs, controller } = setupStore({
        send: async () => {
          throw new Error("boom");
        },
      });
      prime(docs, "k", { a: 0 });
      await expect(controller.dispatch("k", [set("a", 1)])).rejects.toThrow("boom");
      expect(docs.get("k")).toEqual({ values: { a: 0 } });
      expect(controller.hasUndo("k")).toBe(false);
      expect(controller.hasPending("k")).toBe(false);
    });

    it("rejects and rolls back a dispatch when the controller has no send", async () => {
      const docs = new query.Table<string, Doc>({
        name: "documents",
        onError: () => {},
      });
      const controller = new actions.Controller<string, Doc, Action>({
        store: docs,
        onError: () => {},
        onEpoch: () => () => {},
        onStreamDown: () => () => {},
        onMissed: () => () => {},
        applied: async () => {},
        reduce: reducer,
      });
      prime(docs, "k", { a: 0 });
      await expect(controller.dispatch("k", [set("a", 1)])).rejects.toThrow(
        "these documents take no dispatches",
      );
      expect(docs.get("k")).toEqual({ values: { a: 0 } });
      expect(controller.hasUndo("k")).toBe(false);
      expect(controller.hasPending("k")).toBe(false);
    });

    it("keeps a foreign change that lands before a failed send", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0, b: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      controller.applyRemote("k", 1, "foreign", [set("b", 7)]);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 7 } });
      calls[0].reject(new Error("boom"));
      await expect(dispatched).rejects.toThrow("boom");
      expect(docs.get("k")).toEqual({ values: { a: 0, b: 7 } });
    });

    it("keeps an entry stale that a foreign change touched before a failed send", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0, b: 0 });
      const first = controller.dispatch("k", [set("b", 1)]);
      calls[0].resolve();
      await first;
      controller.applyRemote("k", 1, calls[0].dispatchKey, calls[0].actions);
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      controller.applyRemote("k", 2, "foreign", [set("b", 7)]);
      calls[1].reject(new Error("boom"));
      await expect(dispatched).rejects.toThrow("boom");
      expect(docs.get("k")).toEqual({ values: { a: 0, b: 7 } });
      expect(controller.prepareUndo("k")).toBeNull();
    });

    it.each(["undo", "redo"] as const)(
      "keeps an entry stale that a foreign change touched before a failed %s",
      async (side) => {
        const { send, calls } = createHeldSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0, b: 0 });
        recordSet(controller, "k", "b", 1, 0);
        recordSet(controller, "k", "a", 1, 0);
        if (side === "redo") controller.prepareUndo("k")?.commit();
        const reversed = controller[side]("k");
        controller.applyRemote("k", 1, "foreign", [set("b", 7)]);
        calls[0].reject(new Error("boom"));
        await expect(reversed).rejects.toThrow("boom");
        if (side === "undo") controller.prepareUndo("k")?.commit();
        expect(controller.prepareUndo("k")).toBeNull();
      },
    );

    it("keeps an edit live that it makes again on top of a foreign change", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0, b: 0, c: 0 });
      recordSet(controller, "k", "c", 1, 0);
      const failed = controller.dispatch("k", [set("a", 1)]);
      const queued = controller.dispatch("k", [set("b", 1)]);
      controller.applyRemote("k", 1, "foreign", [set("b", 7)]);
      calls[0].reject(new Error("boom"));
      await expect(failed).rejects.toThrow("boom");
      await vi.waitFor(() => expect(calls).toHaveLength(2));
      calls[1].resolve();
      await queued;
      expect(docs.get("k")).toEqual({ values: { a: 0, b: 1, c: 0 } });
      expect(controller.prepareUndo("k")?.actions).toEqual([set("b", 7)]);
    });

    it("holds the dispatch pending until its echo arrives", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      expect(controller.hasPending("k")).toBe(true);
      const dispatchKey = send.mock.calls[0][2];
      controller.applyRemote("k", 1, dispatchKey, [set("a", 1)]);
      expect(controller.hasPending("k")).toBe(false);
    });

    it("keeps an echoed dispatch from a fetch that read the Core before it", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      await docs.track(async (since) => {
        controller.applyRemote("k", 1, send.mock.calls[0][2], [set("a", 1)]);
        docs.ingest({ key: "k", values: { a: 0 } }, { since });
      });
      expect(docs.get("k")).toEqual({ values: { a: 1 } });
    });
  });

  describe("recordEntry", () => {
    it("is a no-op when targets is empty", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k");
      controller.recordEntry("k", [{ type: "set", key: "a", value: 1 }], [], []);
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("is a no-op when all forward actions are non-undoable", () => {
      const { docs, controller } = setupStore({
        isUndoable: (a) => a.type !== "noop",
      });
      prime(docs, "k");
      controller.recordEntry("k", [{ type: "noop" }], [], ["a"]);
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("derives kind via kindOf", () => {
      const kindOf = vi.fn((acts: Action[]) => acts[0].type);
      const { docs, controller } = setupStore({ kindOf });
      prime(docs, "k");
      recordSet(controller, "k", "a", 1, 0);
      expect(kindOf).toHaveBeenCalledTimes(1);
    });

    it("uses kindOverride when supplied without calling kindOf", () => {
      const kindOf = vi.fn(() => "auto");
      const { docs, controller } = setupStore({ kindOf });
      prime(docs, "k");
      recordSet(controller, "k", "a", 1, 0, "manual");
      expect(kindOf).not.toHaveBeenCalled();
    });

    it("clears the redo stack on a new entry", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      recordSet(controller, "k", "a", 1, 0);
      const undo = controller.prepareUndo("k");
      undo?.commit();
      expect(controller.hasRedo("k")).toBe(true);
      recordSet(controller, "k", "a", 2, 1);
      expect(controller.hasRedo("k")).toBe(false);
    });
  });

  describe("coalescing", () => {
    const push = (
      controller: actions.Controller<string, Doc, Action>,
      key: string,
      target: string,
      value: number,
      kind: string,
    ) => recordSet(controller, key, target, value, value - 1, kind);

    it("merges entries with same kind and same targets within the window", () => {
      const { docs, controller } = setupStore({ coalesceWindow: TimeSpan.SECOND });
      prime(docs, "k", { a: 0 });
      push(controller, "k", "a", 1, "move");
      push(controller, "k", "a", 2, "move");
      push(controller, "k", "a", 3, "move");
      // One coalesced entry — single undo clears the stack.
      const r = controller.prepareUndo("k");
      r?.commit();
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("does not merge across kinds", () => {
      const { docs, controller } = setupStore({ coalesceWindow: TimeSpan.SECOND });
      prime(docs, "k", { a: 0 });
      push(controller, "k", "a", 1, "move");
      push(controller, "k", "a", 2, "config");
      // Two entries — two undos required.
      controller.prepareUndo("k")?.commit();
      expect(controller.hasUndo("k")).toBe(true);
      controller.prepareUndo("k")?.commit();
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("does not merge when targets differ", () => {
      const { docs, controller } = setupStore({ coalesceWindow: TimeSpan.SECOND });
      prime(docs, "k", { a: 0, b: 0 });
      push(controller, "k", "a", 1, "move");
      push(controller, "k", "b", 1, "move");
      controller.prepareUndo("k")?.commit();
      expect(controller.hasUndo("k")).toBe(true);
      controller.prepareUndo("k")?.commit();
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("does not merge when the prior entry is older than the window", () => {
      const clock = createFakeClock();
      const { docs, controller } = setupStore({
        coalesceWindow: TimeSpan.NANOSECOND,
        now: clock.now,
      });
      prime(docs, "k", { a: 0 });
      push(controller, "k", "a", 1, "move");
      // Move the next entry's stamp past the 1ns window.
      clock.advance(TimeSpan.milliseconds(2));
      push(controller, "k", "a", 2, "move");
      controller.prepareUndo("k")?.commit();
      expect(controller.hasUndo("k")).toBe(true);
      controller.prepareUndo("k")?.commit();
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("preserves stack ordering when merging — newest inverse undoes first", () => {
      const { docs, controller } = setupStore({ coalesceWindow: TimeSpan.SECOND });
      prime(docs, "k", { a: 0 });
      push(controller, "k", "a", 1, "move");
      push(controller, "k", "a", 2, "move");
      const r = controller.prepareUndo("k");
      // The merged inverse should restore to the pre-first-push state.
      // First inverse runs the latest's inverse (a:1), then the prior's (a:0).
      expect(r?.actions.at(-1)).toEqual({
        type: "set",
        key: "a",
        value: 0,
      });
    });

    it("marks a merged entry stale when a remote touch lands mid-merge", () => {
      const { docs, controller } = setupStore({ coalesceWindow: TimeSpan.SECOND });
      prime(docs, "k", { a: 0 });
      push(controller, "k", "a", 1, "move");
      controller.markRemoteTouched("k", ["a"]);
      push(controller, "k", "a", 2, "move");
      // Undoing the merged entry would restore "a" to 0, wiping the remote
      // edit that landed between the two pushes.
      expect(controller.prepareUndo("k")).toBeNull();
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("trims to stackCap by dropping the oldest", () => {
      const clock = createFakeClock();
      const { docs, controller } = setupStore({
        coalesceWindow: TimeSpan.NANOSECOND,
        stackCap: 2,
        now: clock.now,
      });
      prime(docs, "k", { a: 0 });
      push(controller, "k", "a", 1, "k1");
      clock.advance(TimeSpan.milliseconds(2));
      push(controller, "k", "a", 2, "k2");
      clock.advance(TimeSpan.milliseconds(2));
      push(controller, "k", "a", 3, "k3");
      controller.prepareUndo("k")?.commit();
      controller.prepareUndo("k")?.commit();
      expect(controller.hasUndo("k")).toBe(false);
    });
  });

  describe("hold", () => {
    it("keeps a doc with pending edits through a trim", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k");
      prime(docs, "other");
      void controller.dispatch("k", [set("a", 1)]);
      await expect.poll(() => calls.length).toBe(1);
      docs.trim(docs.size);
      expect(docs.trim(0)).toEqual(["other"]);
    });

    it("trims a doc that only remote frames changed", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k");
      controller.applyRemote("k", 1, "remote", [set("a", 1)]);
      docs.trim(docs.size);
      expect(docs.trim(0)).toEqual(["k"]);
    });
  });

  describe("prepareUndo", () => {
    it("returns null when the stack is empty", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k");
      expect(controller.prepareUndo("k")).toBeNull();
    });

    it("returns the top entry's inverse and pushes a redo on commit", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      recordSet(controller, "k", "a", 1, 0);
      const r = controller.prepareUndo("k");
      expect(r?.actions).toEqual([{ type: "set", key: "a", value: 0 }]);
      r?.commit();
      expect(controller.hasUndo("k")).toBe(false);
      expect(controller.hasRedo("k")).toBe(true);
    });

    it("skips a stale top entry (target touched after the entry's ts)", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0, b: 0 });
      // Two entries, oldest first.
      recordSet(controller, "k", "a", 1, 0);
      recordSet(controller, "k", "b", 1, 0);
      // Mark "b" as remote-touched after its entry → top entry is stale.
      controller.markRemoteTouched("k", ["b"]);
      const r = controller.prepareUndo("k");
      // Walks past the stale "b" entry and returns "a"'s inverse.
      expect(r?.actions).toEqual([{ type: "set", key: "a", value: 0 }]);
    });

    it("returns null and drops stale entries when the entire stack is stale", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      recordSet(controller, "k", "a", 1, 0);
      controller.markRemoteTouched("k", ["a"]);
      expect(controller.prepareUndo("k")).toBeNull();
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("ignores a remote touch older than the entry", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      // Record the touch before the entry exists.
      controller.markRemoteTouched("k", ["a"]);
      recordSet(controller, "k", "a", 1, 0);
      // The entry was pushed after the touch — it is not stale.
      expect(controller.prepareUndo("k")?.actions).toEqual([
        { type: "set", key: "a", value: 0 },
      ]);
    });
  });

  describe("touches", () => {
    // Each edit targets its own field and touches "all".
    const setupTouches = () => {
      const store = setupStore({
        reduce: (state, acts) => ({ ...reducer(state, acts), touches: ["all"] }),
      });
      prime(store.docs, "k", { a: 0, b: 0 });
      return store;
    };
    const recordAll = (controller: actions.Controller<string, Doc, Action>) =>
      controller.recordEntry("k", [set("a", 1)], [set("a", 0)], ["all"]);

    it("makes an entry stale that targets what a remote frame touches", () => {
      const { controller } = setupTouches();
      recordAll(controller);
      controller.applyRemote("k", 1, "foreign", [set("b", 1)]);
      expect(controller.prepareUndo("k")).toBeNull();
    });

    it("makes an entry stale when a remote frame lands beside a pending edit", async () => {
      const { controller } = setupTouches();
      recordAll(controller);
      await controller.dispatch("k", [set("a", 2)]);
      controller.applyRemote("k", 1, "foreign", [set("b", 1)]);
      controller.prepareUndo("k")?.commit();
      expect(controller.prepareUndo("k")).toBeNull();
    });

    it("makes an entry stale that targets what an unrecorded edit touches", async () => {
      const { controller } = setupTouches();
      recordAll(controller);
      await controller.dispatch("k", [set("b", 1)], { unrecorded: true });
      expect(controller.prepareUndo("k")).toBeNull();
    });

    it("keeps an entry that only touches what a remote frame touches", async () => {
      const { controller } = setupTouches();
      await controller.dispatch("k", [set("a", 1)]);
      controller.applyRemote("k", 1, "foreign", [set("b", 1)]);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });
  });

  describe("prepareRedo", () => {
    it("returns null when the redo stack is empty", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k");
      expect(controller.prepareRedo("k")).toBeNull();
    });

    it("returns the original forward to re-apply, and pushes back to undo on commit", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      recordSet(controller, "k", "a", 1, 0);
      controller.prepareUndo("k")?.commit();
      const r = controller.prepareRedo("k");
      // Redo must re-apply the original forward, not the inverse.
      expect(r?.actions).toEqual([{ type: "set", key: "a", value: 1 }]);
      r?.commit();
      expect(controller.hasRedo("k")).toBe(false);
      expect(controller.hasUndo("k")).toBe(true);
    });

    it("skips a stale top entry (target touched after the entry's ts)", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0, b: 0 });
      // Two entries pushed then undone, oldest first into redo.
      recordSet(controller, "k", "a", 1, 0);
      recordSet(controller, "k", "b", 1, 0);
      controller.prepareUndo("k")?.commit();
      controller.prepareUndo("k")?.commit();
      // Mark "a" as remote-touched after its entry → top of redo is stale.
      controller.markRemoteTouched("k", ["a"]);
      const r = controller.prepareRedo("k");
      // Walks past the stale "a" entry and returns "b"'s forward.
      expect(r?.actions).toEqual([{ type: "set", key: "b", value: 1 }]);
    });

    it("returns null and drops stale entries when the entire redo stack is stale", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      recordSet(controller, "k", "a", 1, 0);
      controller.prepareUndo("k")?.commit();
      controller.markRemoteTouched("k", ["a"]);
      expect(controller.prepareRedo("k")).toBeNull();
      expect(controller.hasRedo("k")).toBe(false);
    });

    it("brings back what another writer put inside the value", async () => {
      // A set replaces the value and all that is inside it.
      const replace: actions.Reducer<Doc, Action> = (state, acts) => {
        const inside = Object.entries(state.values).filter(([key]) =>
          acts.some((a) => a.type === "set" && key === `${a.key}.child`),
        );
        const { next, inverse, targets } = reducer(state, acts);
        const values = { ...next.values };
        inside.forEach(([key]) => delete values[key]);
        const restored = inside.map(([key, value]): Action => ({
          type: "child",
          key: key.replace(".child", ""),
          value,
        }));
        return { next: { values }, inverse: [...inverse, ...restored], targets };
      };
      const { docs, controller } = setupStore({ reduce: replace });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      await controller.dispatch("k", [{ type: "child", key: "a", value: 7 }], {
        unrecorded: true,
      });
      expect(await controller.undo("k")).toBe(true);
      expect(docs.get("k")?.values).toEqual({ a: 0 });
      expect(await controller.redo("k")).toBe(true);
      expect(docs.get("k")?.values).toEqual({ a: 1, "a.child": 7 });
      expect(await controller.undo("k")).toBe(true);
      expect(docs.get("k")?.values).toEqual({ a: 0 });
    });

    it("ignores a remote touch older than the redo entry", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      controller.markRemoteTouched("k", ["a"]);
      recordSet(controller, "k", "a", 1, 0);
      controller.prepareUndo("k")?.commit();
      expect(controller.prepareRedo("k")?.actions).toEqual([
        { type: "set", key: "a", value: 1 },
      ]);
    });

    it("compacts the actions of an undo and a redo, not the entry", async () => {
      const compact = (acts: Action[]) =>
        actions.compact(
          acts,
          (a) => (a.type === "set" ? a.key : undefined),
          () => true,
        );
      const { docs, controller, send } = setupStore({ compact });
      prime(docs, "k", { a: 0, b: 0 });
      const tx = controller.transaction("k");
      for (let i = 1; i <= 5; i++)
        await controller.dispatch("k", [set("a", i), set("b", -i)]);
      await tx.commit({ gathers: true });
      send.mockClear();
      expect(await controller.undo("k")).toBe(true);
      expect(docs.get("k")?.values).toEqual({ a: 0, b: 0 });
      expect(await controller.redo("k")).toBe(true);
      expect(docs.get("k")?.values).toEqual({ a: 5, b: -5 });
      expect(await controller.undo("k")).toBe(true);
      expect(docs.get("k")?.values).toEqual({ a: 0, b: 0 });
      expect(send.mock.calls.map(([, acts]) => acts)).toEqual([
        [set("b", 0), set("a", 0)],
        [set("a", 5), set("b", -5)],
        [set("b", 0), set("a", 0)],
      ]);
    });

    it("undo → redo → undo cycle restores state correctly at each step", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      expect(docs.get("k")?.values.a).toBe(1);
      expect(await controller.undo("k")).toBe(true);
      expect(docs.get("k")?.values.a).toBe(0);
      expect(await controller.redo("k")).toBe(true);
      expect(docs.get("k")?.values.a).toBe(1);
      expect(await controller.undo("k")).toBe(true);
      expect(docs.get("k")?.values.a).toBe(0);
    });

    describe("a redo after another writer added a value", () => {
      // Sets every value of the doc, so a redo can change more than the edit did.
      const keysOf = (state: Doc, key: string): string[] =>
        key === "all" ? Object.keys(state.values) : [key];
      const setAll: actions.Reducer<Doc, Action> = (state, acts) =>
        reducer(
          state,
          acts.flatMap((a) =>
            a.type === "child"
              ? keysOf(state, a.key).map((key) => set(key, a.value))
              : [a],
          ),
        );
      const redoAfterAdd = async () => {
        const store = setupStore({ reduce: setAll });
        const { docs, controller } = store;
        prime(docs, "k", { a: 1 });
        await controller.dispatch("k", [{ type: "child", key: "all", value: 0 }]);
        expect(await controller.undo("k")).toBe(true);
        await controller.dispatch("k", [set("b", 2)], { unrecorded: true });
        expect(await controller.redo("k")).toBe(true);
        expect(docs.get("k")?.values).toEqual({ a: 0, b: 0 });
        return store;
      };

      it("undoes all that the redo did", async () => {
        const { docs, controller } = await redoAfterAdd();
        expect(await controller.undo("k")).toBe(true);
        expect(docs.get("k")?.values).toEqual({ a: 1, b: 2 });
      });

      it("keeps an edit that another writer made to that value after the redo", async () => {
        const { docs, controller } = await redoAfterAdd();
        await controller.dispatch("k", [set("b", 5)], { unrecorded: true });
        expect(await controller.undo("k")).toBe(false);
        expect(docs.get("k")?.values).toEqual({ a: 0, b: 5 });
      });
    });
  });

  describe("send queue", () => {
    // A send that waits on the returned gate before its first call settles.
    const createGatedSend = () => {
      const gate = Promise.withResolvers<void>();
      const send = vi.fn<actions.SendDispatch<string, Action>>(async () => {
        if (send.mock.calls.length === 1) await gate.promise;
        return [];
      });
      return { gate, send };
    };

    it("sends a dispatch at once when nothing is in flight", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const done = controller.dispatch("k", [set("a", 1)]);
      expect(send).toHaveBeenCalledTimes(1);
      expect(await done).toBe(true);
      expect(send.mock.calls[0][1]).toEqual([set("a", 1)]);
    });

    it("sends nothing for no actions", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.send("k", []);
      expect(send).not.toHaveBeenCalled();
      expect(controller.hasPending("k")).toBe(false);
    });

    it("holds the actions the Core added once a send resolves", async () => {
      const { docs, controller, send } = setupStore({
        send: async () => [set("b", 9)],
      });
      prime(docs, "k", { a: 0 });
      await controller.send("k", [set("a", 1)]);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 9 } });
      const [[, , dispatchKey]] = send.mock.calls;
      controller.applyRemote("k", 1, dispatchKey, [set("a", 1), set("b", 9)]);
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 9 } });
    });

    it("sends dispatches made during an in-flight send as one batch after it settles", async () => {
      const { gate, send } = createGatedSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const two = controller.dispatch("k", [set("a", 2)]);
      const three = controller.dispatch("k", [set("b", 3)]);
      expect(send).toHaveBeenCalledTimes(1);
      gate.resolve();
      expect(await Promise.all([one, two, three])).toEqual([true, true, true]);
      expect(send).toHaveBeenCalledTimes(2);
      const [[, first, firstKey], [, batch, batchKey]] = send.mock.calls;
      expect(first).toEqual([set("a", 1)]);
      expect(batch).toEqual([set("a", 2), set("b", 3)]);
      expect(batchKey).not.toEqual(firstKey);
      expect(docs.get("k")).toEqual({ values: { a: 2, b: 3 } });
    });

    it("sends dispatches for different documents in parallel", async () => {
      const { send } = createGatedSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k1", { a: 0 });
      prime(docs, "k2", { a: 0 });
      void controller.dispatch("k1", [set("a", 1)]);
      void controller.dispatch("k2", [set("a", 1)]);
      expect(send.mock.calls.map(([key]) => key)).toEqual(["k1", "k2"]);
    });

    it("holds nothing pending once the echo of a batch arrives", async () => {
      const { gate, send } = createGatedSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const two = controller.dispatch("k", [set("b", 2)]);
      const three = controller.dispatch("k", [set("c", 3)]);
      gate.resolve();
      await Promise.all([one, two, three]);
      const [[, first, firstKey], [, batch, batchKey]] = send.mock.calls;
      controller.applyRemote("k", 1, firstKey, first);
      controller.applyRemote("k", 2, batchKey, batch);
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 2, c: 3 } });
      expect(controller.hasUndo("k")).toBe(true);
    });

    // Fails the sends whose call numbers are listed, counting from 1.
    const createFailingSend = (...failing: number[]) => {
      const send = vi.fn<actions.SendDispatch<string, Action>>(async () => {
        if (failing.includes(send.mock.calls.length)) throw new Error("rejected");
        return [];
      });
      return send;
    };

    it("undoes the edit after an unrecorded change when an earlier send fails", async () => {
      const send = createFailingSend(2);
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0, x: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const failed = controller.dispatch("k", [set("b", 1)]);
      const automatic = controller.dispatch("k", [set("x", 3)], { unrecorded: true });
      const edit = controller.dispatch("k", [set("x", 5)]);
      await expect(failed).rejects.toThrow("rejected");
      await Promise.all([automatic, edit]);
      expect(await controller.undo("k")).toBe(true);
      expect(send.mock.calls.at(-1)?.[1]).toEqual([set("x", 3)]);
      expect(docs.get("k")).toEqual({ values: { a: 1, x: 3 } });
      expect(await controller.redo("k")).toBe(true);
      expect(docs.get("k")).toEqual({ values: { a: 1, x: 5 } });
    });

    it("applies the batch over the state before a failed in-flight dispatch", async () => {
      const send = createFailingSend(1);
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const two = controller.dispatch("k", [set("a", 2)]);
      await expect(one).rejects.toThrow("rejected");
      expect(await two).toBe(true);
      expect(docs.get("k")).toEqual({ values: { a: 2 } });
      const [, batch, batchKey] = send.mock.calls[1];
      controller.applyRemote("k", 1, batchKey, batch);
      expect(docs.get("k")).toEqual({ values: { a: 2 } });
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("restores the original state when the in-flight dispatch and the batch fail", async () => {
      const { docs, controller } = setupStore({ send: createFailingSend(1, 2) });
      prime(docs, "k", { a: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const two = controller.dispatch("k", [set("a", 2)]);
      await expect(one).rejects.toThrow("rejected");
      await expect(two).rejects.toThrow("rejected");
      expect(docs.get("k")).toEqual({ values: { a: 0 } });
      expect(controller.hasUndo("k")).toBe(false);
      expect(controller.hasPending("k")).toBe(false);
    });

    it("moves the rebuilt entry to redo for a queued undo after a failed send", async () => {
      const send = createFailingSend(1);
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0, b: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const two = controller.dispatch("k", [set("b", 2)]);
      const undone = controller.undo("k");
      await expect(one).rejects.toThrow("rejected");
      expect(await Promise.all([two, undone])).toEqual([true, true]);
      expect(send.mock.calls[1][1]).toEqual([set("b", 2), set("b", 0)]);
      expect(docs.get("k")).toEqual({ values: { a: 0, b: 0 } });
      expect(controller.hasUndo("k")).toBe(false);
      expect(controller.prepareRedo("k")?.actions).toEqual([set("b", 2)]);
    });

    it("rejects a queued edit that needs the failed one and sends on", async () => {
      const send = createFailingSend(1);
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const one = controller.dispatch("k", [set("b", 1)]);
      const two = controller.dispatch("k", [{ type: "child", key: "b", value: 2 }]);
      await expect(one).rejects.toThrow("rejected");
      await expect(two).rejects.toThrow("no value at b");
      expect(await controller.dispatch("k", [set("c", 3)])).toBe(true);
      expect(send.mock.calls.map(([, actions]) => actions)).toEqual([
        [set("b", 1)],
        [set("c", 3)],
      ]);
      expect(docs.get("k")).toEqual({ values: { a: 0, c: 3 } });
    });

    it("drops a queued undo of a dispatch whose send failed", async () => {
      const send = createFailingSend(2);
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0, b: 0 });
      expect(await controller.dispatch("k", [set("a", 1)])).toBe(true);
      const two = controller.dispatch("k", [set("b", 2)]);
      const undone = controller.undo("k");
      await expect(two).rejects.toThrow("rejected");
      expect(await undone).toBe(true);
      expect(send).toHaveBeenCalledTimes(2);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 0 } });
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
      expect(controller.hasRedo("k")).toBe(false);
    });

    it("keeps a batched rename when only the in-flight dispatch fails", async () => {
      const { docs, controller } = setupStore({ send: createFailingSend(1) });
      prime(docs, "k", { a: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const renamed = controller.send("k", [set("n", 7)]);
      const two = controller.dispatch("k", [set("b", 2)]);
      await expect(one).rejects.toThrow("rejected");
      await Promise.all([renamed, two]);
      expect(docs.get("k")).toEqual({ values: { a: 0, n: 7, b: 2 } });
    });

    it("rolls back a batched rename in order with the batch's dispatches", async () => {
      const { docs, controller } = setupStore({ send: createFailingSend(1, 2) });
      prime(docs, "k", { a: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const two = controller.dispatch("k", [set("b", 2)]);
      const renamed = controller.send("k", [set("n", 7)]);
      const three = controller.dispatch("k", [set("c", 3)]);
      await expect(one).rejects.toThrow("rejected");
      await expect(two).rejects.toThrow("rejected");
      await expect(renamed).rejects.toThrow("rejected");
      await expect(three).rejects.toThrow("rejected");
      expect(docs.get("k")).toEqual({ values: { a: 0 } });
    });

    it("sends a rename for a doc that is not cached", async () => {
      const { controller, send } = setupStore();
      await controller.send("missing", [{ type: "noop" }]);
      expect(send.mock.calls.map(([key, actions]) => [key, actions])).toEqual([
        ["missing", [{ type: "noop" }]],
      ]);
      expect(controller.hasPending("missing")).toBe(false);
    });

    it("rolls back every dispatch in a failed batch, newest first", async () => {
      const gate = Promise.withResolvers<void>();
      const send = vi.fn<actions.SendDispatch<string, Action>>(async () => {
        if (send.mock.calls.length === 1) {
          await gate.promise;
          return [];
        }
        throw new Error("rejected");
      });
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const two = controller.dispatch("k", [set("b", 2)]);
      const three = controller.dispatch("k", [set("c", 3)]);
      gate.resolve();
      expect(await one).toBe(true);
      await expect(two).rejects.toThrow("rejected");
      await expect(three).rejects.toThrow("rejected");
      expect(docs.get("k")).toEqual({ values: { a: 1 } });
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("sends undo and redo through the queue in program order", async () => {
      const send = vi.fn<actions.SendDispatch<string, Action>>(async () => []);
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const gate = Promise.withResolvers<void>();
      send.mockImplementationOnce(async () => {
        await gate.promise;
        return [];
      });
      const undone = controller.undo("k");
      const redone = controller.redo("k");
      const again = controller.dispatch("k", [set("b", 2)]);
      expect(send).toHaveBeenCalledTimes(2);
      gate.resolve();
      expect(await Promise.all([undone, redone, again])).toEqual([true, true, true]);
      expect(send.mock.calls.map(([, actions]) => actions)).toEqual([
        [set("a", 1)],
        [set("a", 0)],
        [set("a", 1), set("b", 2)],
      ]);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 2 } });
    });

    it("sends the actions of a send after queued dispatches", async () => {
      const { gate, send } = createGatedSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const two = controller.dispatch("k", [set("a", 2)]);
      const tagged = controller.send("k", [{ type: "tag", key: "a", tag: "x" }]);
      gate.resolve();
      await Promise.all([one, two, tagged]);
      expect(send.mock.calls[1][1]).toEqual([
        set("a", 2),
        { type: "tag", key: "a", tag: "x" },
      ]);
    });

    it("keeps a queued transaction on top of a foreign frame", async () => {
      const { gate, send } = createGatedSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const tx = controller.transaction("k");
      tx.add(set("a", 2));
      const committed = tx.commit();
      controller.applyRemote("k", 1, "foreign-1", [set("a", 5)]);
      expect(docs.get("k")).toEqual({ values: { a: 2 } });
      gate.resolve();
      await one;
      expect(await committed).toBe(true);
      const [[, first, firstKey], [, actions, dispatchKey]] = send.mock.calls;
      controller.applyRemote("k", 2, firstKey, first);
      controller.applyRemote("k", 3, dispatchKey, actions);
      expect(docs.get("k")).toEqual({ values: { a: 2 } });
      expect(controller.hasPending("k")).toBe(false);
    });

    it("sends a transaction committed during an in-flight send with the batch", async () => {
      const { gate, send } = createGatedSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0, b: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const two = controller.dispatch("k", [set("b", 2)]);
      const tx = controller.transaction("k");
      tx.add(set("a", 3));
      const committed = tx.commit();
      gate.resolve();
      expect(await Promise.all([one, two, committed])).toEqual([true, true, true]);
      expect(send.mock.calls.map(([, actions]) => actions)).toEqual([
        [set("a", 1)],
        [set("b", 2), set("a", 3)],
      ]);
      expect(docs.get("k")).toEqual({ values: { a: 3, b: 2 } });
    });

    describe("refused batch", () => {
      // Holds the first send until the gate opens, and fails each send that sets "bad"
      // with failure, as the Core refuses a dispatch with an action that breaks a rule.
      const createRefusingSend = (
        failure: Error = new ValidationError("bad breaks a rule"),
        fromCore = true,
      ) => {
        const gate = Promise.withResolvers<void>();
        const send = vi.fn<actions.SendDispatch<string, Action>>(
          async (_, actions, _key, onResponseError) => {
            if (send.mock.calls.length === 1) await gate.promise;
            if (actions.some((a) => a.type === "set" && a.key === "bad")) {
              if (fromCore) onResponseError?.(failure);
              throw failure;
            }
            return [];
          },
        );
        return { gate, send };
      };

      it.each(["current", "skipped", "uncached"])(
        "does not split a confirmed batch when the frame is %s",
        async (state) => {
          const { docs, controller, send } = setupStore();
          if (state !== "uncached")
            docs.ingest("k", { values: {} }, { seq: state === "skipped" ? 4 : 1 });
          const failure = new ValidationError("rejected");
          send
            .mockResolvedValueOnce([])
            .mockImplementationOnce(
              async (key, actions, dispatchKey, onResponseError) => {
                controller.applyRemote(key, 3, dispatchKey, actions);
                onResponseError?.(failure);
                throw failure;
              },
            );
          const first = controller.send("k", [set("a", 1)]);
          const two = controller.send("k", [set("b", 2)]);
          const three = controller.send("k", [set("c", 3)]);
          await first;
          await expect(two).rejects.toBe(failure);
          await expect(three).rejects.toBe(failure);
          expect(send).toHaveBeenCalledTimes(2);
        },
      );

      it.each(["document", "dispatch key"])(
        "still splits when a frame has a different %s",
        async (different) => {
          const { docs, controller, send } = setupStore();
          prime(docs, "k");
          send
            .mockResolvedValueOnce([])
            .mockImplementationOnce(
              async (key, actions, dispatchKey, onResponseError) => {
                controller.applyRemote(
                  different === "document" ? "other" : key,
                  1,
                  different === "dispatch key" ? "other" : dispatchKey,
                  actions,
                );
                const error = new ValidationError("rejected");
                onResponseError?.(error);
                throw error;
              },
            );
          const first = controller.send("k", [set("a", 1)]);
          const two = controller.send("k", [set("b", 2)]);
          const three = controller.send("k", [set("c", 3)]);
          await Promise.all([first, two, three]);
          expect(send.mock.calls.slice(2).map(([, sent]) => sent)).toEqual([
            [set("b", 2)],
            [set("c", 3)],
          ]);
        },
      );

      it("rejects a different error with the same type and message without a split", async () => {
        const { docs, controller, send } = setupStore();
        prime(docs, "k");
        const failure = new ValidationError("rejected");
        send
          .mockResolvedValueOnce([])
          .mockImplementationOnce(
            async (_key, _actions, _dispatchKey, onResponseError) => {
              onResponseError?.(new ValidationError("rejected"));
              throw failure;
            },
          );
        const first = controller.send("k", [set("a", 1)]);
        const two = controller.send("k", [set("b", 2)]);
        const three = controller.send("k", [set("c", 3)]);
        await first;
        await expect(two).rejects.toBe(failure);
        await expect(three).rejects.toBe(failure);
        expect(send).toHaveBeenCalledTimes(2);
      });

      it.each([
        [500, 0],
        [501, 1],
      ])("uses the original edit time for Undo at %i ms", async (elapsed, previous) => {
        const clock = createFakeClock();
        const { gate, send } = createRefusingSend();
        const { docs, controller } = setupStore({ send, now: clock.now });
        prime(docs, "k", { x: 0 });
        const first = controller.send("k", [set("a", 1)]);
        const edit = controller.dispatch("k", [set("x", 1)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        clock.advance(TimeSpan.milliseconds(250));
        gate.resolve();
        await expect(bad).rejects.toThrow(ValidationError);
        await Promise.all([first, edit]);
        clock.advance(TimeSpan.milliseconds(elapsed - 250));
        await controller.dispatch("k", [set("x", 2)]);
        expect(await controller.undo("k")).toBe(true);
        expect(docs.get("k")?.values.x).toBe(previous);
        expect(await controller.redo("k")).toBe(true);
        expect(docs.get("k")?.values.x).toBe(2);
      });

      it("sends each edit alone, so only the refused edit fails", async () => {
        const { gate, send } = createRefusingSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0 });
        const one = controller.dispatch("k", [set("a", 1)]);
        const two = controller.dispatch("k", [set("b", 2)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        const renamed = controller.send("k", [set("c", 3)]);
        gate.resolve();
        await expect(bad).rejects.toThrow(ValidationError);
        expect(await Promise.all([one, two, renamed])).toEqual([true, true, undefined]);
        expect(send.mock.calls.map(([, actions]) => actions)).toEqual([
          [set("a", 1)],
          [set("b", 2), set("bad", 1), set("c", 3)],
          [set("b", 2)],
          [set("bad", 1)],
          [set("c", 3)],
        ]);
        expect(docs.get("k")).toEqual({ values: { a: 1, b: 2, c: 3 } });
      });

      it("keeps the undo entries of the edits that land, in order", async () => {
        const { gate, send } = createRefusingSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0, b: 0, c: 0 });
        const one = controller.dispatch("k", [set("a", 1)]);
        const two = controller.dispatch("k", [set("b", 2)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        const three = controller.dispatch("k", [set("c", 3)]);
        gate.resolve();
        await expect(bad).rejects.toThrow(ValidationError);
        await Promise.all([one, two, three]);
        expect(controller.prepareUndo("k")?.actions).toEqual([set("c", 0)]);
        expect(await controller.undo("k")).toBe(true);
        expect(controller.prepareUndo("k")?.actions).toEqual([set("b", 0)]);
        expect(await controller.undo("k")).toBe(true);
        expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
        expect(await controller.undo("k")).toBe(true);
        expect(controller.hasUndo("k")).toBe(false);
        expect(docs.get("k")).toEqual({ values: { a: 0, b: 0, c: 0 } });
      });

      it("keeps an unrecorded change before the edit that followed it across refusals", async () => {
        const { gate, send } = createRefusingSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0, x: 0 });
        const first = controller.dispatch("k", [set("a", 1)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        const automatic = controller.dispatch("k", [set("x", 3)], { unrecorded: true });
        const edit = controller.dispatch("k", [set("x", 5)]);
        gate.resolve();
        await expect(bad).rejects.toThrow(ValidationError);
        await Promise.all([first, automatic, edit]);
        expect(await controller.undo("k")).toBe(true);
        expect(docs.get("k")).toEqual({ values: { a: 1, x: 3 } });
        expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
      });

      it("rejects an edit that needs the refused one", async () => {
        const { gate, send } = createRefusingSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0 });
        const one = controller.dispatch("k", [set("a", 1)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        const child: Action = { type: "child", key: "bad", value: 2 };
        const needs = controller.dispatch("k", [child]);
        const two = controller.dispatch("k", [set("b", 2)]);
        gate.resolve();
        await expect(bad).rejects.toThrow(ValidationError);
        await expect(needs).rejects.toThrow("no value at bad");
        expect(await Promise.all([one, two])).toEqual([true, true]);
        expect(send.mock.calls.map(([, actions]) => actions)).toEqual([
          [set("a", 1)],
          [set("bad", 1), child, set("b", 2)],
          [set("bad", 1)],
          [set("b", 2)],
        ]);
        expect(docs.get("k")).toEqual({ values: { a: 1, b: 2 } });
      });

      it("sends the edits queued behind it as one batch after the edits that go out alone", async () => {
        const { send, calls } = createHeldSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0 });
        const edits = [controller.dispatch("k", [set("a", 1)])];
        edits.push(controller.dispatch("k", [set("b", 2)]));
        edits.push(controller.dispatch("k", [set("c", 3)]));
        calls[0].resolve();
        await expect.poll(() => calls).toHaveLength(2);
        edits.push(controller.dispatch("k", [set("d", 4)]));
        edits.push(controller.dispatch("k", [set("e", 5)]));
        // The Core refuses the batch, and takes each of its edits alone.
        calls[1].refuse(new ValidationError("b and c clash"));
        await expect.poll(() => calls).toHaveLength(3);
        edits.push(controller.dispatch("k", [set("f", 6)]));
        calls[2].resolve();
        await expect.poll(() => calls).toHaveLength(4);
        calls[3].resolve();
        await expect.poll(() => calls).toHaveLength(5);
        calls[4].resolve();
        expect(await Promise.all(edits)).toEqual(edits.map(() => true));
        expect(calls.map(({ actions }) => actions)).toEqual([
          [set("a", 1)],
          [set("b", 2), set("c", 3)],
          [set("b", 2)],
          [set("c", 3)],
          [set("d", 4), set("e", 5), set("f", 6)],
        ]);
        expect(docs.get("k")).toEqual({
          values: { a: 1, b: 2, c: 3, d: 4, e: 5, f: 6 },
        });
      });

      it("sends a transaction in it as one dispatch", async () => {
        const { gate, send } = createRefusingSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0 });
        const one = controller.dispatch("k", [set("a", 1)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        const tx = controller.transaction("k");
        tx.add(set("b", 2));
        tx.add(set("c", 3));
        const committed = tx.commit();
        gate.resolve();
        await expect(bad).rejects.toThrow(ValidationError);
        expect(await Promise.all([one, committed])).toEqual([true, true]);
        expect(send.mock.calls.map(([, actions]) => actions)).toEqual([
          [set("a", 1)],
          [set("bad", 1), set("b", 2), set("c", 3)],
          [set("bad", 1)],
          [set("b", 2), set("c", 3)],
        ]);
        expect(docs.get("k")).toEqual({ values: { a: 1, b: 2, c: 3 } });
      });

      it("rejects each edit with the refusal once the doc left the cache", async () => {
        const { send, calls } = createHeldSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0 });
        const one = controller.dispatch("k", [set("a", 1)]);
        const two = controller.dispatch("k", [set("b", 2)]);
        const three = controller.dispatch("k", [set("c", 3)]);
        calls[0].resolve();
        await expect.poll(() => calls).toHaveLength(2);
        docs.delete("k");
        const refusal = new NotFoundError("k not found");
        calls[1].refuse(refusal);
        expect(await one).toBe(true);
        await expect(two).rejects.toThrow(refusal);
        await expect(three).rejects.toThrow(refusal);
        expect(calls).toHaveLength(2);
      });

      it("sends each edit alone after the first edit is refused alone", async () => {
        const { gate, send } = createRefusingSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0 });
        const one = controller.dispatch("k", [set("a", 1)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        const two = controller.dispatch("k", [set("b", 2)]);
        const three = controller.dispatch("k", [set("c", 3)]);
        gate.resolve();
        await expect(bad).rejects.toThrow(ValidationError);
        expect(await Promise.all([one, two, three])).toEqual([true, true, true]);
        expect(send.mock.calls.map(([, actions]) => actions)).toEqual([
          [set("a", 1)],
          [set("bad", 1), set("b", 2), set("c", 3)],
          [set("bad", 1)],
          [set("b", 2)],
          [set("c", 3)],
        ]);
        expect(docs.get("k")).toEqual({ values: { a: 1, b: 2, c: 3 } });
      });

      it.each([
        ["sets the same field", set("b", 7), { b: 7 }],
        [
          "needs the pending edit",
          { type: "child", key: "b", value: 7 },
          { b: 1, "b.child": 7 },
        ],
      ] as const)(
        "restores a staged edit that %s after retrying a batch",
        async (_name, staged, values) => {
          const { send, calls } = createHeldSend();
          const { docs, controller, downs } = setupStore({ send });
          downs.notify();
          prime(docs, "k");
          const first = controller.dispatch("k", [set("a", 1)]);
          const bad = controller.dispatch("k", [set("bad", 1)]);
          const second = controller.dispatch("k", [set("b", 1)]);
          calls[0].resolve();
          await first;
          calls[1].refuse(new ValidationError("bad"));
          await expect.poll(() => calls).toHaveLength(3);
          const tx = controller.transaction("k");
          tx.add(staged);
          calls[2].refuse(new ValidationError("bad"));
          await expect(bad).rejects.toThrow("bad");
          expect(docs.get("k")?.values).toEqual({ a: 1, ...values });
          calls[3].resolve();
          await second;
          const committed = tx.commit();
          expect(calls[4].actions).toEqual([staged]);
          calls[4].resolve();
          expect(await committed).toBe(true);
          await controller.settled("k");
          expect(docs.get("k")?.values).toEqual({ a: 1, ...values });
        },
      );

      it("keeps a staged increment once when a send fails after its echo", async () => {
        const { send, calls } = createHeldSend();
        const { docs, controller } = setupStore({
          send,
          reduce: (doc, actions) =>
            reducer(
              doc,
              actions.map((action) =>
                action.type === "set" && action.key === "b"
                  ? set("b", doc.values.b + action.value)
                  : action,
              ),
            ),
        });
        prime(docs, "k", { b: 0 });
        const first = controller.dispatch("k", [set("a", 1)]);
        const tx = controller.transaction("k");
        tx.add(set("b", 1));
        controller.applyRemote("k", 1, calls[0].dispatchKey, calls[0].actions);
        calls[0].reject(new Timeout("no reply"));
        await expect(first).rejects.toThrow(Timeout);
        expect(docs.get("k")?.values).toEqual({ a: 1, b: 1 });
        tx.abort();
        expect(docs.get("k")?.values).toEqual({ a: 1, b: 0 });
      });

      it("keeps the reducer error when a staged field loses its parent", async () => {
        const { send, calls } = createHeldSend();
        const cause = new ValidationError("missing parent");
        const { docs, controller } = setupStore({
          send,
          reduce: (doc, actions) => {
            if (doc.values.p == null && actions.some((a) => a.type === "child"))
              throw cause;
            return reducer(doc, actions);
          },
        });
        prime(docs, "k");
        const parent = controller.dispatch("k", [set("p", 1)]);
        const tx = controller.transaction("k");
        tx.add({ type: "child", key: "p", value: 2 });
        const { error } = tx;
        expect(error?.()).toBeUndefined();
        const refusal = new ValidationError("parent refused");
        calls[0].refuse(refusal);
        await expect(parent).rejects.toBe(refusal);
        expect(error?.()).toBe(cause);
        const add = vi.fn(() => tx.add(set("other", 3)));
        expect(add).toThrow(ValidationError);
        expect(add.mock.results[0].value).toBe(cause);
        await expect(tx.commit()).rejects.toBe(cause);
        expect(docs.get("k")?.values).toEqual({});
        expect(calls).toHaveLength(1);
      });

      it("rejects only the staged edit that lost its parent during a retry", async () => {
        const { send, calls } = createHeldSend();
        const { docs, controller, downs } = setupStore({ send });
        downs.notify();
        prime(docs, "k");
        const first = controller.dispatch("k", [set("a", 1)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        const second = controller.dispatch("k", [set("b", 1)]);
        calls[0].resolve();
        await first;
        calls[1].refuse(new ValidationError("bad"));
        await expect.poll(() => calls).toHaveLength(3);
        const tx = controller.transaction("k");
        tx.add({ type: "child", key: "bad", value: 7 });
        calls[2].refuse(new ValidationError("bad"));
        await expect(bad).rejects.toThrow("bad");
        await expect(tx.commit()).rejects.toThrow("no value at bad");
        calls[3].resolve();
        await second;
        await controller.settled("k");
        expect(docs.get("k")?.values).toEqual({ a: 1, b: 1 });
        expect(calls).toHaveLength(4);
      });

      it("rejects the edits still to send alone with the refusal of their batch once the doc left the cache", async () => {
        const { send, calls } = createHeldSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0 });
        const one = controller.dispatch("k", [set("a", 1)]);
        const two = controller.dispatch("k", [set("b", 2)]);
        const three = controller.dispatch("k", [set("c", 3)]);
        const four = controller.dispatch("k", [set("d", 4)]);
        calls[0].resolve();
        await expect.poll(() => calls).toHaveLength(2);
        const refusal = new ValidationError("b and c clash");
        calls[1].refuse(refusal);
        await expect.poll(() => calls).toHaveLength(3);
        docs.delete("k");
        const missing = new NotFoundError("k not found");
        calls[2].refuse(missing);
        expect(await one).toBe(true);
        await expect(two).rejects.toThrow(missing);
        await expect(three).rejects.toThrow(refusal);
        await expect(four).rejects.toThrow(refusal);
        expect(calls).toHaveLength(3);
      });

      it.each([
        ["sent alone after a refusal", ["a", "b", "bad"]],
        ["queued behind a refused edit", ["bad", "b"]],
      ])(
        "keeps an edit %s out of a transaction that opened after it",
        async (_, keys) => {
          const { gate, send } = createRefusingSend();
          const { docs, controller } = setupStore({ send });
          prime(docs, "k", { a: 0, b: 0, c: 0 });
          const edits = keys.map((k) => controller.dispatch("k", [set(k, 1)]));
          const tx = controller.transaction("k");
          tx.add(set("c", 3));
          gate.resolve();
          await Promise.allSettled(edits);
          expect(docs.get("k")?.values.b).toBe(1);
          expect(await tx.commit({ gathers: true })).toBe(true);
          expect(controller.prepareUndo("k")?.actions).toEqual([set("c", 0)]);
        },
      );

      it.each([
        ["sent alone after a refusal", ["y", "x", "bad"]],
        ["queued behind a refused edit", ["bad", "x"]],
      ])("keeps the time of an edit %s for coalescing", async (_, keys) => {
        const clock = createFakeClock();
        const { gate, send } = createRefusingSend();
        const { docs, controller } = setupStore({ send, now: clock.now });
        prime(docs, "k", { x: 0, y: 0 });
        const edits = keys.map((k) => controller.dispatch("k", [set(k, 1)]));
        // The refusal comes ten seconds after the edit to x.
        clock.advance(TimeSpan.seconds(10));
        gate.resolve();
        await Promise.allSettled(edits);
        expect(docs.get("k")?.values.x).toBe(1);
        clock.advance(TimeSpan.milliseconds(100));
        expect(await controller.dispatch("k", [set("x", 2)])).toBe(true);
        // The edits to x are ten seconds apart, so they stay two undo entries.
        expect(controller.prepareUndo("k")?.actions).toEqual([set("x", 1)]);
      });

      it("keeps a gesture together when it finished before a refusal", async () => {
        const { gate, send } = createRefusingSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0, b: 0, c: 0 });
        const first = controller.dispatch("k", [set("a", 1)]);
        const gesture = controller.transaction("k");
        const b = controller.dispatch("k", [set("b", 2)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        const c = controller.dispatch("k", [set("c", 3)]);
        expect(await gesture.commit({ gathers: true })).toBe(false);
        gate.resolve();
        await expect(bad).rejects.toThrow(ValidationError);
        expect(await Promise.all([first, b, c])).toEqual([true, true, true]);
        expect(await controller.undo("k")).toBe(true);
        expect(docs.get("k")).toEqual({ values: { a: 1, b: 0, c: 0 } });
      });

      it("keeps a queued undo of a gesture whose last edit fails", async () => {
        const { docs, controller, send } = setupStore();
        const reply = Promise.withResolvers<Action[]>();
        const failure = new ValidationError("bad breaks a rule");
        send.mockResolvedValueOnce([]).mockReturnValueOnce(reply.promise);
        prime(docs, "k", { a: 0, b: 0, c: 0 });
        const first = controller.dispatch("k", [set("a", 1)]);
        const gesture = controller.transaction("k");
        const b = controller.dispatch("k", [set("b", 2)]);
        const c = controller.dispatch("k", [set("c", 3)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        await first;
        expect(send).toHaveBeenCalledTimes(2);
        expect(await gesture.commit({ gathers: true })).toBe(false);
        const undone = controller.undo("k");
        send
          .mockResolvedValueOnce([])
          .mockResolvedValueOnce([])
          .mockRejectedValueOnce(failure);
        send.mock.calls[1][3]?.(failure);
        reply.reject(failure);
        await expect(bad).rejects.toThrow(failure);
        expect(await Promise.all([b, c, undone])).toEqual([true, true, true]);
        expect(send.mock.calls.at(-1)?.[1]).toEqual([set("c", 0), set("b", 0)]);
        expect(docs.get("k")).toEqual({ values: { a: 1, b: 0, c: 0 } });
        expect(controller.prepareRedo("k")?.actions).toEqual([
          set("b", 2),
          set("c", 3),
        ]);
      });

      it("keeps a queued undo separate from a refused edit of the same field before the gesture", async () => {
        const clock = createFakeClock();
        const { docs, controller, send } = setupStore({ now: clock.now });
        prime(docs, "k", { x: 0 });
        const reply = Promise.withResolvers<Action[]>();
        const failure = new ValidationError("cannot set x to two");
        send
          .mockResolvedValueOnce([])
          .mockReturnValueOnce(reply.promise)
          .mockRejectedValueOnce(failure);
        const first = controller.dispatch("k", [set("x", 1)]);
        const refused = controller.dispatch("k", [set("x", 2)]);
        const gesture = controller.transaction("k");
        const edit = controller.dispatch("k", [set("x", 3)]);
        await gesture.commit({ gathers: true });
        await first;
        const undone = controller.undo("k");
        send.mock.calls[1][3]?.(failure);
        reply.reject(failure);
        await expect(refused).rejects.toThrow(failure);
        expect(await Promise.all([edit, undone])).toEqual([true, true]);
        expect(docs.get("k")?.values.x).toBe(1);
        expect(send.mock.calls.at(-1)?.[1]).toEqual([set("x", 1)]);
        expect(controller.prepareUndo("k")?.actions).toEqual([set("x", 0)]);
        expect(controller.prepareRedo("k")?.actions).toEqual([set("x", 3)]);
      });

      it("sends a refused batch of one edit once", async () => {
        const { gate, send } = createRefusingSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0 });
        const one = controller.dispatch("k", [set("a", 1)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        gate.resolve();
        expect(await one).toBe(true);
        await expect(bad).rejects.toThrow(ValidationError);
        expect(send).toHaveBeenCalledTimes(2);
      });

      it("fails each edit alone when the Core refuses every edit", async () => {
        const { gate, send } = createRefusingSend();
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0 });
        const one = controller.dispatch("k", [set("a", 1)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        const renamed = controller.send("k", [set("bad", 2)]);
        gate.resolve();
        expect(await one).toBe(true);
        await expect(bad).rejects.toThrow(ValidationError);
        await expect(renamed).rejects.toThrow(ValidationError);
        expect(send).toHaveBeenCalledTimes(4);
        expect(docs.get("k")).toEqual({ values: { a: 1 } });
        expect(controller.hasUndo("k")).toBe(true);
        expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
      });

      it.each([
        ["an action that breaks a rule", new ValidationError("bad breaks a rule")],
        ["a query error", new QueryError("bad query")],
        ["a missing resource", new NotFoundError("bad not found")],
        ["a resource the caller may not change", new AccessDeniedError("bad denied")],
      ])("sends each edit alone after a refusal for %s", async (_, failure) => {
        const { gate, send } = createRefusingSend(failure);
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0 });
        const one = controller.dispatch("k", [set("a", 1)]);
        const two = controller.dispatch("k", [set("b", 2)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        gate.resolve();
        await expect(bad).rejects.toThrow(failure);
        expect(await Promise.all([one, two])).toEqual([true, true]);
        expect(send).toHaveBeenCalledTimes(4);
        expect(docs.get("k")).toEqual({ values: { a: 1, b: 2 } });
      });

      it("never resends a stored batch after a local error", async () => {
        const failure = new ValidationError("d is locked");
        const { docs, controller, downs, send } = setupStore({
          reduce: (doc, actions) => {
            if (
              doc.values.locked === 1 &&
              actions.some((a) => a.type === "set" && a.key === "d")
            )
              throw failure;
            return reducer(doc, actions);
          },
        });
        downs.notify();
        prime(docs, "k", { a: 0 });
        const reply = Promise.withResolvers<Action[]>();
        send.mockResolvedValueOnce([]).mockReturnValueOnce(reply.promise);
        const one = controller.dispatch("k", [set("a", 1)]);
        const two = controller.dispatch("k", [set("b", 2)]);
        const three = controller.dispatch("k", [set("c", 3)]);
        await one;
        const queued = controller.dispatch("k", [set("d", 4)]);
        reply.resolve([set("locked", 1)]);
        const results = await Promise.allSettled([two, three, queued]);
        expect(send.mock.calls.map(([, actions]) => actions)).toEqual([
          [set("a", 1)],
          [set("b", 2), set("c", 3)],
        ]);
        for (const result of results)
          expect(result).toEqual({ status: "rejected", reason: failure });
        expect(docs.get("k")?.values).toEqual({ a: 1, b: 2, c: 3, locked: 1 });
        expect(controller.hasPending("k")).toBe(false);
        expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
      });

      it.each([
        ["a lost connection", new Unreachable()],
        ["a send that timed out", new Timeout("no response")],
        ["an error the Core did not name", new errors.Unknown("encode failed")],
        [
          "a response that fails its schema",
          new zod.ParseError({ issues: [], input: null, label: "dispatch response" }),
        ],
        ["an error with no type", new Error("bad gateway")],
        [
          "a message that starts with a refusal type",
          new Error("sy.validation error while reading reply"),
        ],
        [
          "an unrelated query prefix",
          new (errors.createTyped("sy.querying"))("unknown"),
        ],
        ["a local validation error", new ValidationError("could not read reply")],
      ])("fails every edit at once after %s", async (_, failure) => {
        const { gate, send } = createRefusingSend(
          failure,
          !(failure instanceof ValidationError),
        );
        const { docs, controller } = setupStore({ send });
        prime(docs, "k", { a: 0 });
        const one = controller.dispatch("k", [set("a", 1)]);
        const two = controller.dispatch("k", [set("b", 2)]);
        const bad = controller.dispatch("k", [set("bad", 1)]);
        gate.resolve();
        expect(await one).toBe(true);
        await Promise.all([
          expect(two).rejects.toThrow(failure),
          expect(bad).rejects.toThrow(failure),
        ]);
        expect(send).toHaveBeenCalledTimes(2);
        expect(docs.get("k")).toEqual({ values: { a: 1 } });
      });
    });
  });

  describe("transaction", () => {
    it("accumulates and commits as a single undoable", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k", "move");
      tx.add({ type: "set", key: "a", value: 1 });
      tx.add([{ type: "set", key: "a", value: 2 }]);
      const ok = await tx.commit();
      expect(ok).toBe(true);
      expect(send).toHaveBeenCalledTimes(1);
      expect(send.mock.calls[0][1]).toHaveLength(2);
      expect(docs.get("k")).toEqual({ values: { a: 2 } });
      const r = controller.prepareUndo("k");
      // Inverse computed against the pre-transaction snapshot (a:0), not
      // the last add's pre-state (a:1). Latest inverse undoes first.
      expect(r?.actions).toEqual([
        { type: "set", key: "a", value: 1 },
        { type: "set", key: "a", value: 0 },
      ]);
    });

    it("joins a commit that gathers to every entry made while it was open", async () => {
      const clock = createFakeClock();
      const { docs, controller } = setupStore({ now: clock.now });
      prime(docs, "k", { a: 0, b: 0 });
      const tx = controller.transaction("k");
      tx.add(set("b", 1));
      await controller.dispatch("k", [set("a", 1)]);
      clock.advance(TimeSpan.seconds(1));
      await controller.dispatch("k", [set("a", 2)]);
      expect(await tx.commit({ gathers: true })).toBe(true);
      const r = controller.prepareUndo("k");
      expect(r?.actions).toEqual([set("b", 0), set("a", 1), set("a", 0)]);
      r?.commit();
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("keeps the entry before a commit that gathers apart from it", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0, b: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const tx = controller.transaction("k");
      tx.add(set("b", 1));
      expect(await tx.commit({ gathers: true })).toBe(true);
      const r = controller.prepareUndo("k");
      expect(r?.actions).toEqual([set("b", 0)]);
      r?.commit();
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("takes an edit that merged into the entry before a commit that gathers back out of it", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0, b: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const tx = controller.transaction("k");
      tx.add(set("b", 1));
      // Within the coalesce window, with the same kind and targets as the entry before.
      await controller.dispatch("k", [set("a", 2)]);
      expect(await tx.commit({ gathers: true })).toBe(true);
      const r = controller.prepareUndo("k");
      expect(r?.actions).toEqual([set("b", 0), set("a", 1)]);
      r?.commit();
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("joins every entry made while a transaction with no actions was open", async () => {
      const clock = createFakeClock();
      const { docs, controller, send } = setupStore({ now: clock.now });
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      await controller.dispatch("k", [set("a", 1)]);
      clock.advance(TimeSpan.seconds(1));
      await controller.dispatch("k", [set("a", 2)]);
      expect(await tx.commit({ gathers: true })).toBe(false);
      expect(send).toHaveBeenCalledTimes(2);
      const r = controller.prepareUndo("k");
      expect(r?.actions).toEqual([set("a", 1), set("a", 0)]);
      r?.commit();
      expect(controller.hasUndo("k")).toBe(false);
      expect(controller.prepareRedo("k")?.actions).toEqual([set("a", 1), set("a", 2)]);
    });

    it("takes an edit that merged into the entry before a transaction with no actions back out of it", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const tx = controller.transaction("k");
      // Within the coalesce window, with the same kind and targets as the entry before.
      await controller.dispatch("k", [set("a", 2)]);
      expect(await tx.commit({ gathers: true })).toBe(false);
      const r = controller.prepareUndo("k");
      expect(r?.actions).toEqual([set("a", 1)]);
      r?.commit();
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("gathers into an outer transaction the edit that an inner one took back out", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0, b: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const outer = controller.transaction("k");
      const inner = controller.transaction("k");
      // Within the coalesce window, with the same kind and targets as the entry before.
      await controller.dispatch("k", [set("a", 2)]);
      expect(await inner.commit({ gathers: true })).toBe(false);
      outer.add(set("b", 1));
      expect(await outer.commit({ gathers: true })).toBe(true);
      const r = controller.prepareUndo("k");
      expect(r?.actions).toEqual([set("b", 0), set("a", 1)]);
      r?.commit();
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("leaves the stack as it was when a transaction with no actions gathers nothing", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0, b: 0 });
      expect(await controller.transaction("k").commit({ gathers: true })).toBe(false);
      expect(controller.hasUndo("k")).toBe(false);
      await controller.dispatch("k", [set("a", 1)]);
      expect(await controller.transaction("k").commit({ gathers: true })).toBe(false);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("waits for a transaction that opened after it before it gathers", async () => {
      const clock = createFakeClock();
      const { docs, controller } = setupStore({ now: clock.now });
      prime(docs, "k", { a: 0 });
      const gesture = controller.transaction("k");
      await controller.dispatch("k", [set("a", 1)]);
      clock.advance(TimeSpan.seconds(1));
      const held = controller.transaction("k");
      held.add(set("a", 2));
      const gathered = gesture.commit({ gathers: true });
      clock.advance(TimeSpan.seconds(1));
      expect(await held.commit()).toBe(true);
      expect(await gathered).toBe(false);
      const r = controller.prepareUndo("k");
      expect(r?.actions).toEqual([set("a", 1), set("a", 0)]);
      r?.commit();
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("gathers without waiting for a transaction that opened before it", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0, b: 0 });
      const before = controller.transaction("k");
      before.add(set("b", 1));
      const gesture = controller.transaction("k");
      await controller.dispatch("k", [set("a", 1)]);
      expect(await gesture.commit({ gathers: true })).toBe(false);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
      before.abort();
    });

    it("stops waiting when the transaction it waits for aborts", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const gesture = controller.transaction("k");
      await controller.dispatch("k", [set("a", 1)]);
      const held = controller.transaction("k");
      held.add(set("a", 2));
      const gathered = gesture.commit({ gathers: true });
      held.abort();
      expect(await gathered).toBe(false);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
      expect(docs.get("k")).toEqual({ values: { a: 1 } });
    });

    it("ignores an abort while its gather waits", async () => {
      const clock = createFakeClock();
      const { docs, controller } = setupStore({ now: clock.now });
      prime(docs, "k", { a: 0 });
      const gesture = controller.transaction("k");
      await controller.dispatch("k", [set("a", 1)]);
      clock.advance(TimeSpan.seconds(1));
      const held = controller.transaction("k");
      held.add(set("a", 2));
      const gathered = gesture.commit({ gathers: true });
      gesture.abort();
      expect(await held.commit()).toBe(true);
      expect(await gathered).toBe(false);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 1), set("a", 0)]);
    });

    it("takes no add or second commit while its gather waits", async () => {
      const clock = createFakeClock();
      const { docs, controller } = setupStore({ now: clock.now });
      prime(docs, "k", { a: 0 });
      const gesture = controller.transaction("k");
      await controller.dispatch("k", [set("a", 1)]);
      clock.advance(TimeSpan.seconds(1));
      const held = controller.transaction("k");
      held.add(set("a", 2));
      const gathered = gesture.commit({ gathers: true });
      expect(() => gesture.add(set("a", 3))).toThrow("transaction finalized");
      expect(await gesture.commit()).toBe(false);
      expect(await held.commit()).toBe(true);
      expect(await gathered).toBe(false);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 1), set("a", 0)]);
    });

    it("does not wait for a transaction that opens while it waits", async () => {
      const clock = createFakeClock();
      const { docs, controller } = setupStore({ now: clock.now });
      prime(docs, "k", { a: 0, b: 0 });
      const gesture = controller.transaction("k");
      const held = controller.transaction("k");
      held.add(set("a", 1));
      const gathered = gesture.commit({ gathers: true });
      const next = controller.transaction("k");
      next.add(set("b", 1));
      expect(await held.commit()).toBe(true);
      expect(await gathered).toBe(false);
      clock.advance(TimeSpan.seconds(1));
      expect(await next.commit()).toBe(true);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("b", 0)]);
    });

    it("keeps an edit made while it was open when it undoes", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k", "move");
      await controller.dispatch("k", [set("a", 1)]);
      tx.add(set("a", 2));
      expect(await tx.commit()).toBe(true);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 1)]);
    });

    it("keeps an edit made between two adds when it undoes", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k", "move");
      tx.add(set("a", 1));
      await controller.dispatch("k", [set("a", 5)]);
      tx.add(set("a", 2));
      expect(await tx.commit()).toBe(true);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 1), set("a", 5)]);
    });

    it("commits an add to a value made while it was open", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k", "move");
      await controller.dispatch("k", [set("p", 1)]);
      tx.add({ type: "child", key: "p", value: 2 });
      expect(await tx.commit()).toBe(true);
      expect(send).toHaveBeenCalledTimes(2);
      expect(docs.get("k")).toEqual({ values: { a: 0, p: 1, "p.child": 2 } });
    });

    it("leaves a transaction that is still open out of its undo", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const first = controller.transaction("k", "first");
      const second = controller.transaction("k", "second");
      first.add(set("a", 1));
      second.add(set("a", 2));
      first.add(set("a", 3));
      expect(await first.commit()).toBe(true);
      expect(await second.commit()).toBe(true);
      const r = controller.prepareUndo("k");
      expect(r?.actions).toEqual([set("a", 3)]);
      r?.commit();
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 1), set("a", 0)]);
    });

    it("releases the doc when its undo needs a value that an open transaction made", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const first = controller.transaction("k");
      const second = controller.transaction("k");
      second.add(set("p", 1));
      first.add({ type: "child", key: "p", value: 2 });
      await expect(first.commit()).rejects.toThrow("no value at p");
      second.abort();
      expect(send).not.toHaveBeenCalled();
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 0 } });
    });

    it("keeps a commit apart from the entry before it", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0, b: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const tx = controller.transaction("k");
      tx.add(set("b", 2));
      await tx.commit();
      expect(controller.prepareUndo("k")?.actions).toEqual([set("b", 0)]);
    });

    it("returns false from commit when no actions were added", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const ok = await controller.transaction("k").commit();
      expect(ok).toBe(false);
      expect(send).not.toHaveBeenCalled();
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("holds nothing pending after an add of no actions and a commit", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add([]);
      expect(await tx.commit()).toBe(false);
      expect(send).not.toHaveBeenCalled();
      expect(controller.hasPending("k")).toBe(false);
    });

    it("throws when the doc is not cached", () => {
      const { controller } = setupStore();
      expect(() => controller.transaction("missing")).toThrow(NotCachedError);
    });

    it("aborts the transaction when an add finds the doc no longer cached", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add(set("a", 1));
      docs.delete("k");
      expect(() => tx.add(set("b", 2))).toThrow(NotCachedError);
      expect(await tx.commit()).toBe(false);
      expect(send).not.toHaveBeenCalled();
      expect(docs.get("k")).toBeUndefined();
      expect(controller.hasPending("k")).toBe(false);
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("rejects the commit and sends nothing when the doc is deleted while it is open", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add(set("a", 1));
      docs.delete("k");
      await expect(tx.commit()).rejects.toThrow(NotCachedError);
      expect(send).not.toHaveBeenCalled();
      expect(controller.hasPending("k")).toBe(false);
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("subsequent commits return false and do not re-send", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add({ type: "set", key: "a", value: 1 });
      expect(await tx.commit()).toBe(true);
      expect(await tx.commit()).toBe(false);
      expect(send).toHaveBeenCalledTimes(1);
    });

    it("add throws after the transaction is finalized", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add({ type: "set", key: "a", value: 1 });
      await tx.commit();
      expect(() => tx.add({ type: "set", key: "a", value: 2 })).toThrow(
        "transaction finalized",
      );
    });

    it("leaves an add that the doc cannot hold out of the commit", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add(set("a", 1));
      expect(() => tx.add({ type: "invalid" })).toThrow("cannot hold");
      expect(await tx.commit()).toBe(true);
      expect(send).toHaveBeenCalledWith("k", [set("a", 1)], expect.any(String));
    });

    it("abort restores the pre-transaction snapshot and pushes nothing", () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add({ type: "set", key: "a", value: 1 });
      tx.add({ type: "set", key: "a", value: 2 });
      expect(docs.get("k")).toEqual({ values: { a: 2 } });
      tx.abort();
      expect(docs.get("k")).toEqual({ values: { a: 0 } });
      expect(send).not.toHaveBeenCalled();
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("abort is a no-op after commit", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add({ type: "set", key: "a", value: 5 });
      await tx.commit();
      tx.abort();
      // State stays at the committed value.
      expect(docs.get("k")).toEqual({ values: { a: 5 } });
    });

    it("rolls back doc and stack when send fails", async () => {
      const { docs, controller } = setupStore({
        send: async () => {
          throw new Error("boom");
        },
      });
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add({ type: "set", key: "a", value: 1 });
      await expect(tx.commit()).rejects.toThrow("boom");
      expect(docs.get("k")).toEqual({ values: { a: 0 } });
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("keeps staged actions on top of a foreign frame that lands before the commit", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0, b: 0 });
      const tx = controller.transaction("k");
      tx.add(set("a", 1));
      controller.applyRemote("k", 1, "foreign", [set("a", 5), set("b", 5)]);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 5 } });
      tx.abort();
      expect(docs.get("k")).toEqual({ values: { a: 5, b: 5 } });
    });

    it("keeps an add to an earlier transaction on top when a foreign frame lands", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0, b: 0 });
      const first = controller.transaction("k");
      const second = controller.transaction("k");
      first.add(set("a", 1));
      second.add(set("a", 2));
      first.add(set("a", 3));
      expect(docs.get("k")).toEqual({ values: { a: 3, b: 0 } });
      controller.applyRemote("k", 1, "foreign", [set("b", 5)]);
      expect(docs.get("k")).toEqual({ values: { a: 3, b: 5 } });
    });

    it("matches the Core when the echoes of two transactions on a field arrive", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const first = controller.transaction("k");
      const second = controller.transaction("k");
      first.add(set("a", 1));
      second.add(set("a", 2));
      first.add(set("a", 3));
      const committed = [first.commit(), second.commit()];
      // The Core applied the first transaction, then the second.
      controller.applyRemote("k", 1, calls[0].dispatchKey, calls[0].actions);
      calls[0].resolve();
      await expect.poll(() => calls).toHaveLength(2);
      controller.applyRemote("k", 2, calls[1].dispatchKey, calls[1].actions);
      expect(docs.get("k")).toEqual({ values: { a: 2 } });
      calls[1].resolve();
      await Promise.all(committed);
      expect(controller.hasPending("k")).toBe(false);
    });

    it("sends the staged actions under the dispatch key it held them pending with", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add(set("a", 1));
      expect(controller.hasPending("k")).toBe(true);
      await tx.commit();
      const dispatchKey = send.mock.calls[0][2];
      controller.applyRemote("k", 1, dispatchKey, [set("a", 1)]);
      expect(controller.hasPending("k")).toBe(false);
      expect(controller.prepareUndo("k")).not.toBeNull();
    });
  });

  describe("encode", () => {
    /** Lowers the key of each set, and records the docs that it runs against. */
    const createEncode = () =>
      vi.fn((_: Doc, acts: Action[]) =>
        acts.map((a) => (a.type === "set" ? { ...a, key: a.key.toLowerCase() } : a)),
      );

    const valuesSeen = (encode: ReturnType<typeof createEncode>) =>
      encode.mock.calls.map(([doc]) => doc.values);

    it("encodes the dispatched actions against the cached doc", async () => {
      const encode = createEncode();
      const { docs, controller, send } = setupStore({ encode });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("A", 1), set("B", 2)]);
      expect(send).toHaveBeenCalledWith(
        "k",
        [set("a", 1), set("b", 2)],
        expect.any(String),
      );
      expect(valuesSeen(encode)).toEqual([{ a: 0 }]);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 2 } });
    });

    it("encodes the actions that the preprocess option returns", async () => {
      const { docs, controller, send } = setupStore({ encode: createEncode() });
      prime(docs, "k", { a: 3 });
      await controller.dispatch("k", [set("A", 4)], {
        preprocess: (_, acts) => [...acts, set("B", 5)],
      });
      expect(send).toHaveBeenCalledWith(
        "k",
        [set("a", 4), set("b", 5)],
        expect.any(String),
      );
    });

    it("encodes each add against the doc the adds before it produce", async () => {
      const encode = createEncode();
      const { docs, controller, send } = setupStore({ encode });
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add(set("A", 1));
      tx.add([set("B", 2), set("A", 3)]);
      await tx.commit();
      expect(send).toHaveBeenCalledWith(
        "k",
        [set("a", 1), set("b", 2), set("a", 3)],
        expect.any(String),
      );
      expect(valuesSeen(encode)).toEqual([{ a: 0 }, { a: 1 }]);
    });

    it("sends undo and redo actions as they are stored", async () => {
      const encode = createEncode();
      const { docs, controller, send } = setupStore({ encode });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("A", 1)]);
      await controller.undo("k");
      await controller.redo("k");
      expect(encode).toHaveBeenCalledTimes(1);
      expect(send.mock.calls.map(([, acts]) => acts)).toEqual([
        [set("a", 1)],
        [set("a", 0)],
        [set("a", 1)],
      ]);
    });
  });

  describe("settled", () => {
    /** @returns a probe that reads whether the settled promise resolved. */
    const watch = (promise: Promise<void>) => {
      let done = false;
      void promise.then(() => {
        done = true;
      });
      return async () => {
        await scheduler.nextTask();
        return done;
      };
    };

    it("resolves at once when nothing is pending", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      expect(await watch(controller.settled("k"))()).toBe(true);
    });

    it("resolves when the echo of the last pending dispatch arrives", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      await controller.dispatch("k", [set("a", 2)]);
      const done = watch(controller.settled("k"));
      controller.applyRemote("k", 1, send.mock.calls[0][2], [set("a", 1)]);
      expect(await done()).toBe(false);
      controller.applyRemote("k", 2, send.mock.calls[1][2], [set("a", 2)]);
      expect(await done()).toBe(true);
    });

    it("resolves when the Core refuses the pending dispatch", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      const done = watch(controller.settled("k"));
      calls[0].reject(new Error("boom"));
      await expect(dispatched).rejects.toThrow("boom");
      expect(await done()).toBe(true);
    });

    it("waits for the edits that a refused batch sends again alone", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller, downs } = setupStore({ send });
      // With the stream down, a send that resolves settles at once, without its echo.
      downs.notify();
      prime(docs, "k", { a: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const two = controller.dispatch("k", [set("b", 2)]);
      const bad = controller.dispatch("k", [set("bad", 1)]);
      calls[0].resolve();
      expect(await one).toBe(true);
      await expect.poll(() => calls).toHaveLength(2);
      const done = watch(controller.settled("k"));
      calls[1].refuse(new ValidationError("bad breaks a rule"));
      await expect.poll(() => calls).toHaveLength(3);
      expect(await done()).toBe(false);
      calls[2].resolve();
      expect(await two).toBe(true);
      await expect.poll(() => calls).toHaveLength(4);
      expect(await done()).toBe(false);
      calls[3].refuse(new ValidationError("bad breaks a rule"));
      await expect(bad).rejects.toThrow(ValidationError);
      expect(await done()).toBe(true);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 2 } });
    });

    it("waits for an edit queued behind a failed send", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller, downs } = setupStore({ send });
      downs.notify();
      prime(docs, "k", { a: 0 });
      const one = controller.dispatch("k", [set("a", 1)]);
      const queued = controller.dispatch("k", [set("b", 2)]);
      const done = watch(controller.settled("k"));
      calls[0].reject(new Unreachable());
      await expect(one).rejects.toThrow(Unreachable);
      await expect.poll(() => calls).toHaveLength(2);
      expect(await done()).toBe(false);
      calls[1].resolve();
      expect(await queued).toBe(true);
      expect(await done()).toBe(true);
      expect(docs.get("k")).toEqual({ values: { a: 0, b: 2 } });
    });

    it("waits for an open transaction until it aborts", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add(set("a", 1));
      const done = watch(controller.settled("k"));
      expect(await done()).toBe(false);
      tx.abort();
      expect(await done()).toBe(true);
    });

    it("resolves at once while an open transaction holds no actions", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      expect(controller.hasPending("k")).toBe(false);
      expect(await watch(controller.settled("k"))()).toBe(true);
      tx.abort();
    });

    it("resolves when the cache resets", async () => {
      const { docs, epochs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const done = watch(controller.settled("k"));
      epochs.notify(0);
      expect(await done()).toBe(true);
    });

    it("resolves when the doc is deleted", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const done = watch(controller.settled("k"));
      docs.delete("k");
      expect(await done()).toBe(true);
    });

    it.each([
      {
        of: "the doc",
        wait: async (controller: actions.Controller<string, Doc, Action>) => {
          await controller.dispatch("k", [set("a", 1)]);
          return { settled: controller.settled("k") };
        },
      },
      {
        of: "a transaction",
        wait: async (controller: actions.Controller<string, Doc, Action>) => {
          const tx = controller.transaction("k");
          tx.add(set("a", 1));
          await tx.commit();
          return { settled: tx.settled() };
        },
      },
    ])(
      "resolves for $of once the frame of the echo has changed each doc",
      async ({ wait }) => {
        const stream = new PushStreamer();
        const cache = new query.Cache({
          openStreamer: async () => stream,
          breaker: { baseInterval: TimeSpan.milliseconds(1) },
          onError: () => {},
        });
        onTestFinished(async () => await cache.close());
        const send = vi.fn<actions.SendDispatch<string, Action>>(async () => []);
        const createController = (name: string) => {
          const docs = cache.createTable<string, Doc>({ name });
          const controller = new actions.Controller<string, Doc, Action>({
            store: docs,
            onError: () => {},
            onEpoch: (callback) => cache.onEpoch(callback),
            onStreamDown: (callback) => cache.onStreamDown(callback),
            onMissed: (callback) => cache.onMissed(callback),
            applied: async () => await cache.applied(),
            reduce: reducer,
            send,
          });
          cache.listen(controller.listener(`${name}_action_set`, frameZ));
          return { docs, controller };
        };
        const formats = createController("formats");
        // The task change of the frame applies a task later, so no count of microtasks
        // reaches it.
        cache.listen({
          channel: "formats_action_set",
          records: "documents",
          schema: z.unknown(),
          onChange: async () => await scheduler.nextTask(),
        });
        const tasks = createController("tasks");
        await cache.ensureStreaming();
        prime(formats.docs, "k", { a: 0 });
        prime(tasks.docs, "j", { h: 0 });
        const { settled } = await wait(formats.controller);
        // The Core writes each commit as one frame, so the frame that echoes the
        // dispatch also holds what the same commit changed in another doc.
        stream.push(
          new framer.Frame({
            formats_action_set: new Series([
              {
                key: "k",
                dispatchKey: send.mock.calls[0][2],
                seq: 1,
                actions: [set("a", 1)],
              },
            ]),
            tasks_action_set: new Series([
              { key: "j", dispatchKey: "", seq: 1, actions: [set("h", 9)] },
            ]),
          }),
        );
        await settled;
        expect(tasks.docs.get("j")).toEqual({ values: { h: 9 } });
      },
    );

    it("resolves for an answered dispatch when the stream goes down", async () => {
      const { docs, downs, controller } = setupStore({
        send: async () => [set("h", 9)],
      });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const done = watch(controller.settled("k"));
      expect(await done()).toBe(false);
      downs.notify();
      expect(await done()).toBe(true);
      expect(docs.get("k")).toEqual({ values: { a: 1, h: 9 } });
    });

    describe("of a transaction", () => {
      it("resolves at the echo of its dispatch while another transaction is open", async () => {
        const { docs, controller, send } = setupStore();
        prime(docs, "k", { a: 0 });
        const open = controller.transaction("k");
        open.add(set("b", 2));
        const tx = controller.transaction("k");
        tx.add(set("a", 1));
        expect(await tx.commit()).toBe(true);
        const done = watch(tx.settled());
        expect(await done()).toBe(false);
        controller.applyRemote("k", 1, send.mock.calls[0][2], [set("a", 1)]);
        expect(await done()).toBe(true);
        expect(await watch(controller.settled("k"))()).toBe(false);
        open.abort();
      });

      it("resolves for an answered dispatch when the stream goes down", async () => {
        const { docs, downs, controller } = setupStore();
        prime(docs, "k", { a: 0 });
        const tx = controller.transaction("k");
        tx.add(set("a", 1));
        expect(await tx.commit()).toBe(true);
        const done = watch(tx.settled());
        expect(await done()).toBe(false);
        downs.notify();
        expect(await done()).toBe(true);
      });

      it("resolves when a read that holds its dispatch comes before the echo", async () => {
        const { docs, controller, send } = setupStore();
        docs.ingest("k", { values: { a: 0 } }, { seq: 1 });
        const tx = controller.transaction("k");
        tx.add(set("a", 1));
        expect(await tx.commit()).toBe(true);
        const done = watch(tx.settled());
        expect(await done()).toBe(false);
        docs.ingest("k", { values: { a: 1 } }, { mode: "set", seq: 2 });
        controller.applyRemote("k", 2, send.mock.calls[0][2], [set("a", 1)]);
        expect(await done()).toBe(true);
      });

      it("resolves at once when the commit sent nothing", async () => {
        const { docs, controller } = setupStore();
        prime(docs, "k", { a: 0 });
        const tx = controller.transaction("k");
        expect(await tx.commit()).toBe(false);
        expect(await watch(tx.settled())()).toBe(true);
      });
    });
  });

  describe("overlaid", () => {
    it("reports a doc with a pending dispatch as overlaid", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      prime(docs, "other", { a: 0 });
      expect([...docs.overlaid()]).toEqual([]);
      await controller.dispatch("k", [set("a", 1)]);
      expect([...docs.overlaid()]).toEqual(["k"]);
    });

    it("drops the doc once the echo of its dispatch settles it", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      controller.applyRemote("k", 1, send.mock.calls[0][2], [set("a", 1)]);
      expect([...docs.overlaid()]).toEqual([]);
    });

    it("drops the doc once the Core refuses its dispatch", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      expect([...docs.overlaid()]).toEqual(["k"]);
      calls[0].reject(new Error("boom"));
      await expect(dispatched).rejects.toThrow("boom");
      expect([...docs.overlaid()]).toEqual([]);
    });
  });

  describe("applyRemote", () => {
    it("applies foreign actions and stamps targets as remote-touched", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      // Push a local entry first so we can verify it gets marked stale.
      recordSet(controller, "k", "a", 1, 0);
      controller.applyRemote("k", 1, "foreign-1", [
        { type: "set", key: "a", value: 99 },
      ]);
      expect(docs.get("k")).toEqual({ values: { a: 99 } });
      expect(controller.prepareUndo("k")).toBeNull();
    });

    it("gives a foreign change the stream origin", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const listener = vi.fn();
      docs.subscribe(listener);
      controller.applyRemote("k", 1, "foreign-1", [set("a", 1)]);
      expect(listener).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ variant: "set", origin: "stream" }),
      );
    });

    it("gives a foreign create the stream origin", () => {
      const { docs, controller } = setupStore();
      const listener = vi.fn();
      docs.subscribe(listener);
      const doc = { values: { a: 0 } };
      controller.applyRemote("k", 1, "foreign-1", [{ type: "create", doc }]);
      expect(listener).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ variant: "set", origin: "stream" }),
      );
    });

    it("gives a foreign change beside a dispatch the stream origin", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0, b: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const listener = vi.fn();
      docs.subscribe(listener);
      controller.applyRemote("k", 1, "foreign-1", [set("b", 7)]);
      expect(listener).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ variant: "set", origin: "stream" }),
      );
    });

    it("gives an echo with derived fields the local origin", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const listener = vi.fn();
      docs.subscribe(listener);
      controller.applyRemote("k", 1, send.mock.calls[0][2], [set("a", 1), set("b", 9)]);
      expect(listener).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ variant: "set", origin: "local" }),
      );
    });

    it("gives a local dispatch the local origin", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const listener = vi.fn();
      docs.subscribe(listener);
      await controller.dispatch("k", [set("a", 1)]);
      expect(listener).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ variant: "set", origin: "local" }),
      );
    });

    it("is a no-op when the doc is not cached", () => {
      const { docs, controller } = setupStore();
      controller.applyRemote("missing", 1, "foreign-1", [
        { type: "set", key: "a", value: 1 },
      ]);
      expect(docs.get("missing")).toBeUndefined();
    });

    describe("a frame during a retrieve of the uncached doc", () => {
      it("fetches the doc again when the read predates the frame", async () => {
        const { fetch, calls } = createHeldFetch();
        const { docs, controller } = setupStore({ fetch });
        const read = docs.retrieve(["k"]);
        await expect.poll(() => calls.length).toBe(1);
        controller.applyRemote("k", 5, "foreign-1", [set("a", 1)]);
        calls[0](readOf(4, { a: 0 }));
        await read;
        await expect.poll(() => calls.length).toBe(2);
        calls[1](readOf(5, { a: 1 }));
        await expect.poll(() => docs.get("k")?.values).toEqual({ a: 1 });
      });

      it("does not fetch the doc again when the read holds the frame", async () => {
        const held = createHeldFetch();
        const fetch = vi.fn(async (_: string[]) => await held.fetch());
        const { calls } = held;
        const { docs, controller } = setupStore({ fetch });
        const read = docs.retrieve(["k"]);
        await expect.poll(() => calls.length).toBe(1);
        controller.applyRemote("k", 5, "foreign-1", [set("a", 1)]);
        calls[0](readOf(5, { a: 1 }));
        await read;
        // A refetch of "k" would join this batch.
        const next = docs.retrieve(["j"]);
        await expect.poll(() => calls.length).toBe(2);
        calls[1]({ records: [{ key: "j", values: {} }], seq: 6 });
        await next;
        expect(fetch.mock.calls.map(([keys]) => keys)).toEqual([["k"], ["j"]]);
        expect(docs.get("k")?.values).toEqual({ a: 1 });
      });
    });

    describe("listed fields", () => {
      const listed = (a: Action) => a.type === "set" && a.key === "name";

      it("fetches an uncached doc when a frame changes a listed field", async () => {
        const fetch = vi.fn(async (keys: string[]) =>
          keys.map((key) => ({ key, values: { name: 1 } })),
        );
        const { docs, controller } = setupStore({ fetch, listed });
        controller.applyRemote("missing", 1, "f-1", [set("name", 1)]);
        await expect
          .poll(() => docs.get("missing"))
          .toEqual({ key: "missing", values: { name: 1 } });
        expect(fetch).toHaveBeenCalledWith(["missing"]);
      });

      it("does not fetch an uncached doc for another field", async () => {
        const fetch = vi.fn(async () => []);
        const { controller } = setupStore({ fetch, listed });
        controller.applyRemote("missing", 1, "f-1", [set("a", 1)]);
        await sleep.sleep(TimeSpan.milliseconds(30));
        expect(fetch).not.toHaveBeenCalled();
      });

      it("fetches the doc again when a frame arrives during the fetch", async () => {
        const first = Promise.withResolvers<Array<Doc & { key: string }>>();
        const fetch = vi
          .fn<(keys: string[]) => Promise<Array<Doc & { key: string }>>>()
          .mockImplementationOnce(async () => await first.promise)
          .mockImplementation(async () => [{ key: "k", values: { name: 1, a: 2 } }]);
        const { docs, controller } = setupStore({ fetch, listed });
        controller.applyRemote("k", 1, "f-1", [set("name", 1)]);
        await expect.poll(() => fetch.mock.calls.length).toBe(1);
        controller.applyRemote("k", 2, "f-2", [set("a", 2)]);
        first.resolve([{ key: "k", values: { name: 1 } }]);
        await expect
          .poll(() => docs.get("k"))
          .toEqual({ key: "k", values: { name: 1, a: 2 } });
        expect(fetch).toHaveBeenCalledTimes(2);
        controller.applyRemote("k", 3, "f-3", [set("a", 3)]);
        expect(docs.get("k")?.values).toEqual({ name: 1, a: 3 });
      });

      it("fetches again when a frame arrives during a later fetch", async () => {
        let onFetch = () => {};
        let n = 0;
        const fetch = vi.fn(async (keys: string[]) => {
          n++;
          onFetch();
          return keys.map((key) => ({ key, values: { name: 1, a: n } }));
        });
        const { docs, controller } = setupStore({ fetch, listed });
        onFetch = () => {
          if (n <= 2) controller.applyRemote("k", n + 1, `f-${n + 1}`, [set("b", n)]);
        };
        controller.applyRemote("k", 1, "f-1", [set("name", 1)]);
        await expect
          .poll(() => docs.get("k"))
          .toEqual({ key: "k", values: { name: 1, a: 3 } });
        expect(fetch).toHaveBeenCalledTimes(3);
      });

      it("applies a frame to a doc that another read cached during the fetch", async () => {
        const first = Promise.withResolvers<Array<Doc & { key: string }>>();
        const fetch = vi.fn(async () => await first.promise);
        const { docs, controller } = setupStore({ fetch, listed });
        controller.applyRemote("k", 1, "f-1", [set("name", 1)]);
        await expect.poll(() => fetch.mock.calls.length).toBe(1);
        docs.set("k", { values: { name: 1 } });
        controller.applyRemote("k", 2, "f-2", [set("a", 2)]);
        expect(docs.get("k")?.values).toEqual({ name: 1, a: 2 });
        first.resolve([{ key: "k", values: { name: 1 } }]);
      });

      it("ignores a doc deleted before its fetch", async () => {
        const { controller, errors } = setupStore({ fetch: async () => [], listed });
        controller.applyRemote("gone", 1, "f-1", [set("name", 1)]);
        await sleep.sleep(TimeSpan.milliseconds(30));
        expect(errors).toEqual([]);
      });

      it("ignores a doc that the client cannot read", async () => {
        const fetch = vi.fn(async () => {
          throw new AccessDeniedError("cannot retrieve the doc");
        });
        const { controller, errors } = setupStore({ fetch, listed });
        controller.applyRemote("denied", 1, "f-1", [set("name", 1)]);
        await expect.poll(() => fetch.mock.calls.length).toBe(1);
        await sleep.sleep(TimeSpan.milliseconds(30));
        expect(errors).toEqual([]);
      });

      it("ignores a doc fetched while the client has no session", async () => {
        const fetch = vi.fn(async () => {
          throw new MissingCredentialsError("logged out");
        });
        const { controller, errors } = setupStore({ fetch, listed });
        controller.applyRemote("k", 1, "f-1", [set("name", 1)]);
        await expect.poll(() => fetch.mock.calls.length).toBe(1);
        await sleep.sleep(TimeSpan.milliseconds(30));
        expect(errors).toEqual([]);
      });

      it("reports a fetch that fails for another reason", async () => {
        const fetch = vi.fn(async () => {
          throw new ValidationError("bad doc");
        });
        const { controller, errors } = setupStore({ fetch, listed });
        controller.applyRemote("k", 1, "f-1", [set("name", 1)]);
        await expect.poll(() => errors.length).toBe(1);
      });
    });

    it("ingests a create-headed frame for a doc it has never cached", () => {
      const { docs, controller } = setupStore();
      controller.applyRemote("fresh", 1, "", [
        { type: "create", doc: { values: { a: 1 } } },
        { type: "set", key: "b", value: 2 },
      ]);
      expect(docs.get("fresh")).toEqual({ values: { a: 1, b: 2 } });
    });

    it("applies a foreign create to a cached doc", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      controller.applyRemote("k", 1, "", [
        { type: "create", doc: { values: { a: 9 } } },
        set("b", 2),
      ]);
      expect(docs.get("k")).toEqual({ values: { a: 9, b: 2 } });
    });

    it("orders dispatch frames after the create that seeded the doc", () => {
      const { docs, controller } = setupStore();
      controller.applyRemote("fresh", 1, "", [
        { type: "create", doc: { values: { a: 1 } } },
      ]);
      controller.applyRemote("fresh", 2, "f-1", [{ type: "set", key: "a", value: 5 }]);
      expect(docs.get("fresh")).toEqual({ values: { a: 5 } });
    });

    it("treats seq=0 as unstamped and always applies for legacy-server compat", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      controller.applyRemote("k", 0, "f-1", [{ type: "set", key: "a", value: 1 }]);
      controller.applyRemote("k", 0, "f-2", [{ type: "set", key: "a", value: 2 }]);
      expect(docs.get("k")).toEqual({ values: { a: 2 } });
    });

    it("leaves the doc untouched when the echo of the first pending dispatch arrives", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      const before = docs.get("k");
      controller.applyRemote("k", 1, calls[0].dispatchKey, [set("a", 1)]);
      expect(docs.get("k")).toBe(before);
      calls[0].resolve();
      await dispatched;
      expect(controller.hasPending("k")).toBe(false);
    });

    it("tells the doc's subscribers when the echo of the first pending dispatch arrives", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      const events: string[] = [];
      docs.subscribe((event) => events.push(event.variant), "k");
      controller.applyRemote("k", 1, calls[0].dispatchKey, [set("a", 1)]);
      expect(events).toEqual(["set"]);
      calls[0].resolve();
      await dispatched;
    });

    it("applies the actions that the Core adds to the echo of a dispatch", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      controller.applyRemote("k", 1, calls[0].dispatchKey, [set("a", 1), set("b", 2)]);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 2 } });
      calls[0].resolve();
      await dispatched;
      expect(controller.hasPending("k")).toBe(false);
    });

    it("does not mark targets remote-touched on own echoes", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const dispatchKey = send.mock.calls[0][2];
      controller.applyRemote("k", 1, dispatchKey, [set("a", 1)]);
      expect(controller.prepareUndo("k")).not.toBeNull();
    });

    it("applies a foreign frame under the pending dispatches", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0, b: 0 });
      void controller.dispatch("k", [set("a", 10)]);
      void controller.dispatch("k", [set("a", 20)]);
      expect(docs.get("k")).toEqual({ values: { a: 20, b: 0 } });
      controller.applyRemote("k", 1, calls[0].dispatchKey, [set("a", 10)]);
      expect(docs.get("k")).toEqual({ values: { a: 20, b: 0 } });
      controller.applyRemote("k", 2, "bob", [set("a", 5), set("b", 5)]);
      expect(docs.get("k")).toEqual({ values: { a: 20, b: 5 } });
      calls[0].resolve();
      await expect.poll(() => calls).toHaveLength(2);
      controller.applyRemote("k", 3, calls[1].dispatchKey, [set("a", 20)]);
      expect(docs.get("k")).toEqual({ values: { a: 20, b: 5 } });
      expect(controller.hasPending("k")).toBe(false);
    });

    it("applies an own echo in the order the Core applied it", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add(set("a", 1));
      await controller.dispatch("k", [set("a", 2)]);
      expect(docs.get("k")).toEqual({ values: { a: 2 } });
      // The Core applied the dispatch before the transaction that commits after it.
      controller.applyRemote("k", 1, send.mock.calls[0][2], [set("a", 2)]);
      expect(docs.get("k")).toEqual({ values: { a: 1 } });
      await tx.commit();
      controller.applyRemote("k", 2, send.mock.calls[1][2], [set("a", 1)]);
      expect(docs.get("k")).toEqual({ values: { a: 1 } });
      expect(controller.hasPending("k")).toBe(false);
    });

    it("keeps a pending edit when another writer replaces the doc before its echo", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0, b: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      // A fetch that read the doc before the Core applied the dispatch.
      docs.set("k", { values: { a: 0, b: 3 } });
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 3 } });
      const dispatchKey = send.mock.calls[0][2];
      controller.applyRemote("k", 1, dispatchKey, [set("a", 1)]);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 3 } });
    });

    it("notifies only the doc with the pending dispatches when another writer replaces it", () => {
      const { send } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0, b: 0 });
      void controller.dispatch("k", [set("a", 1)]);
      const seen: Doc[] = [];
      docs.subscribe((e) => {
        if (e.variant === "set") seen.push(e.value);
      }, "k");
      docs.set("k", { values: { a: 0, b: 3 } });
      expect(seen).toEqual([{ values: { a: 1, b: 3 } }]);
    });

    it("notifies nothing when another writer replaces a doc with what it holds", () => {
      const { send } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      void controller.dispatch("k", [set("a", 1)]);
      const listener = vi.fn();
      docs.subscribe(listener, "k");
      docs.set("k", { values: { a: 0 } });
      expect(listener).not.toHaveBeenCalled();
      expect(docs.get("k")).toEqual({ values: { a: 1 } });
    });

    it("stores a doc another writer puts in the table as is once nothing is pending", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      controller.applyRemote("k", 1, send.mock.calls[0][2], [set("a", 1)]);
      docs.set("k", { values: { a: 5 } });
      expect(docs.get("k")).toEqual({ values: { a: 5 } });
    });

    it("keeps a pending edit out of the base when another writer sets the doc", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0, b: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      docs.set("k", (prev) =>
        prev == null ? prev : { values: { ...prev.values, b: 3 } },
      );
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 3 } });
      calls[0].reject(new Error("boom"));
      await expect(dispatched).rejects.toThrow("boom");
      expect(docs.get("k")).toEqual({ values: { a: 0, b: 3 } });
    });

    it("restores the base when another writer's set that shows no change rolls back", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add(set("a", 1));
      const rollback = docs.set("k", { values: { a: 2 } });
      expect(docs.get("k")).toEqual({ values: { a: 1 } });
      rollback();
      tx.abort();
      expect(docs.get("k")).toEqual({ values: { a: 0 } });
    });

    it("shows an edit the Core saved while a failed delete hid the doc", async () => {
      let stored = { key: "k", values: { a: 0 } };
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ fetch: async () => [stored], send });
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      const restore = docs.delete("k");
      stored = { key: "k", values: { a: 1 } };
      calls[0].resolve();
      await dispatched;
      controller.applyRemote("k", 1, calls[0].dispatchKey, [set("a", 1)]);
      restore();
      await expect.poll(() => docs.get("k")).toEqual(stored);
    });

    it("applies pending dispatches again on a doc another writer replaced", async () => {
      const { send } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      void controller.dispatch("k", [set("a", 1)]);
      docs.set("k", { values: { a: 0, b: 4 } });
      void controller.dispatch("k", [set("c", 2)]);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 4, c: 2 } });
    });

    it("applies a pending dispatch once on a create that another writer sends", async () => {
      const { send, calls } = createHeldSend();
      // Adds instead of sets, so a second apply shows.
      const reduce: typeof reducer = (doc, acts) =>
        reducer(
          doc,
          acts.map((a) =>
            a.type === "set" ? { ...a, value: (doc.values[a.key] ?? 0) + a.value } : a,
          ),
        );
      const { docs, controller } = setupStore({ send, reduce });
      prime(docs, "k", { a: 1, b: 1 });
      const dispatched = controller.dispatch("k", [set("a", 10)]);
      controller.applyRemote("k", 1, "", [
        { type: "create", doc: { values: { a: 1 } } },
      ]);
      expect(docs.get("k")).toEqual({ values: { a: 11 } });
      controller.applyRemote("k", 2, calls[0].dispatchKey, [set("a", 10)]);
      expect(docs.get("k")).toEqual({ values: { a: 11 } });
      calls[0].resolve();
      await dispatched;
      expect(controller.hasPending("k")).toBe(false);
    });

    it("applies a frame whose dispatch key is not pending as foreign", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      controller.applyRemote("k", 1, "stranger", [set("a", 7)]);
      expect(docs.get("k")).toEqual({ values: { a: 7 } });
    });
  });

  describe("epochs", () => {
    it("settles accepted dispatches whose echoes the gap may have lost", async () => {
      const { docs, epochs, controller } = setupStore({
        send: async () => [set("h", 9)],
      });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      epochs.notify(2);
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 1, h: 9 } });
      controller.applyRemote("k", 1, "foreign", [set("b", 2)]);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 2, h: 9 } });
    });

    it("settles a dispatch sent before the epoch changed when its send resolves", async () => {
      const { send, calls } = createHeldSend();
      const { docs, epochs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      epochs.notify(2);
      expect(controller.hasPending("k")).toBe(true);
      calls[0].resolve([set("h", 9)]);
      await dispatched;
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 1, h: 9 } });
    });

    it("settles a dispatch on its send in epoch 0, which has no stream", async () => {
      const { docs, epochs, controller } = setupStore({
        send: async () => [set("h", 9)],
      });
      epochs.notify(0);
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 1, h: 9 } });
      docs.set("k", { values: { a: 5 } });
      expect(docs.get("k")).toEqual({ values: { a: 5 } });
    });

    it("keeps a staged transaction pending across an epoch change", () => {
      const { docs, epochs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const tx = controller.transaction("k");
      tx.add(set("a", 1));
      epochs.notify(2);
      expect(controller.hasPending("k")).toBe(true);
      expect(docs.get("k")).toEqual({ values: { a: 1 } });
    });

    it("settles a dispatch the Core answers while the stream is down", async () => {
      const { send, calls } = createHeldSend();
      const { docs, downs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      downs.notify();
      expect(controller.hasPending("k")).toBe(true);
      calls[0].resolve();
      await dispatched;
      expect(controller.hasPending("k")).toBe(false);
    });

    it("waits for echoes again once the stream reopens", async () => {
      const { docs, epochs, downs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      downs.notify();
      epochs.notify(2);
      await controller.dispatch("k", [set("a", 1)]);
      expect(controller.hasPending("k")).toBe(true);
    });

    it("clears pending dispatches and undo stacks when the cache resets", async () => {
      const { docs, epochs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      expect(controller.hasUndo("k")).toBe(true);
      epochs.notify(0);
      expect(controller.hasUndo("k")).toBe(false);
      expect(controller.hasPending("k")).toBe(false);
    });
  });

  describe("misses", () => {
    it("should settle an answered dispatch when the stream misses changes", async () => {
      const { docs, misses, controller } = setupStore({
        send: async () => [set("h", 9)],
      });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      misses.notify();
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 1, h: 9 } });
    });

    it("should settle a dispatch sent before a miss when its send resolves", async () => {
      const { send, calls } = createHeldSend();
      const { docs, misses, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      misses.notify();
      expect(controller.hasPending("k")).toBe(true);
      const events = vi.fn();
      docs.subscribe(events, "k");
      calls[0].resolve();
      await dispatched;
      expect(controller.hasPending("k")).toBe(false);
      // A list that the Core answered before it applied the dispatch places the doc
      // again.
      expect(events).toHaveBeenCalledWith(
        expect.objectContaining({ variant: "set", key: "k" }),
      );
    });

    it("should drop the echo of a dispatch that a miss settled", async () => {
      const { docs, misses, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      misses.notify();
      controller.applyRemote("k", 0, send.mock.calls[0][2], [set("a", 1)]);
      controller.applyRemote("k", 0, "foreign", [set("b", 2)]);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 2 } });
    });

    it("should wait for the echo of a dispatch sent after a miss", async () => {
      const { docs, misses, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      misses.notify();
      await controller.dispatch("k", [set("a", 1)]);
      expect(controller.hasPending("k")).toBe(true);
    });
  });

  describe("a refresh during a frame", () => {
    it("keeps the newer read when the echo of an older state arrives", async () => {
      const held = createHeldFetch();
      const { docs, controller, send } = setupStore({ fetch: held.fetch });
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      await controller.dispatch("k", [set("a", 1)]);
      const refreshed = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(1);
      controller.applyRemote("k", 2, send.mock.calls[0][2], [set("a", 1)]);
      held.calls[0](readOf(3, { a: 1, b: 5 }));
      await refreshed;
      expect(docs.get("k")?.values).toEqual({ a: 1, b: 5 });
    });

    it("keeps the newer read when a foreign frame arrives", async () => {
      const held = createHeldFetch();
      const { docs, controller } = setupStore({ fetch: held.fetch });
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      const refreshed = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(1);
      controller.applyRemote("k", 2, "foreign", [set("a", 1)]);
      held.calls[0](readOf(3, { a: 1, b: 5 }));
      await refreshed;
      expect(docs.get("k")?.values).toEqual({ a: 1, b: 5 });
    });

    it("keeps the newer read when a frame that an earlier read holds arrives", async () => {
      const held = createHeldFetch();
      const { docs, controller } = setupStore({ fetch: held.fetch });
      docs.ingest("k", { values: { a: 0 } }, { seq: 10 });
      const refreshed = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(1);
      controller.applyRemote("k", 9, "foreign", [set("a", 0)]);
      held.calls[0](readOf(12, { a: 3 }));
      await refreshed;
      expect(docs.get("k")?.values).toEqual({ a: 3 });
    });

    it("applies each batch of one commit", () => {
      const { docs, controller } = setupStore();
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      controller.applyRemote("k", 2, "first", [set("a", 1)]);
      controller.applyRemote("k", 2, "second", [set("b", 1)]);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 1 } });
    });

    it("keeps a frame that a fetch from before the stream reopened predates", async () => {
      const held = createHeldFetch();
      const { docs, epochs, downs, controller } = setupStore({ fetch: held.fetch });
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      const refreshed = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(1);
      controller.applyRemote("k", 2, "foreign", [set("a", 1)]);
      downs.notify();
      docs.streamOpened();
      epochs.notify(2);
      const reconciled = docs.reconcile();
      expect(held.calls).toHaveLength(2);
      // The first read predates the frame before the drop.
      held.calls[0](readOf(1, { a: 0, b: 0 }));
      await refreshed;
      controller.applyRemote("k", 4, "foreign", [set("b", 3)]);
      // The reconcile, and the fetch again of the read it spanned, predate the last
      // frame.
      held.calls[1](readOf(3, { a: 1, b: 0 }));
      await reconciled;
      await expect.poll(() => held.calls).toHaveLength(3);
      held.calls[2](readOf(3, { a: 1, b: 0 }));
      await sleep.sleep(TimeSpan.milliseconds(1));
      expect(docs.get("k")?.values).toEqual({ a: 1, b: 3 });
    });

    it("fetches the doc again when an edit settles without its echo during a reconcile", async () => {
      const held = createHeldFetch();
      const { send, calls } = createHeldSend();
      const { docs, misses, controller } = setupStore({ send, fetch: held.fetch });
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      calls[0].resolve();
      await dispatched;
      // After a miss, the cache starts the reconcile before it tells the controller.
      const reconciled = docs.reconcile();
      misses.notify();
      expect(controller.hasPending("k")).toBe(false);
      // The read holds the edit and a change that the stream missed.
      held.calls[0](readOf(3, { a: 1, b: 2 }));
      await reconciled;
      await expect.poll(() => held.calls).toHaveLength(2);
      held.calls[1](readOf(3, { a: 1, b: 2 }));
      await expect.poll(() => docs.get("k")?.values).toEqual({ a: 1, b: 2 });
    });

    it("fetches the doc once after an edit when several reads skip it", async () => {
      const held = createHeldFetch();
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send, fetch: held.fetch });
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      const first = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(1);
      const second = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(2);
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      held.calls[0](readOf(1, { a: 0, b: 0 }));
      held.calls[1](readOf(1, { a: 0, b: 0 }));
      await Promise.all([first, second]);
      // No fetch while the edit is pending.
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(held.calls).toHaveLength(2);
      controller.applyRemote("k", 2, calls[0].dispatchKey, [set("a", 1)]);
      calls[0].resolve();
      await dispatched;
      await expect.poll(() => held.calls).toHaveLength(3);
      held.calls[2](readOf(2, { a: 1, b: 0 }));
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(held.calls).toHaveLength(3);
      expect(docs.get("k")?.values).toEqual({ a: 1, b: 0 });
    });

    it("fetches the doc once when a write keeps out several reads", async () => {
      const held = createHeldFetch();
      const { docs } = setupStore({ fetch: held.fetch });
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      const first = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(1);
      const second = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(2);
      docs.set("k", { values: { a: 0, b: 1 } });
      held.calls[0](readOf(1, { a: 0, b: 0 }));
      held.calls[1](readOf(1, { a: 0, b: 0 }));
      await Promise.all([first, second]);
      await expect.poll(() => held.calls).toHaveLength(3);
      held.calls[2](readOf(2, { a: 5, b: 1 }));
      await expect.poll(() => docs.get("k")?.values).toEqual({ a: 5, b: 1 });
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(held.calls).toHaveLength(3);
    });

    it("fetches the doc once when a read that a write kept out lands after the fetch", async () => {
      const held = createHeldFetch();
      const { docs } = setupStore({ fetch: held.fetch });
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      const first = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(1);
      const second = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(2);
      docs.set("k", { values: { a: 0, b: 1 } });
      held.calls[0](readOf(1, { a: 0, b: 0 }));
      await first;
      await expect.poll(() => held.calls).toHaveLength(3);
      held.calls[2](readOf(2, { a: 5, b: 1 }));
      await expect.poll(() => docs.get("k")?.values).toEqual({ a: 5, b: 1 });
      held.calls[1](readOf(1, { a: 0, b: 0 }));
      await second;
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(held.calls).toHaveLength(3);
      expect(docs.get("k")?.values).toEqual({ a: 5, b: 1 });
    });

    it("fetches the doc again when a read that a write kept out lands after a failed fetch", async () => {
      const held = createHeldFetch();
      const { docs, errors } = setupStore({ fetch: held.fetch });
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      const first = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(1);
      const second = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(2);
      docs.set("k", { values: { a: 0, b: 1 } });
      held.calls[0](readOf(1, { a: 0, b: 0 }));
      await first;
      await expect.poll(() => held.calls).toHaveLength(3);
      held.fails[2](new Error("fetch failed"));
      await expect.poll(() => errors).toHaveLength(1);
      held.calls[1](readOf(1, { a: 0, b: 0 }));
      await second;
      await expect.poll(() => held.calls).toHaveLength(4);
      held.calls[3](readOf(2, { a: 5, b: 1 }));
      await expect.poll(() => docs.get("k")?.values).toEqual({ a: 5, b: 1 });
    });

    it("fetches the doc again when a frame during a plain refresh comes over a stale write", async () => {
      const held = createHeldFetch();
      const { docs, controller } = setupStore({ fetch: held.fetch });
      docs.ingest("k", { values: { a: 0, b: 1 } }, { seq: 1 });
      // A copy from before commit 1, written with no seq.
      docs.set("k", { values: { a: 0, b: 0 } });
      const refreshed = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(1);
      controller.applyRemote("k", 3, "foreign", [set("a", 3)]);
      held.calls[0](readOf(2, { a: 0, b: 1 }));
      await refreshed;
      await expect.poll(() => held.calls).toHaveLength(2);
      held.calls[1](readOf(3, { a: 3, b: 1 }));
      await expect.poll(() => docs.get("k")?.values).toEqual({ a: 3, b: 1 });
    });

    it("fetches the doc again when a write keeps out the read of its fetch", async () => {
      const held = createHeldFetch();
      const { docs } = setupStore({ fetch: held.fetch });
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      const refreshed = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(1);
      docs.set("k", { values: { a: 0, b: 1 } });
      held.calls[0](readOf(1, { a: 0, b: 0 }));
      await refreshed;
      await expect.poll(() => held.calls).toHaveLength(2);
      docs.set("k", { values: { a: 0, b: 2 } });
      held.calls[1](readOf(2, { a: 5, b: 1 }));
      await expect.poll(() => held.calls).toHaveLength(3);
      held.calls[2](readOf(3, { a: 5, b: 2 }));
      await expect.poll(() => docs.get("k")?.values).toEqual({ a: 5, b: 2 });
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(held.calls).toHaveLength(3);
    });

    it("fetches the doc again until a read after a reconcile lands", async () => {
      const held = createHeldFetch();
      const { docs, controller } = setupStore({ fetch: held.fetch });
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      // The stream missed the frame at seq 2, which set b to 2.
      const reconciled = docs.reconcile();
      controller.applyRemote("k", 3, "foreign", [set("a", 1)]);
      held.calls[0](readOf(2, { a: 0, b: 2 }));
      await reconciled;
      await expect.poll(() => held.calls).toHaveLength(2);
      // A frame during the fetch again keeps its read out too.
      controller.applyRemote("k", 4, "foreign", [set("a", 2)]);
      held.calls[1](readOf(3, { a: 1, b: 2 }));
      await expect.poll(() => held.calls).toHaveLength(3);
      held.calls[2](readOf(4, { a: 2, b: 2 }));
      await expect.poll(() => docs.get("k")?.values).toEqual({ a: 2, b: 2 });
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(held.calls).toHaveLength(3);
    });

    it("fetches the doc again when a frame keeps out the read after a reconcile that a fetch spans", async () => {
      const held = createHeldFetch();
      const { docs, controller } = setupStore({ fetch: held.fetch });
      const retrieved = docs.retrieve(["k"]);
      await expect.poll(() => held.calls).toHaveLength(1);
      // The stream missed the frame at seq 6, which set b to 6.
      docs.streamOpened();
      await docs.reconcile();
      held.calls[0](readOf(5, { a: 0, b: 0 }));
      await retrieved;
      await expect.poll(() => held.calls).toHaveLength(2);
      controller.applyRemote("k", 7, "foreign", [set("a", 7)]);
      held.calls[1](readOf(6, { a: 0, b: 6 }));
      await expect.poll(() => held.calls).toHaveLength(3);
      held.calls[2](readOf(7, { a: 7, b: 6 }));
      await expect.poll(() => docs.get("k")?.values).toEqual({ a: 7, b: 6 });
    });

    it("fetches nothing more when a frame keeps out the read of a refresh", async () => {
      const held = createHeldFetch();
      const { docs, controller } = setupStore({ fetch: held.fetch });
      docs.ingest("k", { values: { a: 2, b: 2 } }, { seq: 4 });
      const refreshed = docs.retrieve(["k"], { refresh: true });
      await expect.poll(() => held.calls).toHaveLength(1);
      controller.applyRemote("k", 6, "foreign", [set("b", 3)]);
      held.calls[0](readOf(5, { a: 2, b: 2 }));
      await refreshed;
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(held.calls).toHaveLength(1);
      expect(docs.get("k")?.values).toEqual({ a: 2, b: 3 });
    });
  });

  describe("a frame that the read of the doc holds", () => {
    it("keeps the undo entry of an edit made after the read", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      controller.applyRemote("k", 1, "foreign", [set("a", 0), set("b", 0)]);
      expect(docs.get("k")).toEqual({ values: { a: 1, b: 0 } });
      controller.applyRemote("k", 2, calls[0].dispatchKey, [set("a", 1)]);
      calls[0].resolve();
      await dispatched;
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("keeps the undo entry of an edit when a later read holds an older frame", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      docs.ingest("k", { values: { a: 0, b: 0 } }, { seq: 1 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      docs.ingest("k", { values: { a: 1, b: 7 } }, { mode: "set", seq: 3 });
      controller.applyRemote("k", 1, "foreign", [set("a", 0), set("b", 0)]);
      controller.applyRemote("k", 2, calls[0].dispatchKey, [set("a", 1)]);
      controller.applyRemote("k", 3, "other", [set("b", 7)]);
      calls[0].resolve();
      await dispatched;
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("marks the undo entry of an edit as stale when a read in a new epoch holds a newer frame", async () => {
      const { docs, epochs, controller } = setupStore();
      docs.ingest("k", { values: { a: 0 } }, { seq: 10 });
      await controller.dispatch("k", [set("a", 1)]);
      docs.streamOpened();
      epochs.notify(2);
      docs.ingest("k", { values: { a: 2 } }, { mode: "set", seq: 3 });
      controller.applyRemote("k", 2, "foreign", [set("a", 2)]);
      expect(controller.prepareUndo("k")).toBeNull();
    });

    it("marks the undo entry of an edit made before the read as stale", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      docs.ingest("k", { values: { a: 0 } }, { seq: 1 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      controller.applyRemote("k", 2, calls[0].dispatchKey, [set("a", 1)]);
      calls[0].resolve();
      await dispatched;
      docs.ingest("k", { values: { a: 5 } }, { mode: "set", seq: 3 });
      controller.applyRemote("k", 3, "foreign", [set("a", 5)]);
      expect(docs.get("k")).toEqual({ values: { a: 5 } });
      expect(controller.prepareUndo("k")).toBeNull();
    });

    it("keeps the stale mark of a late frame when an unrecorded send fails", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      docs.ingest("k", { values: { a: 0 } }, { seq: 1 });
      recordSet(controller, "k", "a", 1, 0);
      docs.ingest("k", { values: { a: 5 } }, { mode: "set", seq: 3 });
      const unrecorded = controller.dispatch("k", [set("a", 6)], { unrecorded: true });
      controller.applyRemote("k", 3, "foreign", [set("a", 5)]);
      calls[0].reject(new Error("boom"));
      await expect(unrecorded).rejects.toThrow("boom");
      expect(controller.prepareUndo("k")).toBeNull();
    });

    it("never shows an older value than the read", () => {
      const { docs, controller } = setupStore();
      docs.ingest("k", { values: { a: 5 } }, { seq: 2 });
      const shown: number[] = [];
      docs.subscribe(() => shown.push(docs.get("k")?.values.a ?? -1));
      controller.applyRemote("k", 1, "foreign", [set("a", 0)]);
      controller.applyRemote("k", 2, "foreign", [set("a", 5)]);
      controller.applyRemote("k", 3, "foreign", [set("a", 6)]);
      expect(shown).toEqual([5, 6]);
    });

    it("reports the frame as a stream write of a doc that a fetch found", () => {
      const { docs, controller } = setupStore();
      docs.ingest("k", { values: { a: 5 } }, { seq: 2 });
      const origins: query.SetOrigin[] = [];
      docs.subscribe((e) => {
        if (e.variant === "set") origins.push(e.origin);
      });
      controller.applyRemote("k", 2, "foreign", [set("a", 5)]);
      expect(origins).toEqual(["stream"]);
      expect(docs.get("k")).toEqual({ values: { a: 5 } });
    });

    it("removes the pending entry that the read holds", async () => {
      const { send, calls } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      docs.ingest("k", { values: { a: 0 } }, { seq: 1 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      docs.ingest("k", { values: { a: 1 } }, { mode: "set", seq: 2 });
      controller.applyRemote("k", 2, calls[0].dispatchKey, [set("a", 1)]);
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 1 } });
      calls[0].resolve();
      await dispatched;
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("never takes back an edit that settled before its echo", async () => {
      const { send, calls } = createHeldSend();
      const { docs, epochs, downs, controller } = setupStore({ send });
      downs.notify();
      docs.ingest("k", { values: { a: 5 } }, { seq: 1 });
      const dispatched = controller.dispatch("k", [set("a", 10)]);
      epochs.notify(2);
      calls[0].resolve();
      await dispatched;
      const shown: number[] = [];
      docs.subscribe(() => shown.push(docs.get("k")?.values.a ?? -1));
      controller.applyRemote("k", 1, "foreign", [set("a", 5)]);
      controller.applyRemote("k", 2, calls[0].dispatchKey, [set("a", 10)]);
      expect(docs.get("k")).toEqual({ values: { a: 10 } });
      expect(shown).toEqual([]);
    });
  });

  describe("an echo after its entry settled without it", () => {
    it("drops the echo when the stream opened during the send", async () => {
      const { send, calls } = createHeldSend();
      const { docs, epochs, downs, controller } = setupStore({ send });
      downs.notify();
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      epochs.notify(2);
      calls[0].resolve();
      await dispatched;
      expect(controller.hasPending("k")).toBe(false);
      controller.applyRemote("k", 7, calls[0].dispatchKey, [set("a", 1)]);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("drops the echo when the Core answered before the stream went live", async () => {
      const { send, calls } = createHeldSend();
      const { docs, epochs, downs, controller } = setupStore({ send });
      downs.notify();
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      calls[0].resolve();
      await dispatched;
      epochs.notify(2);
      controller.applyRemote("k", 7, calls[0].dispatchKey, [set("a", 1)]);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("drops the echo when the stream reconnected during the send", async () => {
      const { send, calls } = createHeldSend();
      const { docs, epochs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      epochs.notify(2);
      calls[0].resolve();
      await dispatched;
      controller.applyRemote("k", 7, calls[0].dispatchKey, [set("a", 1)]);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("forgets the entry two epochs after it settled", async () => {
      const { send, calls } = createHeldSend();
      const { docs, epochs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      epochs.notify(2);
      calls[0].resolve();
      await dispatched;
      epochs.notify(3);
      epochs.notify(4);
      controller.applyRemote("k", 1, calls[0].dispatchKey, [set("a", 5)]);
      expect(docs.get("k")).toEqual({ values: { a: 5 } });
    });
  });

  describe("echo deadline", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });

    afterEach(() => {
      vi.useRealTimers();
    });

    const createFetch = () =>
      vi.fn(async (keys: string[]) => keys.map((key) => ({ key, values: { a: 1 } })));

    it("fetches the doc once and settles when the echo is 10 s late", async () => {
      const fetch = createFetch();
      const { docs, controller } = setupStore({ fetch });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      const settled = controller.settled("k");
      await vi.advanceTimersByTimeAsync(9_999);
      expect(controller.hasPending("k")).toBe(true);
      await vi.advanceTimersByTimeAsync(1);
      await settled;
      await vi.advanceTimersByTimeAsync(1_000);
      expect(fetch).toHaveBeenCalledTimes(1);
      expect(fetch).toHaveBeenCalledWith(["k"]);
    });

    it("drops the echo when it comes after the deadline", async () => {
      const { docs, controller, send } = setupStore({ fetch: createFetch() });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      await vi.advanceTimersByTimeAsync(10_000);
      controller.applyRemote("k", 1, send.mock.calls[0][2], [set("a", 1)]);
      expect(controller.prepareUndo("k")?.actions).toEqual([set("a", 0)]);
    });

    it("fetches the doc only once no other entry is pending", async () => {
      const { send, calls } = createHeldSend();
      const fetch = createFetch();
      const { docs, controller } = setupStore({ send, fetch });
      prime(docs, "k", { a: 0 });
      const first = controller.dispatch("k", [set("a", 1)]);
      calls[0].resolve();
      await first;
      const second = controller.dispatch("k", [set("b", 2)]);
      await vi.advanceTimersByTimeAsync(11_000);
      expect(fetch).not.toHaveBeenCalled();
      calls[1].resolve();
      await second;
      await vi.advanceTimersByTimeAsync(11_000);
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("clears the deadline when the echo arrives", async () => {
      const fetch = createFetch();
      const { docs, controller, send } = setupStore({ fetch });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      controller.applyRemote("k", 1, send.mock.calls[0][2], [set("a", 1)]);
      await vi.advanceTimersByTimeAsync(11_000);
      expect(fetch).not.toHaveBeenCalled();
    });

    it("clears the deadline when the stream goes down", async () => {
      const fetch = createFetch();
      const { docs, downs, controller } = setupStore({ fetch });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("a", 1)]);
      downs.notify();
      await vi.advanceTimersByTimeAsync(11_000);
      expect(fetch).not.toHaveBeenCalled();
    });

    it("drops each late echo of a create that spans several docs", async () => {
      const { docs, controller } = setupStore({ fetch: createFetch() });
      prime(docs, "j", { a: 0 });
      prime(docs, "k", { a: 0 });
      let dispatchKey = "";
      await controller.create(["j", "k"], async (key) => {
        dispatchKey = key;
      });
      await vi.advanceTimersByTimeAsync(11_000);
      const create: Action = { type: "create", doc: { values: { a: 0 } } };
      controller.applyRemote("j", 1, dispatchKey, [create]);
      controller.applyRemote("k", 1, dispatchKey, [create]);
      expect(docs.get("j")).toEqual({ key: "j", values: { a: 1 } });
      expect(docs.get("k")).toEqual({ key: "k", values: { a: 1 } });
    });

    it("settles an echo whose added action edits an object that a dispatched one adds", async () => {
      interface Plot {
        ranges: Array<{ key: string; color?: string }>;
      }
      type PlotAction =
        | { type: "add"; range: { key: string } }
        | { type: "color"; key: string; color: string };
      const reduce = actions.createReduceAll<Plot, PlotAction>((draft, a) => {
        if (a.type === "add") draft.ranges.push(a.range);
        else {
          const range = draft.ranges.find(({ key }) => key === a.key);
          if (range != null) range.color = a.color;
        }
        return { inverse: [], targets: ["ranges"] };
      });
      const errors: Error[] = [];
      const onError = (error: Error) => errors.push(error);
      const docs = new query.Table<string, Plot>({
        name: "documents",
        onError,
        fetch: async () => [],
      });
      const epochs = new observe.Observer<number>();
      const color: PlotAction = { type: "color", key: "r", color: "#f00" };
      const controller = new actions.Controller<string, Plot, PlotAction>({
        store: docs,
        onError,
        onEpoch: (callback) => epochs.onChange(callback),
        onStreamDown: () => () => {},
        onMissed: () => () => {},
        applied: async () => {},
        reduce,
        send: async () => [color],
      });
      epochs.notify(1);
      docs.set("k", { ranges: [] });
      await controller.dispatch("k", [{ type: "add", range: { key: "r" } }]);
      const settled = controller.settled("k");
      await vi.advanceTimersByTimeAsync(10_000);
      await settled;
      expect(errors).toEqual([]);
      expect(docs.get("k")?.ranges).toEqual([{ key: "r", color: "#f00" }]);
    });

    const invalid: Action = { type: "invalid" };

    it("settles at the deadline an entry whose echo the base cannot hold", async () => {
      const fetch = createFetch();
      const { docs, controller, errors } = setupStore({
        fetch,
        send: async () => [invalid],
      });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("b", 1)]);
      const settled = controller.settled("k");
      await vi.advanceTimersByTimeAsync(10_000);
      await settled;
      expect(errors.map(statusOf)).toEqual([
        {
          message: "Failed to apply a change",
          subject: "Documents",
          description: REFRESHES_ON_THEIR_OWN,
        },
      ]);
      await vi.advanceTimersByTimeAsync(1_000);
      expect(fetch).toHaveBeenCalledExactlyOnceWith(["k"]);
      expect(docs.get("k")).toEqual({ key: "k", values: { a: 1 } });
    });

    it("settles on stream down an entry whose echo the base cannot hold", async () => {
      const fetch = createFetch();
      const { docs, downs, controller, errors } = setupStore({
        fetch,
        send: async () => [invalid],
      });
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [set("b", 1)]);
      downs.notify();
      expect(controller.hasPending("k")).toBe(false);
      expect(errors).toHaveLength(1);
      await vi.advanceTimersByTimeAsync(1_000);
      expect(fetch).toHaveBeenCalledExactlyOnceWith(["k"]);
    });

    it("settles an entry whose echo frame the base cannot hold", async () => {
      const fetch = createFetch();
      const { docs, controller, errors, send } = setupStore({ fetch });
      prime(docs, "j", { a: 0 });
      await controller.dispatch("j", [set("b", 1)]);
      await controller.dispatch("j", [set("c", 2)]);
      const [first] = send.mock.calls;
      controller.applyRemote("j", 1, first[2], [set("b", 1), invalid]);
      expect(errors).toHaveLength(1);
      expect(docs.get("j")).toEqual({ values: { a: 0, c: 2 } });
      expect(controller.hasPending("j")).toBe(true);
      controller.applyRemote("j", 2, send.mock.calls[1][2], [set("c", 2)]);
      expect(controller.hasPending("j")).toBe(false);
      await vi.advanceTimersByTimeAsync(1_000);
      expect(fetch).toHaveBeenCalledExactlyOnceWith(["j"]);
    });
  });

  describe("create", () => {
    it("holds the create pending so its echo does not revert later edits", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      let dispatchKey = "";
      const res = await controller.create(["k"], async (key) => {
        dispatchKey = key;
        return "created";
      });
      expect(res).toBe("created");
      await controller.dispatch("k", [set("a", 5)]);
      controller.applyRemote("k", 1, dispatchKey, [
        { type: "create", doc: { values: { a: 0 } } },
      ]);
      expect(docs.get("k")).toEqual({ values: { a: 5 } });
    });

    it("keeps the identity of the parts that a create echo leaves equal", async () => {
      interface Plot {
        name: string;
        rules: Array<{ key: string; position: number }>;
      }
      type PlotAction = { type: "create"; plot: Plot };
      const reduce = actions.createReduceAll<Plot, PlotAction>((draft, a) => {
        Object.assign(draft, a.plot);
        return { inverse: [], targets: [] };
      });
      const docs = new query.Table<string, Plot>({
        name: "documents",
        onError: () => {},
      });
      const epochs = new observe.Observer<number>();
      const controller = new actions.Controller<string, Plot, PlotAction>({
        store: docs,
        onError: () => {},
        onEpoch: (callback) => epochs.onChange(callback),
        onStreamDown: () => () => {},
        onMissed: () => () => {},
        applied: async () => {},
        reduce,
        send: async () => [],
      });
      epochs.notify(1);
      docs.set("k", { name: "local", rules: [{ key: "a", position: 1 }] });
      const { rules } = docs.get("k") ?? {};
      let dispatchKey = "";
      await controller.create(["k"], async (key) => {
        dispatchKey = key;
      });
      controller.applyRemote("k", 1, dispatchKey, [
        { type: "create", plot: { name: "core", rules: [{ key: "a", position: 1 }] } },
      ]);
      expect(docs.get("k")?.name).toEqual("core");
      expect(docs.get("k")?.rules).toBe(rules);
    });

    it("keeps a doc through a reconcile that runs before the create commits", async () => {
      const { docs, controller } = setupStore({ fetch: async () => [] });
      prime(docs, "k", { a: 0 });
      const created = Promise.withResolvers<string>();
      const done = controller.create(["k"], async () => await created.promise);
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      await docs.reconcile();
      created.resolve("created");
      await done;
      await dispatched;
      expect(docs.get("k")?.values).toEqual({ a: 1 });
    });

    it("keeps a doc when the create reply lands before a reconcile reply", async () => {
      const fetched = Promise.withResolvers<Array<Doc & { key: string }>>();
      const { docs, controller } = setupStore({
        fetch: async () => await fetched.promise,
      });
      prime(docs, "k", { a: 0 });
      const created = Promise.withResolvers<string>();
      const done = controller.create(["k"], async () => await created.promise);
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      const reconciled = docs.reconcile();
      created.resolve("created");
      await done;
      fetched.resolve([]);
      await reconciled;
      await dispatched;
      expect(docs.get("k")?.values).toEqual({ a: 1 });
    });

    it("removes the pending create and rethrows when the send fails", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      await expect(
        controller.create(["k"], async () => {
          throw new Error("boom");
        }),
      ).rejects.toThrow("boom");
      expect(controller.hasPending("k")).toBe(false);
    });

    it("throws a TooLargeError with no URL for a create that is too large", async () => {
      const { controller } = setupStore();
      const cause = new RequestTooLarge("[freighter] the request to http://core", {
        size: 5,
        limit: 4,
      });
      const create = controller.create(["k"], async () => {
        throw cause;
      });
      await expect(create).rejects.toBeInstanceOf(TooLargeError);
      await expect(create).rejects.toMatchObject({
        message: "the change is larger than the Core takes in one request",
        cause,
      });
    });

    it("skips keys whose doc is not cached", async () => {
      const { controller } = setupStore();
      const create = vi.fn(async () => "created");
      expect(await controller.create(["missing"], create)).toBe("created");
      expect(create).toHaveBeenCalledTimes(1);
      expect(controller.hasPending("missing")).toBe(false);
    });

    it("sends a dispatch made during the create after the create", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const created = Promise.withResolvers<string>();
      const done = controller.create(["k"], async () => await created.promise);
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      expect(docs.get("k")?.values).toEqual({ a: 1 });
      expect(send).not.toHaveBeenCalled();
      created.resolve("created");
      expect(await done).toBe("created");
      expect(await dispatched).toBe(true);
      expect(send.mock.calls[0][1]).toEqual([set("a", 1)]);
    });

    it("sends a dispatch made during a failed create after the create", async () => {
      const { docs, controller, send } = setupStore({
        send: async () => {
          throw new Error("not found");
        },
      });
      prime(docs, "k", { a: 0 });
      const created = Promise.withResolvers<string>();
      const done = controller.create(["k"], async () => await created.promise);
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      created.reject(new Error("create failed"));
      await expect(done).rejects.toThrow("create failed");
      await expect(dispatched).rejects.toThrow("not found");
      expect(send).toHaveBeenCalledTimes(1);
      expect(docs.get("k")?.values).toEqual({ a: 0 });
      expect(controller.hasUndo("k")).toBe(false);
      expect(controller.hasPending("k")).toBe(false);
    });

    it("sends one dispatch at a time for a key passed twice", async () => {
      const sent: Array<PromiseWithResolvers<[]>> = [];
      const { docs, controller, send } = setupStore({
        send: async () => {
          const result = Promise.withResolvers<[]>();
          sent.push(result);
          return await result.promise;
        },
      });
      prime(docs, "k", { a: 0 });
      const created = Promise.withResolvers<string>();
      const done = controller.create(["k", "k"], async () => await created.promise);
      const first = controller.dispatch("k", [set("a", 1)]);
      created.resolve("created");
      await done;
      await expect.poll(() => send.mock.calls.length).toBe(1);
      const second = controller.dispatch("k", [set("a", 2)]);
      await sleep.sleep(TimeSpan.milliseconds(5));
      expect(send).toHaveBeenCalledTimes(1);
      sent[0].resolve([]);
      expect(await first).toBe(true);
      await expect.poll(() => send.mock.calls.length).toBe(2);
      sent[1].resolve([]);
      expect(await second).toBe(true);
    });
  });

  const resZ = z.object({ actions: z.custom<Action>().array() });
  /** A batch client whose Core answers each send with the given added actions. */
  const createBatch = (...added: Action[][]) => {
    const send = vi.fn();
    added.forEach((a) => send.mockResolvedValueOnce({ responses: [{ actions: a }] }));
    send.mockRejectedValue(new Error("boom"));
    return new batch.Client({ send, use: vi.fn() });
  };

  describe("createRequest", () => {
    const payload = (dispatchKey: string) => ({ dispatchKey });

    it("holds the create pending until its echo arrives", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const req = controller.createRequest("/c", ["k"], payload);
      await createBatch([]).send([req]);
      expect(controller.hasPending("k")).toBe(true);
      controller.applyRemote("k", 1, req.payload.dispatchKey, [
        { type: "create", doc: { values: { a: 0 } } },
      ]);
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 0 } });
    });

    it("keeps a doc through a reconcile that runs before the batch commits", async () => {
      const { docs, controller } = setupStore({ fetch: async () => [] });
      prime(docs, "k", { a: 0 });
      const req = controller.createRequest("/c", ["k"], payload);
      req.apply();
      await docs.reconcile();
      expect(docs.get("k")).toEqual({ values: { a: 0 } });
    });

    it("removes the pending create when the batch fails", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const req = controller.createRequest("/c", ["k"], payload);
      await expect(createBatch().send([req])).rejects.toThrow("boom");
      expect(controller.hasPending("k")).toBe(false);
    });

    it("sends a dispatch made during the batch after the batch", async () => {
      const { docs, controller, send } = setupStore();
      prime(docs, "k", { a: 0 });
      const committed = Promise.withResolvers<{ responses: unknown[] }>();
      const commit = vi.fn();
      commit.mockReturnValueOnce(committed.promise);
      const client = new batch.Client({ send: commit, use: vi.fn() });
      const done = client.send([controller.createRequest("/c", ["k"], payload)]);
      const dispatched = controller.dispatch("k", [set("a", 1)]);
      expect(docs.get("k")?.values).toEqual({ a: 1 });
      expect(send).not.toHaveBeenCalled();
      committed.resolve({ responses: [{}] });
      await done;
      expect(await dispatched).toBe(true);
      expect(send.mock.calls[0][1]).toEqual([set("a", 1)]);
    });
  });

  describe("request", () => {
    it("does not revert a later batch when the echo of an earlier one arrives", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const client = createBatch([], []);
      const first = controller.request("/e", "k", [set("a", 1)], resZ);
      await client.send([first]);
      await client.send([controller.request("/e", "k", [set("a", 2)], resZ)]);
      controller.applyRemote("k", 1, first.payload.dispatchKey, [set("a", 1)]);
      expect(docs.get("k")).toEqual({ values: { a: 2 } });
    });

    it("holds the actions that the Core added once the batch commits", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const req = controller.request("/e", "k", [set("a", 1)], resZ);
      await createBatch([set("h", 9)]).send([req]);
      expect(docs.get("k")).toEqual({ values: { a: 1, h: 9 } });
      controller.applyRemote("k", 1, req.payload.dispatchKey, [
        set("a", 1),
        set("h", 9),
      ]);
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 1, h: 9 } });
    });

    it("settles when the echo arrives before the batch commits", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const req = controller.request("/e", "k", [set("a", 1)], resZ);
      req.apply?.();
      controller.applyRemote("k", 1, req.payload.dispatchKey, [set("a", 1)]);
      req.apply?.();
      req.applyResponse?.({ actions: [] });
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 1 } });
    });

    it("removes the pending actions when the batch fails", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const req = controller.request("/e", "k", [set("a", 1)], resZ);
      await expect(createBatch().send([req])).rejects.toThrow("boom");
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 0 } });
    });

    it("sends for a doc that is not cached", async () => {
      const { docs, controller } = setupStore();
      const req = controller.request("/e", "k", [set("a", 1)], resZ);
      await createBatch([]).send([req]);
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toBeUndefined();
    });

    it("does not hold a doc that was cached after the batch first applied", () => {
      const { docs, controller } = setupStore();
      const req = controller.request("/e", "k", [set("a", 1)], resZ);
      req.apply?.();
      prime(docs, "k", { a: 1 });
      req.apply?.();
      req.applyResponse?.({ actions: [] });
      expect(controller.hasPending("k")).toBe(false);
      expect(docs.get("k")).toEqual({ values: { a: 1 } });
    });
  });

  describe("markRemoteTouched", () => {
    it("is a no-op for empty targets", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k");
      // No throw, no state change observable to a fresh prepareUndo.
      controller.markRemoteTouched("k", []);
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("orders touches against entries by call order, not the clock", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      // Touch, then entry, with no delay between them: the entry is live.
      controller.markRemoteTouched("k", ["a"]);
      recordSet(controller, "k", "a", 1, 0);
      expect(controller.prepareUndo("k")).not.toBeNull();
      // Touch again immediately after: the entry is stale.
      controller.markRemoteTouched("k", ["a"]);
      expect(controller.prepareUndo("k")).toBeNull();
    });
  });

  describe("delete (cascade)", () => {
    it("drops the doc and its undo state for a single key", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      recordSet(controller, "k", "a", 1, 0);
      docs.delete("k");
      expect(docs.get("k")).toBeUndefined();
      expect(controller.hasUndo("k")).toBe(false);
    });

    it("drops both for an array of keys", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k1");
      prime(docs, "k2");
      recordSet(controller, "k1", "a", 1, 0);
      recordSet(controller, "k2", "a", 2, 0);
      docs.delete(["k1", "k2"]);
      expect(docs.has("k1")).toBe(false);
      expect(docs.has("k2")).toBe(false);
      expect(controller.hasUndo("k1")).toBe(false);
      expect(controller.hasUndo("k2")).toBe(false);
    });

    it("drops pending dispatches with the doc", () => {
      const { send } = createHeldSend();
      const { docs, controller } = setupStore({ send });
      prime(docs, "k", { a: 0 });
      void controller.dispatch("k", [set("a", 1)]);
      docs.delete("k");
      expect(controller.hasPending("k")).toBe(false);
    });

    it("drops both for a predicate match", () => {
      const { docs, controller } = setupStore();
      prime(docs, "keep", { a: 0 });
      prime(docs, "drop", { a: 0 });
      recordSet(controller, "drop", "a", 1, 0);
      docs.delete((_v, k) => k === "drop");
      expect(docs.get("drop")).toBeUndefined();
      expect(docs.get("keep")).toEqual({ values: { a: 0 } });
      expect(controller.hasUndo("drop")).toBe(false);
    });
  });

  describe("hasUndo / hasRedo", () => {
    it("is false initially and tracks the undo and redo stacks", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      expect(controller.hasUndo("k")).toBe(false);
      expect(controller.hasRedo("k")).toBe(false);
      recordSet(controller, "k", "a", 1, 0);
      expect(controller.hasUndo("k")).toBe(true);
      expect(controller.hasRedo("k")).toBe(false);
      controller.prepareUndo("k")?.commit();
      expect(controller.hasUndo("k")).toBe(false);
      expect(controller.hasRedo("k")).toBe(true);
      controller.prepareRedo("k")?.commit();
      expect(controller.hasUndo("k")).toBe(true);
      expect(controller.hasRedo("k")).toBe(false);
    });
  });

  describe("onUndoStateChange", () => {
    it("fires on entry record and on cascade delete", () => {
      const { docs, controller } = setupStore();
      const cb = vi.fn();
      controller.onUndoStateChange(cb, "k");
      prime(docs, "k", { a: 0 });
      recordSet(controller, "k", "a", 1, 0);
      expect(cb).toHaveBeenCalled();
      cb.mockClear();
      docs.delete("k");
      expect(cb).toHaveBeenCalled();
    });

    it("notifies on every stack mutation, even when entries coalesce", () => {
      const { docs, controller } = setupStore({
        coalesceWindow: TimeSpan.SECOND,
      });
      const cb = vi.fn();
      controller.onUndoStateChange(cb, "k");
      prime(docs, "k", { a: 0 });
      recordSet(controller, "k", "a", 1, 0);
      recordSet(controller, "k", "a", 2, 1);
      expect(cb).toHaveBeenCalledTimes(2);
    });

    it("stops firing after the destructor is called", () => {
      const { docs, controller } = setupStore();
      const cb = vi.fn();
      const off = controller.onUndoStateChange(cb, "k");
      prime(docs, "k", { a: 0 });
      off();
      recordSet(controller, "k", "a", 1, 0);
      expect(cb).not.toHaveBeenCalled();
    });
  });

  describe("onEdit", () => {
    const setA = (value: number): Action => ({ type: "set", key: "a", value });

    it("should give the actions of a dispatch, once the doc holds them", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const seen: unknown[] = [];
      controller.onEdit((actions) => seen.push([actions, docs.get("k")]), "k");
      await controller.dispatch("k", [setA(1)]);
      expect(seen).toEqual([[[setA(1)], { values: { a: 1 } }]]);
    });

    it("should give the actions that the preprocess and the encode return", async () => {
      const { docs, controller } = setupStore({
        encode: (_, acts) =>
          acts.map((a) => (a.type === "set" ? { ...a, key: a.key.toLowerCase() } : a)),
      });
      prime(docs, "k", { a: 0 });
      const cb = vi.fn();
      controller.onEdit(cb, "k");
      const preprocess = (_: Doc, acts: Action[]): Action[] => [
        ...acts,
        { type: "set", key: "B", value: 2 },
      ];
      await controller.dispatch("k", [setA(1)], { preprocess });
      await controller.dispatch("k", [setA(3)], { preprocess: () => [] });
      expect(cb.mock.calls).toEqual([[[setA(1), { type: "set", key: "b", value: 2 }]]]);
    });

    it("should give each add to a transaction, and not its commit", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const cb = vi.fn();
      controller.onEdit(cb, "k");
      const tx = controller.transaction("k");
      tx.add(setA(1));
      tx.add(setA(2));
      await tx.commit();
      expect(cb.mock.calls).toEqual([[[setA(1)]], [[setA(2)]]]);
    });

    it("should not fire for an undo, a redo, or an unrecorded dispatch", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      await controller.dispatch("k", [setA(1)]);
      const cb = vi.fn();
      controller.onEdit(cb, "k");
      await controller.undo("k");
      await controller.redo("k");
      await controller.dispatch("k", [setA(3)], { unrecorded: true });
      expect(docs.get("k")).toEqual({ values: { a: 3 } });
      expect(cb).not.toHaveBeenCalled();
    });

    it("should not fire for a change from another writer", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      const cb = vi.fn();
      controller.onEdit(cb, "k");
      void controller.listener("docs_dispatch", frameZ).onChange([
        {
          key: "k",
          dispatchKey: "remote-1",
          seq: 1,
          actions: [{ type: "set", key: "a", value: 4 }],
        },
      ]);
      expect(docs.get("k")).toEqual({ values: { a: 4 } });
      expect(cb).not.toHaveBeenCalled();
    });

    it("should not fire for another doc, or after the destructor", async () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      prime(docs, "other", { a: 0 });
      const cb = vi.fn();
      const off = controller.onEdit(cb, "k");
      await controller.dispatch("other", [setA(1)]);
      off();
      await controller.dispatch("k", [setA(1)]);
      expect(cb).not.toHaveBeenCalled();
    });
  });

  describe("listener", () => {
    it("applies broadcast frames from the channel to the controller", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 1 });
      const listener = controller.listener("docs_dispatch", frameZ);
      expect(listener.channel).toBe("docs_dispatch");
      void listener.onChange([
        {
          key: "k",
          dispatchKey: "remote-1",
          seq: 1,
          actions: [{ type: "set", key: "a", value: 42 }],
        },
      ]);
      expect(docs.get("k")).toEqual({ values: { a: 42 } });
    });

    it("applies the frames of one change as one batch of the store", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k", { a: 0 });
      prime(docs, "j", { a: 0 });
      const batches = vi.fn();
      docs.subscribeBatch(batches);
      const written = vi.fn();
      docs.hold({ held: () => [], written });
      void controller.listener("docs_dispatch", frameZ).onChange([
        { key: "k", dispatchKey: "b-1", seq: 1, actions: [set("a", 1)] },
        { key: "j", dispatchKey: "b-2", seq: 1, actions: [set("a", 2)] },
      ]);
      expect(batches).toHaveBeenCalledOnce();
      expect(batches.mock.calls[0][0].map(({ key }: { key: string }) => key)).toEqual([
        "k",
        "j",
      ]);
      expect(written).toHaveBeenCalledExactlyOnceWith(["k", "j"]);
    });

    const createFetch = () =>
      vi.fn(async (keys: string[]) => keys.map((key) => ({ key, values: { a: 7 } })));

    it("applies the frames after one that fails, and fetches its doc again", async () => {
      const fetch = createFetch();
      const { docs, controller, errors } = setupStore({ fetch });
      prime(docs, "k", { a: 0 });
      prime(docs, "j", { a: 0 });
      void controller.listener("docs_dispatch", frameZ).onChange([
        { key: "k", dispatchKey: "f-1", seq: 1, actions: [{ type: "invalid" }] },
        { key: "j", dispatchKey: "f-2", seq: 1, actions: [set("a", 2)] },
      ]);
      expect(docs.get("j")).toEqual({ values: { a: 2 } });
      expect(errors.map(statusOf)).toEqual([
        {
          message: "Failed to apply a change from another session",
          subject: "Documents",
          description: REFRESHES_ON_THEIR_OWN,
        },
      ]);
      expect((errors[0].cause as Error).message).toBe("the doc cannot hold the action");
      await expect.poll(() => docs.get("k")).toEqual({ key: "k", values: { a: 7 } });
      expect(fetch).toHaveBeenCalledExactlyOnceWith(["k"]);
    });

    it("reports a failed fetch of a doc that a frame could not change", async () => {
      const failure = new Error("the Core failed");
      const fetch = vi.fn(async (): Promise<Array<Doc & { key: string }>> => {
        throw failure;
      });
      const { docs, controller, errors } = setupStore({ fetch });
      prime(docs, "k", { a: 0 });
      void controller
        .listener("docs_dispatch", frameZ)
        .onChange([
          { key: "k", dispatchKey: "f-1", seq: 1, actions: [{ type: "invalid" }] },
        ]);
      await expect.poll(() => errors.length).toBe(2);
      expect(statusOf(errors[1])).toEqual({
        message: "Failed to fetch the latest version",
        subject: "Documents",
        description:
          "Views of documents may be out of date until they change again. Reload the " +
          "window to fetch them again.",
      });
      expect(errors[1].cause).toBe(failure);
    });

    it("applies a frame again after it failed to apply", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k");
      const child: Action = { type: "child", key: "a", value: 1 };
      controller.applyRemote("k", 1, "f-1", [child]);
      prime(docs, "k", { a: 0 });
      controller.applyRemote("k", 1, "f-1", [child]);
      expect(docs.get("k")).toEqual({ values: { a: 0, "a.child": 1 } });
    });

    it("fetches a doc whose frame failed once no dispatch is pending", async () => {
      const { send, calls } = createHeldSend();
      const fetch = createFetch();
      const { docs, controller } = setupStore({ send, fetch });
      prime(docs, "k", { a: 0 });
      const dispatched = controller.dispatch("k", [set("b", 1)]);
      controller.applyRemote("k", 1, "f-1", [{ type: "invalid" }]);
      await sleep.sleep(TimeSpan.milliseconds(30));
      expect(fetch).not.toHaveBeenCalled();
      calls[0].resolve();
      await dispatched;
      controller.applyRemote("k", 2, calls[0].dispatchKey, [set("b", 1)]);
      await expect.poll(() => fetch.mock.calls.length).toBe(1);
      expect(fetch).toHaveBeenCalledWith(["k"]);
    });

    it("fetches the doc of a frame that fails the schema", async () => {
      const fetch = createFetch();
      const { docs, controller } = setupStore({ fetch });
      prime(docs, "k", { a: 0 });
      controller
        .listener("docs_dispatch", frameZ)
        .onInvalid?.({ key: "k", seq: -1 }, new Error("invalid seq"));
      await expect.poll(() => docs.get("k")).toEqual({ key: "k", values: { a: 7 } });
      expect(fetch).toHaveBeenCalledExactlyOnceWith(["k"]);
    });

    it("fetches a failed doc again when a later frame writes it", async () => {
      const fetch = createFetch();
      const { docs, controller } = setupStore({ fetch });
      prime(docs, "k", { a: 0 });
      await controller.listener("docs_dispatch", frameZ).onChange([
        { key: "k", dispatchKey: "f-1", seq: 1, actions: [{ type: "invalid" }] },
        { key: "k", dispatchKey: "f-2", seq: 2, actions: [set("b", 2)] },
      ]);
      await expect.poll(() => docs.get("k")).toEqual({ key: "k", values: { a: 7 } });
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("fetches the doc again when a dispatch fails during the fetch", async () => {
      const { send, calls } = createHeldSend();
      const held = Promise.withResolvers<void>();
      const fetch = vi.fn(async (keys: string[]) => {
        await held.promise;
        return keys.map((key) => ({ key, values: { a: 7 } }));
      });
      const { docs, controller } = setupStore({ send, fetch });
      prime(docs, "k", { a: 0 });
      controller.applyRemote("k", 1, "f-1", [{ type: "invalid" }]);
      const dispatched = controller.dispatch("k", [set("b", 1)]);
      calls[0].reject(new Error("boom"));
      await expect(dispatched).rejects.toThrow("boom");
      held.resolve();
      await expect.poll(() => docs.get("k")).toEqual({ key: "k", values: { a: 7 } });
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("fetches a failed doc again after a dispatch during the fetch", async () => {
      const { send, calls } = createHeldSend();
      const fetch = createFetch();
      const { docs, controller } = setupStore({ send, fetch });
      prime(docs, "k", { a: 0 });
      controller.applyRemote("k", 1, "f-1", [{ type: "invalid" }]);
      const dispatched = controller.dispatch("k", [set("b", 1)]);
      await expect.poll(() => fetch.mock.calls.length).toBe(1);
      calls[0].resolve();
      await dispatched;
      controller.applyRemote("k", 2, calls[0].dispatchKey, [set("b", 1)]);
      await expect.poll(() => docs.get("k")).toEqual({ key: "k", values: { a: 7 } });
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    describe("skim", () => {
      const keyZ = z.string();
      const actionParsed = vi.fn();
      const actionZ = z.any().superRefine((action) => actionParsed(action));
      const schema = actions.scopedZ(keyZ, actionZ) as unknown as z.ZodType<
        actions.Frame<string, Action>
      >;
      const listed = (action: Action) => action.type === "set" && action.key === "name";

      const setup = (opts: Parameters<typeof setupStore>[0] = {}) => {
        actionParsed.mockClear();
        const store = setupStore({ listed, ...opts });
        const listener = store.controller.listener("docs_dispatch", schema);
        const skim = (seq: number, acts: Action[], key = "k") =>
          listener.skim?.({ key, dispatch_key: `r-${seq}`, seq, actions: acts });
        // Reads each sample as the streamer does: skims it, or parses all of it.
        const receive = (...samples: Array<[number, Action[], string?]>) =>
          listener.onChange(
            samples.map(
              ([seq, acts, key = "k"]) =>
                skim(seq, acts, key) ??
                schema.parse({ key, dispatchKey: `r-${seq}`, seq, actions: acts }),
            ),
          );
        return { ...store, listener, skim, receive };
      };

      it("applies an edit of a doc that the store holds", () => {
        const { docs, skim, receive } = setup();
        prime(docs, "k", { a: 0 });
        expect(skim(1, [set("a", 1)])).toBeUndefined();
        void receive([1, [set("a", 1)]]);
        expect(docs.get("k")).toEqual({ values: { a: 1 } });
      });

      it("parses no action of a doc that the store does not hold", () => {
        const fetch = createFetch();
        const { docs, errors, receive } = setup({ fetch });
        void receive([1, [set("a", 1), set("b", 2)]]);
        expect(actionParsed).not.toHaveBeenCalled();
        expect(docs.has("k")).toBe(false);
        expect(fetch).not.toHaveBeenCalled();
        expect(errors).toEqual([]);
      });

      it("applies an edit when the doc is cached after the skim", async () => {
        const { docs, listener, skim } = setup();
        const frame = skim(1, [set("a", 1)]);
        if (frame == null) throw new Error("the edit was not skimmed");
        prime(docs, "k", { a: 0, b: 2 });
        await listener.onChange([frame]);
        expect(docs.get("k")).toEqual({ values: { a: 1, b: 2 } });
      });

      it("applies an edit that follows the create of its doc in one batch", () => {
        const { docs, receive } = setup();
        void receive(
          [1, [{ type: "create", doc: { values: { a: 0 } } }]],
          [2, [set("a", 5)]],
        );
        expect(docs.get("k")).toEqual({ values: { a: 5 } });
      });

      it("fetches the doc again when an edit comes during its fetch", async () => {
        const answers = [
          Promise.withResolvers<number>(),
          Promise.withResolvers<number>(),
        ];
        let calls = 0;
        const fetch = vi.fn(async (keys: string[]) => {
          const a = await answers[calls++].promise;
          return keys.map((key) => ({ key, values: { a } }));
        });
        const { docs, receive } = setup({ fetch });
        void receive([1, [set("name", 1)]]);
        await expect.poll(() => fetch.mock.calls.length).toBe(1);
        void receive([2, [set("a", 2)]]);
        answers[0].resolve(1);
        await expect.poll(() => fetch.mock.calls.length).toBe(2);
        answers[1].resolve(2);
        await expect.poll(() => docs.get("k")).toEqual({ key: "k", values: { a: 2 } });
      });

      it("fetches a doc that the store does not hold when a rename comes", async () => {
        const fetch = createFetch();
        const { docs, receive } = setup({ fetch });
        void receive([1, [set("a", 1), set("name", 1)]]);
        await expect.poll(() => docs.get("k")).toEqual({ key: "k", values: { a: 7 } });
        expect(fetch).toHaveBeenCalledExactlyOnceWith(["k"]);
      });

      it("skims an edit of a doc after its delete", () => {
        const { docs, receive } = setup();
        prime(docs, "k", { a: 0 });
        docs.delete("k");
        void receive([1, [set("a", 1)]]);
        expect(actionParsed).not.toHaveBeenCalled();
        expect(docs.has("k")).toBe(false);
      });

      it("reports the actions that the schema rejects once the doc is cached", async () => {
        const fetch = createFetch();
        const { docs, errors, controller } = setupStore({ fetch });
        const strict = actions.scopedZ(keyZ, z.object({ type: z.literal("set") }));
        const listener = controller.listener(
          "docs_dispatch",
          strict as unknown as z.ZodType<actions.Frame<string, Action>>,
        );
        const frame = listener.skim?.({
          key: "k",
          dispatch_key: "r-1",
          seq: 1,
          actions: [{ type: "invalid" }],
        });
        if (frame == null) throw new Error("the edit was not skimmed");
        prime(docs, "k", { a: 0 });
        await listener.onChange([frame]);
        expect(errors.map((e) => statusOf(e).message)).toEqual([
          "Failed to apply a change from another session",
        ]);
        await expect.poll(() => docs.get("k")).toEqual({ key: "k", values: { a: 7 } });
      });

      it("leaves a sample that is not a frame to the schema", () => {
        const { listener } = setup();
        expect(listener.skim?.("k")).toBeUndefined();
        expect(listener.skim?.({ key: "k", seq: 1 })).toBeUndefined();
      });
    });

    describe("a frame with many actions", () => {
      const COUNT = 100;
      const many = (value: number): Action[] =>
        Array.from({ length: COUNT }, (_, i) => set(`f${i}`, value));
      const values = (value: number) =>
        Object.fromEntries(Array.from({ length: COUNT }, (_, i) => [`f${i}`, value]));

      // Holds the first pause of the slices until the spec releases it.
      const holdSlices = () => {
        const reached = Promise.withResolvers<void>();
        const held = Promise.withResolvers<void>();
        const spy = vi
          .spyOn(scheduler.Slicer.prototype, "pause")
          .mockImplementationOnce(async () => {
            reached.resolve();
            await held.promise;
          });
        onTestFinished(() => spy.mockRestore());
        return { reached: reached.promise, release: held.resolve };
      };

      const setup = (opts: Parameters<typeof setupStore>[0] = {}) => {
        const store = setupStore(opts);
        const listener = store.controller.listener("docs_dispatch", frameZ);
        const receive = async (seq: number, acts: Action[], dispatchKey = `r-${seq}`) =>
          await listener.onChange([{ key: "k", dispatchKey, seq, actions: acts }]);
        return { ...store, listener, receive };
      };

      it("changes the doc in one step, after the last slice", async () => {
        const { docs, receive } = setup();
        prime(docs, "k", { a: 0 });
        const changes = vi.fn();
        docs.subscribe(changes, "k");
        const { reached, release } = holdSlices();
        const done = receive(1, many(1));
        await reached;
        expect(docs.get("k")).toEqual({ values: { a: 0 } });
        expect(changes).not.toHaveBeenCalled();
        release();
        await done;
        expect(docs.get("k")).toEqual({ values: { a: 0, ...values(1) } });
        expect(changes).toHaveBeenCalledOnce();
      });

      it("applies a later frame of the stream after the slices", async () => {
        const stream = new PushStreamer();
        const cache = new query.Cache({ openStreamer: async () => stream });
        onTestFinished(async () => await cache.close());
        const docs = cache.createTable<string, Doc>({ name: "documents" });
        const controller = new actions.Controller<string, Doc, Action>({
          store: docs,
          ...actions.cacheHooks(cache),
          reduce: reducer,
          send: async () => [],
        });
        cache.listen(controller.listener("docs_dispatch", frameZ));
        await cache.ensureStreaming();
        prime(docs, "k", { a: 0 });
        const push = (seq: number, acts: Action[]) =>
          stream.push(
            new framer.Frame({
              docs_dispatch: new Series([
                { key: "k", dispatch_key: `r-${seq}`, seq, actions: acts },
              ]),
            }),
          );
        const { reached, release } = holdSlices();
        push(1, many(1));
        await reached;
        push(2, [set("f0", 2)]);
        // A trim keeps a doc that a view shows.
        const off = docs.subscribe(() => {}, "k");
        onTestFinished(off);
        docs.trim(0);
        docs.trim(0);
        expect(docs.get("k")).toEqual({ values: { a: 0 } });
        release();
        await expect
          .poll(() => docs.get("k"))
          .toEqual({ values: { a: 0, ...values(1), f0: 2 } });
      });

      it("changes the doc in a task of its own", async () => {
        const { docs, receive } = setup();
        prime(docs, "k");
        const pause = vi.spyOn(scheduler.Slicer.prototype, "pause");
        onTestFinished(() => pause.mockRestore());
        let last: unknown;
        docs.subscribe(() => {
          last = pause.mock.results.at(-1)?.value;
        }, "k");
        await receive(1, many(1));
        // A pause that gives the thread back returns a promise.
        expect(last).toBeInstanceOf(Promise);
      });

      describe("a handler that prepares for the doc", () => {
        /** Adds a handler that waits until the spec releases it. */
        const holdPrepare = (controller: ReturnType<typeof setup>["controller"]) => {
          const reached = Promise.withResolvers<void>();
          const held = Promise.withResolvers<void>();
          const handler = vi.fn(async () => {
            reached.resolve();
            await held.promise;
          });
          controller.onPrepare(handler, "k");
          return { handler, reached: reached.promise, release: held.resolve };
        };

        it("gets the doc that the store then holds, before the store changes", async () => {
          const { docs, controller, receive } = setup();
          prime(docs, "k", { a: 0 });
          const seen: unknown[] = [];
          controller.onPrepare(async (next) => {
            seen.push(next, docs.get("k"));
            await Promise.resolve();
          }, "k");
          await receive(1, many(1));
          expect(seen).toEqual([
            { values: { a: 0, ...values(1) } },
            { values: { a: 0 } },
          ]);
          expect(docs.get("k")).toBe(seen[0]);
        });

        it("runs once while this client keeps editing", async () => {
          const { docs, controller, receive } = setup();
          prime(docs, "k", { a: 0 });
          const { handler, reached, release } = holdPrepare(controller);
          const done = receive(1, many(1));
          await reached;
          await controller.dispatch("k", [set("a", 5)]);
          await controller.dispatch("k", [set("f0", 9)]);
          release();
          await done;
          expect(docs.get("k")).toEqual({ values: { ...values(1), a: 5, f0: 9 } });
          expect(handler).toHaveBeenCalledOnce();
        });

        it("runs once when a read replaces the doc", async () => {
          const { docs, controller, receive } = setup();
          prime(docs, "k", { a: 0 });
          const { handler, reached, release } = holdPrepare(controller);
          const done = receive(3, many(1));
          await reached;
          docs.ingest([{ key: "k", values: { a: 7 } }], { seq: 2 });
          release();
          await done;
          expect(docs.get("k")).toEqual({ values: { a: 7, ...values(1) } });
          expect(handler).toHaveBeenCalledOnce();
        });

        it("keeps the doc deleted when it is deleted in the meantime", async () => {
          const { docs, controller, receive } = setup();
          prime(docs, "k", { a: 0 });
          const { reached, release } = holdPrepare(controller);
          const done = receive(1, many(1));
          await reached;
          docs.delete("k");
          release();
          await done;
          expect(docs.has("k")).toBe(false);
        });

        it("fetches the doc when the stream reopens in the meantime", async () => {
          const fetch = createFetch();
          const { docs, controller, epochs, receive } = setup({ fetch });
          prime(docs, "k", { a: 0 });
          const { reached, release } = holdPrepare(controller);
          const done = receive(9, many(1));
          await reached;
          docs.streamOpened();
          epochs.notify(2);
          release();
          await done;
          await expect
            .poll(() => docs.get("k"))
            .toEqual({ key: "k", values: { a: 7 } });
        });

        it("reports its error, and the frame still applies", async () => {
          const { docs, controller, errors, receive } = setup();
          prime(docs, "k", { a: 0 });
          controller.onPrepare(
            async () => await Promise.reject(new Error("not prepared")),
            "k",
          );
          await receive(1, many(1));
          expect(errors.map(({ message }) => message)).toEqual(["not prepared"]);
          expect(docs.get("k")).toEqual({ values: { a: 0, ...values(1) } });
        });

        it("runs only for the docs with a large frame in a batch", async () => {
          const { docs, controller, listener } = setup();
          prime(docs, "k", { a: 0 });
          prime(docs, "other", { a: 0 });
          const seen: unknown[] = [];
          for (const key of ["k", "other"])
            controller.onPrepare(async (next) => {
              seen.push([key, next]);
              await Promise.resolve();
            }, key);
          await listener.onChange([
            { key: "other", dispatchKey: "r-1", seq: 1, actions: [set("a", 1)] },
            { key: "k", dispatchKey: "r-2", seq: 2, actions: many(1) },
            { key: "k", dispatchKey: "r-3", seq: 3, actions: [set("a", 2)] },
          ]);
          expect(seen).toEqual([["k", { values: { a: 2, ...values(1) } }]]);
          expect(docs.get("k")).toBe((seen as [string, unknown][])[0][1]);
          expect(docs.get("other")).toEqual({ values: { a: 1 } });
        });

        it("does not run while this client has an unconfirmed edit", async () => {
          const { send, calls } = createHeldSend();
          const { docs, controller, receive } = setup({ send });
          prime(docs, "k", { a: 0 });
          const handler = vi.fn(async () => await Promise.resolve());
          controller.onPrepare(handler, "k");
          const dispatched = controller.dispatch("k", [set("a", 5)]);
          await receive(1, many(1));
          expect(docs.get("k")).toEqual({ values: { ...values(1), a: 5 } });
          expect(handler).not.toHaveBeenCalled();
          calls[0].resolve();
          await dispatched;
          await receive(2, [set("a", 5)], calls[0].dispatchKey);
          await receive(3, many(2));
          expect(handler).toHaveBeenCalledOnce();
        });

        it("does not run for the echo of a large edit of this client", async () => {
          const { send, calls } = createHeldSend();
          const { docs, controller, receive } = setup({ send });
          prime(docs, "k", { a: 0 });
          const handler = vi.fn(async () => await Promise.resolve());
          controller.onPrepare(handler, "k");
          const dispatched = controller.dispatch("k", many(1));
          calls[0].resolve();
          await dispatched;
          await receive(1, many(1), calls[0].dispatchKey);
          expect(docs.get("k")).toEqual({ values: { a: 0, ...values(1) } });
          expect(handler).not.toHaveBeenCalled();
        });

        it("does not run for an echo that comes after its edit settled", async () => {
          const { send, calls } = createHeldSend();
          const { docs, controller, epochs, receive } = setup({ send });
          prime(docs, "k", { a: 0 });
          const handler = vi.fn(async () => await Promise.resolve());
          controller.onPrepare(handler, "k");
          const dispatched = controller.dispatch("k", many(1));
          epochs.notify(2);
          calls[0].resolve();
          await dispatched;
          expect(controller.hasPending("k")).toBe(false);
          await receive(1, many(1), calls[0].dispatchKey);
          expect(handler).not.toHaveBeenCalled();
        });

        it("does not run for a small frame, for another doc, or once removed", async () => {
          const { docs, controller, receive } = setup();
          prime(docs, "k", { a: 0 });
          const handler = vi.fn(async () => await Promise.resolve());
          const remove = controller.onPrepare(handler, "k");
          controller.onPrepare(handler, "other");
          await receive(1, [set("a", 1)]);
          remove();
          await receive(2, many(1));
          expect(docs.get("k")).toEqual({ values: { a: 1, ...values(1) } });
          expect(handler).not.toHaveBeenCalled();
        });
      });

      it("reduces a few actions at a time, in order", async () => {
        const reduce = vi.fn(reducer);
        const { docs, receive } = setup({ reduce });
        prime(docs, "k");
        const acts = [...many(1), ...many(2)];
        await receive(1, acts);
        expect(docs.get("k")).toEqual({ values: values(2) });
        expect(reduce.mock.calls.length).toBeGreaterThan(1);
        expect(reduce.mock.calls.flatMap(([, slice]) => slice)).toEqual(acts);
      });

      it("keeps an edit of this client that comes during the slices", async () => {
        const { send, calls } = createHeldSend();
        const { docs, controller, receive } = setup({ send });
        prime(docs, "k", { a: 0 });
        const { reached, release } = holdSlices();
        const done = receive(1, many(1));
        await reached;
        const dispatched = controller.dispatch("k", [set("a", 5), set("f0", 9)]);
        expect(docs.get("k")).toEqual({ values: { a: 5, f0: 9 } });
        release();
        await done;
        // The Core applies the edit of this client after the frame.
        const after = { values: { ...values(1), a: 5, f0: 9 } };
        expect(docs.get("k")).toEqual(after);
        calls[0].resolve();
        await dispatched;
        await receive(2, [set("a", 5), set("f0", 9)], calls[0].dispatchKey);
        expect(docs.get("k")).toEqual(after);
        expect(controller.hasPending("k")).toBe(false);
      });

      it("removes a failed edit of this client and keeps the frame", async () => {
        const { send, calls } = createHeldSend();
        const { docs, controller, receive } = setup({ send });
        prime(docs, "k", { a: 0 });
        const { reached, release } = holdSlices();
        const done = receive(1, many(1));
        await reached;
        const dispatched = controller.dispatch("k", [set("f0", 9)]);
        release();
        await done;
        calls[0].reject(new Error("boom"));
        await expect(dispatched).rejects.toThrow("boom");
        expect(docs.get("k")).toEqual({ values: { a: 0, ...values(1) } });
      });

      it("confirms a large edit of this client by its echo", async () => {
        const { send, calls } = createHeldSend();
        const { docs, controller, receive } = setup({ send });
        prime(docs, "k", { a: 0 });
        const dispatched = controller.dispatch("k", many(1));
        const { reached, release } = holdSlices();
        const done = receive(1, many(1), calls[0].dispatchKey);
        await reached;
        calls[0].resolve();
        await dispatched;
        release();
        await done;
        expect(docs.get("k")).toEqual({ values: { a: 0, ...values(1) } });
        expect(controller.hasPending("k")).toBe(false);
        expect(controller.hasUndo("k")).toBe(true);
      });

      it("makes an undo entry stale when the frame touches its part", async () => {
        const { docs, controller, receive } = setup();
        prime(docs, "k", { f0: 0 });
        recordSet(controller, "k", "f0", 3, 0);
        await receive(1, many(1));
        expect(controller.prepareUndo("k")).toBeNull();
      });

      it("keeps the doc deleted when it is deleted during the slices", async () => {
        const { docs, receive } = setup();
        prime(docs, "k", { a: 0 });
        const { reached, release } = holdSlices();
        const done = receive(1, many(1));
        await reached;
        docs.delete("k");
        release();
        await done;
        expect(docs.has("k")).toBe(false);
      });

      it("reduces again when an older read replaces the doc", async () => {
        const { docs, receive } = setup();
        prime(docs, "k", { a: 0 });
        const { reached, release } = holdSlices();
        const done = receive(3, many(1));
        await reached;
        docs.ingest([{ key: "k", values: { a: 7 } }], { seq: 2 });
        release();
        await done;
        expect(docs.get("k")).toEqual({ values: { a: 7, ...values(1) } });
      });

      it("skips the frame when a newer read replaces the doc", async () => {
        const { docs, receive } = setup();
        prime(docs, "k", { a: 0 });
        const { reached, release } = holdSlices();
        const done = receive(3, many(1));
        await reached;
        docs.ingest([{ key: "k", values: { a: 8 } }], { seq: 4 });
        release();
        await done;
        expect(docs.get("k")).toEqual({ key: "k", values: { a: 8 } });
      });

      it("fetches the doc when the stream reopens during the slices", async () => {
        const fetch = createFetch();
        const { docs, epochs, receive } = setup({ fetch });
        prime(docs, "k", { a: 0 });
        const { reached, release } = holdSlices();
        const done = receive(9, many(1));
        await reached;
        docs.streamOpened();
        epochs.notify(2);
        release();
        await done;
        await expect.poll(() => docs.get("k")).toEqual({ key: "k", values: { a: 7 } });
        // The Core can count from the start again.
        await receive(1, [set("a", 1)]);
        expect(docs.get("k")?.values).toEqual({ a: 1 });
      });

      it("reports an action that fails, and fetches the doc", async () => {
        const fetch = createFetch();
        const { docs, errors, receive } = setup({ fetch });
        prime(docs, "k", { a: 0 });
        await receive(1, [...many(1), { type: "invalid" }]);
        expect(errors.map((e) => statusOf(e).message)).toEqual([
          "Failed to apply a change from another session",
        ]);
        await expect.poll(() => docs.get("k")).toEqual({ key: "k", values: { a: 7 } });
      });

      it("applies two frames of one doc in order", async () => {
        const { docs, listener } = setup();
        prime(docs, "k", { a: 0 });
        await listener.onChange([
          { key: "k", dispatchKey: "r-1", seq: 1, actions: many(1) },
          { key: "k", dispatchKey: "r-2", seq: 2, actions: [set("f0", 5)] },
        ]);
        expect(docs.get("k")).toEqual({ values: { a: 0, ...values(1), f0: 5 } });
      });

      it("parses the actions one at a time", async () => {
        const { listener } = setup();
        const sample = { key: "k", dispatch_key: "r-1", seq: 1, actions: many(1) };
        const slicer = new scheduler.Slicer();
        const pause = vi.spyOn(slicer, "pause");
        expect(await listener.parseSliced?.(sample, slicer)).toEqual({
          key: "k",
          dispatchKey: "r-1",
          seq: 1,
          actions: many(1),
        });
        expect(pause).toHaveBeenCalledTimes(COUNT);
      });

      it("rejects a sample that is not a frame", async () => {
        const { listener } = setup();
        const slicer = new scheduler.Slicer();
        await expect(listener.parseSliced?.("k", slicer)).rejects.toThrow();
        await expect(
          listener.parseSliced?.({ key: "k", seq: 1, actions: 3 }, slicer),
        ).rejects.toThrow();
      });
    });
  });

  describe("defaults", () => {
    it("treats every action as undoable when isUndoable is omitted", () => {
      const { docs, controller } = setupStore();
      prime(docs, "k");
      controller.recordEntry("k", [{ type: "noop" }], [], ["a"]);
      expect(controller.hasUndo("k")).toBe(true);
    });

    it("uses 'default' as the kind when kindOf is omitted", () => {
      const { docs, controller } = setupStore({ coalesceWindow: TimeSpan.SECOND });
      prime(docs, "k", { a: 0 });
      // Two entries with different action types — both fall under the same
      // default kind and should coalesce when targets+window match.
      recordSet(controller, "k", "a", 1, 0);
      recordSet(controller, "k", "a", 2, 1);
      // Coalesced into one entry.
      controller.prepareUndo("k")?.commit();
      expect(controller.hasUndo("k")).toBe(false);
    });
  });
});
