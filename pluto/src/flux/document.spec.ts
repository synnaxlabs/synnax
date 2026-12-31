// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type actions,
  DisconnectedError,
  PathError,
  query,
  type rack,
  task,
} from "@synnaxlabs/client";
import {
  createTestClient,
  dispatchesTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { Status } from "@synnaxlabs/lyra/status";
import { array, deep, id, type patch, uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import {
  afterEach,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  type Mock,
  vi,
} from "vitest";
import * as z from "zod";

import { Flux } from "@/flux";
import {
  createAsyncSynnaxWrapper,
  createSynnaxWrapper,
  renderHookSuspended,
} from "@/testutil";

const alertZ = z.object({ key: z.string(), status: z.string() });

const schema = z.object({
  name: z.string(),
  config: z.object({
    routingKey: z.string().min(1, "Routing key is required"),
    alerts: alertZ.array(),
  }),
});

type Values = z.infer<typeof schema>;

const path = deep.path<Values>();
const config = deep.path<Values["config"]>();
const alert = deep.path<Values["config"]["alerts"][number]>();

const { useEnsure } = Flux.createRetrieve<{ key: task.Key }, task.Task>({
  name: "Task",
  retrieve: async ({ client, query: { key } }) => await client.tasks.retrieve(key),
  onChange: ({ client, query: { key } }, handler) =>
    client.tasks.watch(key).onChange(handler),
  getCached: ({ client, query: { key } }) => client.tasks.watch(key).getCached(),
});

const createForm = <S extends z.ZodType<Values>>(formSchema: S) =>
  Flux.createDocumentForm<task.Key, task.Task, S>({
    name: "Task",
    schema: formSchema,
    domain: (client) => client.tasks,
    useEnsure,
    toValues: ({ payload: { name, config } }) => ({ name, config }) as z.infer<S>,
  });

const useForm = createForm(schema);

const useEntryForm = createForm(
  z.object({
    name: z.string(),
    config: z.object({
      routingKey: z.string(),
      alerts: z.object({ key: z.string(), status: z.string().min(1) }).array(),
    }),
  }),
);

// Remote edits come from this client. The form reads through its own client.
const client = createTestClient();
const formClient = createTestClient();

// A routing key is the key of a secret, which must exist when a config names it.
const createRoutingKey = async (): Promise<string> =>
  (
    await client.secrets.create({
      name: `Routing key ${id.create()}`,
      source: "stored",
      value: "rk",
    })
  ).key;
const ROUTING_KEY = await createRoutingKey();
const OTHER_ROUTING_KEY = await createRoutingKey();

const TWO_ALERTS = [
  { key: "a", status: "st-a" },
  { key: "b", status: "st-b" },
];

// Keys that read as list indexes, in the reverse order.
const INDEX_KEYED = [
  { key: "1", status: "st-1" },
  { key: "0", status: "st-0" },
];

const fetchStored = async (key: task.Key): Promise<task.Task> =>
  await createTestClient().tasks.retrieve(key);

const countDispatches = (send: ReturnType<typeof spyOnSend>, key: task.Key): number =>
  dispatchesTo(send, "/task/dispatch", key).length;

const dispatchedActions = (
  send: ReturnType<typeof spyOnSend>,
  key: task.Key,
): unknown[] =>
  dispatchesTo(send, "/task/dispatch", key).map(
    (req) => (req as { actions: unknown[] }).actions,
  );

const setRoutingKey = (value: string) => ({
  type: "set",
  set: expect.objectContaining({ path: ["config", "routing_key"], value }),
});

describe("createDocumentForm", () => {
  let testRack: rack.Rack;
  let wrapper: FC<PropsWithChildren>;
  let log: Mock<(message: string) => void>;

  beforeAll(async () => {
    testRack = await client.racks.create({ name: "document-form" });
    // The Core refuses an alert config that names a status it does not hold.
    await client.statuses.set(
      ["st-a", "st-b", "st-c", "st-0", "st-1"].map((key) => ({
        key,
        name: key,
        variant: "info" as const,
        message: key,
      })),
    );
  });

  beforeEach(async () => {
    log = vi.fn();
    wrapper = await createAsyncSynnaxWrapper({ client: formClient, log });
    await waitForStreamLive(formClient.connection);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  const createTask = async ({
    routingKey = ROUTING_KEY,
    alerts = [{ key: "a", status: "st-a" }],
  }: Partial<Values["config"]> = {}): Promise<task.Task> =>
    await testRack.createTask({
      name: `document-${id.create()}`,
      type: "pagerduty_alert",
      config: { routingKey, alerts },
    });

  const renderForm = async (key: task.Key) =>
    await renderHookSuspended(
      ({ key }: { key: task.Key }) => useForm({ query: { key } }),
      { wrapper, initialProps: { key } },
    );

  const renderEntryForm = async (key: task.Key) =>
    await renderHookSuspended(
      ({ key }: { key: task.Key }) => useEntryForm({ query: { key } }),
      { wrapper, initialProps: { key } },
    );

  it("should show the cached document", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    expect(result.current.form.value()).toEqual({
      name: t.name,
      config: expect.objectContaining({
        routingKey: ROUTING_KEY,
        alerts: [expect.objectContaining({ key: "a", status: "st-a" })],
      }),
    });
  });

  it("should show an edit at once and send it to the Core", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    act(() => result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY));
    expect(result.current.form.get(path.config.routingKey).value).toBe(
      OTHER_ROUTING_KEY,
    );
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect((await fetchStored(t.key)).config).toMatchObject({
      routingKey: OTHER_ROUTING_KEY,
    });
  });

  it("should send the edits to one field as one dispatch", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    const send = spyOnSend(formClient);
    act(() => {
      result.current.form.set(path.config.routingKey, uuid.create());
      result.current.form.set(path.config.routingKey, uuid.create());
      result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY);
    });
    await waitFor(() => expect(countDispatches(send, t.key)).toBe(1));
    expect(dispatchedActions(send, t.key)).toEqual([
      [setRoutingKey(OTHER_ROUTING_KEY)],
    ]);
    await formClient.tasks.settled(t.key);
    expect((await fetchStored(t.key)).config).toMatchObject({
      routingKey: OTHER_ROUTING_KEY,
    });
  });

  it("should show a remote edit and keep the fields it does not reach", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    const alerts = result.current.form.get(path.config.alerts).value;
    await act(async () => {
      await client.tasks.dispatch(
        t.key,
        task.set({ path: ["config", "routingKey"], value: OTHER_ROUTING_KEY }),
      );
    });
    await waitFor(() =>
      expect(result.current.form.get(path.config.routingKey).value).toBe(
        OTHER_ROUTING_KEY,
      ),
    );
    expect(result.current.form.get(path.config.alerts).value).toBe(alerts);
  });

  it("should send nothing for a set to the value a field holds", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    const send = spyOnSend(formClient);
    act(() => result.current.form.set(path.config.routingKey, ROUTING_KEY));
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect(countDispatches(send, t.key)).toBe(0);
  });

  it("should send only the fields that a write of the whole form changes", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    const send = spyOnSend(formClient);
    const values = result.current.form.value();
    act(() =>
      result.current.form.set(path, {
        ...values,
        config: { ...values.config, routingKey: OTHER_ROUTING_KEY },
      }),
    );
    expect(result.current.form.get(path.config.routingKey).value).toBe(
      OTHER_ROUTING_KEY,
    );
    await act(async () => expect(await result.current.flush()).toBe(true));
    const [req] = dispatchesTo(send, "/task/dispatch", t.key);
    expect(req).toMatchObject({
      actions: [{ type: "set", set: { path: ["config", "routing_key"] } }],
    });
    expect((await fetchStored(t.key)).config).toMatchObject({
      routingKey: OTHER_ROUTING_KEY,
    });
  });

  it("should write a list entry by its key when a write of the whole form changes it", async () => {
    const t = await createTask({ alerts: INDEX_KEYED });
    const { result } = await renderForm(t.key);
    const send = spyOnSend(formClient);
    const values = result.current.form.value();
    const [one, zero] = values.config.alerts;
    const alerts = [zero, { ...one, status: "st-b" }];
    act(() =>
      result.current.form.set(path, {
        ...values,
        config: { ...values.config, alerts },
      }),
    );
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect(dispatchedActions(send, t.key).flat()).toEqual([
      expect.objectContaining({ type: "move" }),
      {
        type: "set",
        set: expect.objectContaining({
          path: ["config", "alerts", "1", "status"],
          value: "st-b",
        }),
      },
    ]);
    expect((await fetchStored(t.key)).config).toMatchObject({ alerts });
  });

  it("should send writes of the whole form to one field as one dispatch", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    const send = spyOnSend(formClient);
    const write = (routingKey: string) => {
      const values = result.current.form.value();
      const config = { ...values.config, routingKey };
      act(() => result.current.form.set(path, { ...values, config }));
    };
    write(uuid.create());
    write(uuid.create());
    write(OTHER_ROUTING_KEY);
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect(countDispatches(send, t.key)).toBe(1);
    expect((await fetchStored(t.key)).config).toMatchObject({
      routingKey: OTHER_ROUTING_KEY,
    });
  });

  it("should hold a write of the whole form that fails a field's schema", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    const values = result.current.form.value();
    const config = { ...values.config, routingKey: "" };
    act(() => result.current.form.set(path, { ...values, config }));
    await act(async () => expect(await result.current.flush()).toBe(false));
    expect((await fetchStored(t.key)).config).toMatchObject({
      routingKey: ROUTING_KEY,
    });
  });

  it("should send nothing for a write of the whole form that changes nothing", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    const send = spyOnSend(formClient);
    act(() => result.current.form.set(path, { ...result.current.form.value() }));
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect(countDispatches(send, t.key)).toBe(0);
  });

  it("should hold a value that fails its schema until the value passes", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    const send = spyOnSend(formClient);
    act(() => result.current.form.set(path.config.routingKey, ""));
    await act(async () => expect(await result.current.flush()).toBe(false));
    expect(countDispatches(send, t.key)).toBe(0);
    expect(result.current.form.get(path.config.routingKey).value).toBe("");
    expect((await fetchStored(t.key)).config).toMatchObject({
      routingKey: ROUTING_KEY,
    });
    act(() => result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY));
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect(dispatchedActions(send, t.key)).toEqual([
      [setRoutingKey(OTHER_ROUTING_KEY)],
    ]);
    expect((await fetchStored(t.key)).config).toMatchObject({
      routingKey: OTHER_ROUTING_KEY,
    });
  });

  it("should send a batch at once when a value fails its schema", async () => {
    const t = await createTask();
    const { result } = await renderEntryForm(t.key);
    const send = spyOnSend(formClient);
    act(() =>
      result.current.form.batch(() =>
        result.current.form.set(path.config.alerts.a.status, ""),
      ),
    );
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect(countDispatches(send, t.key)).toBe(1);
    expect((await fetchStored(t.key)).config).toMatchObject({
      alerts: [{ key: "a", status: "" }],
    });
  });

  it("should drop a held value when a batch replaces it", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    act(() => result.current.form.set(path.config.routingKey, ""));
    act(() =>
      result.current.form.batch(() =>
        result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY),
      ),
    );
    await act(async () => expect(await result.current.flush()).toBe(true));
    await waitFor(async () =>
      expect((await fetchStored(t.key)).config).toMatchObject({
        routingKey: OTHER_ROUTING_KEY,
      }),
    );
    await waitFor(() =>
      expect(result.current.form.get(path.config.routingKey).value).toBe(
        OTHER_ROUTING_KEY,
      ),
    );
  });

  it("should leave each held value out of the savable values", async () => {
    const t = await createTask();
    const { result } = await renderEntryForm(t.key);
    act(() => {
      result.current.form.set(path.config.alerts.a.status, "");
      result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY);
    });
    expect(result.current.form.get(path.config.alerts.a.status).value).toBe("");
    expect(result.current.savable().config).toMatchObject({
      routingKey: OTHER_ROUTING_KEY,
      alerts: [{ key: "a", status: "st-a" }],
    });
  });

  describe("linked fields", () => {
    const ratesSchema = z.object({
      name: z.string(),
      config: z.object({ sampleRate: z.number(), streamRate: z.number() }),
    });
    const rates = deep.path<z.infer<typeof ratesSchema>>();
    const useRatesForm = Flux.createDocumentForm<
      task.Key,
      task.Task,
      typeof ratesSchema
    >({
      name: "Task",
      schema: ratesSchema,
      linked: [
        {
          paths: ["config.sampleRate", "config.streamRate"],
          check: ({ value, issues }) =>
            task.validateReadConfigStreamRate({ value: value.config, issues }),
        },
      ],
      domain: (client) => client.tasks,
      useEnsure,
      toValues: ({ payload: { name, config } }) =>
        ({ name, config }) as z.infer<typeof ratesSchema>,
    });

    const renderRates = async () => {
      const t = await testRack.createTask({
        name: `rates-${id.create()}`,
        type: "opc_read",
        config: { sampleRate: 50, streamRate: 25 },
      });
      const { result } = await renderHookSuspended(
        () => useRatesForm({ query: { key: t.key } }),
        { wrapper },
      );
      return { key: t.key, result };
    };

    it("should hold values that break the rule, then send them together", async () => {
      const { key, result } = await renderRates();
      const send = spyOnSend(formClient);
      act(() => result.current.form.set(rates.config.sampleRate, 2));
      expect(result.current.savable().config.sampleRate).toBe(50);
      await act(async () => expect(await result.current.flush()).toBe(false));
      expect(countDispatches(send, key)).toBe(0);
      act(() => result.current.form.set(rates.config.streamRate, 1));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(countDispatches(send, key)).toBe(1);
      expect((await fetchStored(key)).config).toMatchObject({
        sampleRate: 2,
        streamRate: 1,
      });
    });

    it("should send an edit to another field while it holds the values", async () => {
      const { key, result } = await renderRates();
      act(() => {
        result.current.form.set(rates.config.sampleRate, 2);
        result.current.form.set(rates.name, "Renamed");
      });
      await act(async () => expect(await result.current.flush()).toBe(false));
      const stored = await fetchStored(key);
      expect(stored.name).toBe("Renamed");
      expect(stored.config).toMatchObject({ sampleRate: 50 });
    });
  });

  describe("a held value inside a list entry", () => {
    const renderHeldEntry = async () => {
      const t = await createTask({ alerts: TWO_ALERTS });
      const { result } = await renderEntryForm(t.key);
      act(() => result.current.form.set(path.config.alerts.a.status, ""));
      await act(async () => expect(await result.current.flush()).toBe(false));
      return { t, result };
    };

    it("should stop blocking a flush when the form removes the entry", async () => {
      const { t, result } = await renderHeldEntry();
      act(() => result.current.form.remove(path.config.alerts.a));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect((await fetchStored(t.key)).config).toMatchObject({
        alerts: [{ key: "b", status: "st-b" }],
      });
    });

    it("should edit an entry with a dot in its key", async () => {
      const t = await createTask({
        alerts: [
          { key: "ns=2;s=a.b", status: "st-a" },
          { key: "ns=2;s=a", status: "st-b" },
        ],
      });
      const { result } = await renderEntryForm(t.key);
      act(() =>
        result.current.form.set(path.config.alerts["ns=2;s=a.b"].status, "st-c"),
      );
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect((await fetchStored(t.key)).config).toMatchObject({
        alerts: [
          { key: "ns=2;s=a.b", status: "st-c" },
          { key: "ns=2;s=a", status: "st-b" },
        ],
      });
    });

    it("should remove the entry with a key that reads as an index", async () => {
      const t = await createTask({ alerts: INDEX_KEYED });
      const { result } = await renderEntryForm(t.key);
      act(() => {
        Form.fieldListUtils(result.current.form, path.config.alerts).remove("1");
      });
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect((await fetchStored(t.key)).config).toMatchObject({
        alerts: [{ key: "0", status: "st-0" }],
      });
    });

    it("should keep the other entry when it removes two that repeat a key", async () => {
      const own = { key: "own", status: "st-c" };
      const t = await createTask({
        alerts: [{ key: "a", status: "st-a" }, own, { key: "a", status: "st-b" }],
      });
      const { result } = await renderEntryForm(t.key);
      act(() => {
        Form.fieldListUtils(result.current.form, path.config.alerts).remove("a");
      });
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect((await fetchStored(t.key)).config).toMatchObject({ alerts: [own] });
    });

    describe("an entry with a key that reads as another index", () => {
      const renderIndexKeyForm = async () => {
        const t = await createTask({ alerts: INDEX_KEYED });
        const { result } = await renderEntryForm(t.key);
        act(() => result.current.form.set(path.config.alerts[0].status, ""));
        return { t, result };
      };

      it("should hold a value that fails its schema", async () => {
        const { t, result } = await renderIndexKeyForm();
        await act(async () => expect(await result.current.flush()).toBe(false));
        expect(result.current.form.get(path.config.alerts[0].status).value).toBe("");
        expect((await fetchStored(t.key)).config).toMatchObject({
          alerts: INDEX_KEYED,
        });
      });

      it("should leave the held value out of the savable values", async () => {
        const { result } = await renderIndexKeyForm();
        expect(result.current.savable().config).toMatchObject({
          alerts: INDEX_KEYED,
        });
      });
    });

    it("should stop blocking a flush when another client removes the entry", async () => {
      const { t, result } = await renderHeldEntry();
      await act(async () => {
        await client.tasks.dispatch(
          t.key,
          task.remove({ path: ["config", "alerts"], key: "a" }),
        );
      });
      await waitFor(() =>
        expect(result.current.form.value().config.alerts).toHaveLength(1),
      );
      await act(async () => expect(await result.current.flush()).toBe(true));
    });

    it("should keep blocking a flush when another client edits another entry", async () => {
      const { t, result } = await renderHeldEntry();
      await act(async () => {
        await client.tasks.dispatch(
          t.key,
          task.set({ path: ["config", "alerts", "b", "status"], value: "st-c" }),
        );
      });
      await waitFor(() =>
        expect(result.current.form.get(path.config.alerts.b.status).value).toBe("st-c"),
      );
      await act(async () => expect(await result.current.flush()).toBe(false));
      expect(result.current.form.get(path.config.alerts.a.status).value).toBe("");
    });
  });

  it("should insert, move, and remove list entries by key", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    act(() => {
      const { form } = result.current;
      form.insert(path.config.alerts, { key: "b", status: "st-b" }, "a");
      form.insert(path.config.alerts, { key: "c", status: "st-c" });
      form.move(path.config.alerts, "a", "b");
      form.remove(path.config.alerts.c);
    });
    const keys = (alerts: { key: string }[]): string[] => alerts.map(({ key }) => key);
    expect(keys(result.current.form.value().config.alerts)).toEqual(["b", "a"]);
    await act(async () => expect(await result.current.flush()).toBe(true));
    const stored = (await fetchStored(t.key)).config as Values["config"];
    expect(keys(stored.alerts)).toEqual(["b", "a"]);
  });

  it("should send nothing for edits through an entry that another client removed", async () => {
    const t = await createTask({ alerts: TWO_ALERTS });
    const { result } = await renderForm(t.key);
    await act(async () => {
      await client.tasks.dispatch(
        t.key,
        task.remove({ path: ["config", "alerts"], key: "a" }),
      );
    });
    await waitFor(() =>
      expect(result.current.form.value().config.alerts).toHaveLength(1),
    );
    const send = spyOnSend(formClient);
    act(() => {
      result.current.form.set(path.config.alerts.a.status, "st-c");
      result.current.form.remove(path.config.alerts.a);
    });
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect(countDispatches(send, t.key)).toBe(0);
    expect((await fetchStored(t.key)).config).toMatchObject({
      alerts: [{ key: "b", status: "st-b" }],
    });
  });

  // Task channels are often a union of channel types.
  const alertUnionZ = z.discriminatedUnion("status", [
    alertZ.extend({ status: z.literal("st-a") }),
    alertZ.extend({ status: z.literal("st-b") }),
  ]);

  it.each([
    ["objects", alertZ],
    ["a union", alertUnionZ],
  ])(
    "should send nothing for edits through an entry after another client empties a list of %s",
    async (_, entryZ) => {
      const useEmptiedForm = createForm(
        schema.extend({
          config: schema.shape.config.extend({ alerts: entryZ.array() }),
        }),
      );
      const t = await createTask();
      const { result } = await renderHookSuspended(
        () => useEmptiedForm({ query: { key: t.key } }),
        { wrapper },
      );
      await act(async () => {
        await client.tasks.dispatch(
          t.key,
          task.remove({ path: ["config", "alerts"], key: "a" }),
        );
      });
      await waitFor(() =>
        expect(result.current.form.value().config.alerts).toEqual([]),
      );
      const send = spyOnSend(formClient);
      act(() => {
        result.current.form.set(path.config.alerts.a.status, "st-b");
        result.current.form.set(path.config.alerts[0].status, "st-b");
        result.current.form.remove(path.config.alerts.a);
      });
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(countDispatches(send, t.key)).toBe(0);
      expect((await fetchStored(t.key)).config).toMatchObject({ alerts: [] });
    },
  );

  describe("a union", () => {
    // A Modbus write channel is a union on its type.
    const unionSchema = z.object({
      name: z.string(),
      config: z.object({
        channels: z
          .discriminatedUnion("type", [
            z.object({ type: z.literal("coil"), key: z.string(), address: z.number() }),
            z.object({
              type: z.literal("holding_register"),
              key: z.string(),
              address: z.number(),
            }),
          ])
          .array(),
      }),
    });
    type UnionValues = z.infer<typeof unionSchema>;
    const unionPath = deep.path<UnionValues>();
    const useUnionForm = Flux.createDocumentForm<
      task.Key,
      task.Task,
      typeof unionSchema
    >({
      name: "Task",
      schema: unionSchema,
      domain: (client) => client.tasks,
      useEnsure,
      toValues: ({ payload: { name, config } }) => ({ name, config }) as UnionValues,
    });

    const renderUnionForm = async () => {
      const t = await testRack.createTask({
        name: `document-${id.create()}`,
        type: "modbus_write",
        config: { channels: [{ type: "coil", key: "a", address: 1 }] },
      });
      const { result } = await renderHookSuspended(
        () => useUnionForm({ query: { key: t.key } }),
        { wrapper },
      );
      return { t, result };
    };

    it("should guard a write inside a union on the value that picks its option", async () => {
      const { t, result } = await renderUnionForm();
      const send = spyOnSend(formClient);
      act(() => result.current.form.set(unionPath.config.channels.a.address, 2));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(dispatchedActions(send, t.key)).toMatchObject([
        [
          {
            type: "set",
            set: {
              path: ["config", "channels", "a", "address"],
              guards: [{ path: ["config", "channels", "a", "type"], value: "coil" }],
            },
          },
        ],
      ]);
      expect((await fetchStored(t.key)).config).toMatchObject({
        channels: [{ key: "a", address: 2 }],
      });
    });

    it("should send a value that picks another member", async () => {
      const { t, result } = await renderUnionForm();
      const send = spyOnSend(formClient);
      act(() =>
        result.current.form.set(unionPath.config.channels.a.type, "holding_register"),
      );
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(dispatchedActions(send, t.key)).toMatchObject([
        [
          {
            type: "set",
            set: {
              path: ["config", "channels", "a", "type"],
              value: "holding_register",
              guards: [{ path: ["config", "channels", "a", "type"], value: "coil" }],
            },
          },
        ],
      ]);
      expect((await fetchStored(t.key)).config).toMatchObject({
        channels: [{ key: "a", type: "holding_register", address: 1 }],
      });
    });

    it("should hold a value that picks no member", async () => {
      const { t, result } = await renderUnionForm();
      const send = spyOnSend(formClient);
      act(() =>
        result.current.form.set<string>(unionPath.config.channels.a.type, "bogus"),
      );
      await act(async () => expect(await result.current.flush()).toBe(false));
      expect(countDispatches(send, t.key)).toBe(0);
      expect((await fetchStored(t.key)).config).toMatchObject({
        channels: [{ key: "a", type: "coil" }],
      });
    });
  });

  it("should send a batch as one dispatch", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    const send = spyOnSend(formClient);
    act(() =>
      result.current.form.batch(() => {
        result.current.form.set(path.name, "renamed");
        result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY);
      }),
    );
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect(countDispatches(send, t.key)).toBe(1);
    const edited = await fetchStored(t.key);
    expect(edited.name).toBe("renamed");
    expect(edited.config).toMatchObject({ routingKey: OTHER_ROUTING_KEY });
  });

  const NEXT_STEP = "Fix it, then make the change again. The change was undone.";

  const renderWithToasts = async (key: task.Key, beforeSend?: () => Promise<unknown>) =>
    await renderHookSuspended(
      () => {
        const { statuses, silence } = Status.useNotifications();
        return {
          ...useForm({ query: { key }, beforeSend }),
          failures: statuses.filter(
            ({ message }) => message === "Failed to save change",
          ),
          silence,
        };
      },
      { wrapper },
    );

  it("should report an edit that the Core refuses and drop it", async () => {
    const t = await createTask();
    const { result } = await renderWithToasts(t.key);
    act(() => result.current.form.set(path.name, ""));
    await act(async () => expect(await result.current.flush()).toBe(false));
    await waitFor(() =>
      expect(result.current.failures).toEqual([
        expect.objectContaining({
          variant: "error",
          name: t.name,
          description: `Required. ${NEXT_STEP} Name: required`,
        }),
      ]),
    );
    expect(result.current.form.get(path.name).value).toBe(t.name);
    expect(log).toHaveBeenCalledWith(
      expect.stringContaining(`ERROR [${t.name}]: Failed to save change`),
    );
  });

  it("should report a refused send after the user closes the last report", async () => {
    const t = await createTask();
    const { result } = await renderWithToasts(t.key);
    const refuse = async (): Promise<void> => {
      await act(async () => result.current.form.set(path.name, ""));
      await act(async () => expect(await result.current.flush()).toBe(false));
      await waitFor(() => expect(result.current.failures).toHaveLength(1));
    };
    await refuse();
    await act(async () => result.current.silence(result.current.failures[0].key));
    await waitFor(() => expect(result.current.failures).toHaveLength(0));
    await refuse();
  });

  it("should report a refused send that was in flight when it flushes", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    act(() => result.current.form.batch(() => result.current.form.set(path.name, "")));
    await act(async () => expect(await result.current.flush()).toBe(false));
    expect((await fetchStored(t.key)).name).toBe(t.name);
  });

  it("should not fail a flush for an edit made while it waits", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    act(() => result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY));
    let flushed = Promise.resolve(false);
    act(() => {
      flushed = result.current.flush();
      result.current.form.set(path.name, "renamed");
    });
    await act(async () => expect(await flushed).toBe(true));
  });

  describe("settled", () => {
    it("should resolve while another form holds an edit that fails its schema", async () => {
      const t = await createTask();
      const { result: holding } = await renderForm(t.key);
      const { result } = await renderForm(t.key);
      act(() => holding.current.form.set(path.config.routingKey, ""));
      act(() => result.current.form.set(path.name, "settled"));
      await act(async () => expect(await result.current.flush()).toBe(true));
      await act(async () => await result.current.settled());
      expect(holding.current.form.get(path.config.routingKey).value).toBe("");
      expect(await fetchStored(t.key)).toMatchObject({
        name: "settled",
        config: { routingKey: ROUTING_KEY },
      });
    });
  });

  describe("beforeSend", () => {
    const renderGated = async (key: task.Key, beforeSend: () => Promise<unknown>) =>
      await renderHookSuspended(() => useForm({ query: { key }, beforeSend }), {
        wrapper,
      });

    it("should send an edit once beforeSend settles", async () => {
      const t = await createTask();
      const gate = Promise.withResolvers<void>();
      const { result } = await renderGated(t.key, async () => await gate.promise);
      const send = spyOnSend(formClient);
      let flushed = Promise.resolve(false);
      act(() => {
        result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY);
        flushed = result.current.flush();
      });
      await act(async () => {});
      expect(countDispatches(send, t.key)).toBe(0);
      gate.resolve();
      await act(async () => expect(await flushed).toBe(true));
      expect(dispatchedActions(send, t.key)).toEqual([
        [setRoutingKey(OTHER_ROUTING_KEY)],
      ]);
    });

    it("should send edits in order when each send waits", async () => {
      const t = await createTask();
      const gates = [Promise.withResolvers<void>(), Promise.withResolvers<void>()];
      let calls = 0;
      const { result } = await renderGated(t.key, async () => {
        await gates[calls++].promise;
      });
      const send = spyOnSend(formClient);
      act(() => {
        result.current.form.batch(() => result.current.form.set(path.name, "first"));
        result.current.form.batch(() => result.current.form.set(path.name, "second"));
      });
      gates[1].resolve();
      gates[0].resolve();
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(countDispatches(send, t.key)).toBe(2);
      expect((await fetchStored(t.key)).name).toBe("second");
    });

    it("should keep the case of a name at the start of a refusal", async () => {
      const t = await createTask();
      const { result } = await renderWithToasts(t.key, async () => {
        throw new PathError(["config"], new Error("ctr0 is in V"));
      });
      act(() =>
        result.current.form.batch(() => result.current.form.set(path.name, "x")),
      );
      await act(async () => expect(await result.current.flush()).toBe(false));
      await waitFor(() =>
        expect(result.current.failures[0]?.description).toMatch(
          /^ctr0 is in V\. Fix it/,
        ),
      );
    });

    it("should drop an edit when beforeSend rejects", async () => {
      const t = await createTask();
      const { result } = await renderWithToasts(t.key, async () => {
        throw new Error("not ready");
      });
      act(() =>
        result.current.form.batch(() => result.current.form.set(path.name, "x")),
      );
      await act(async () => expect(await result.current.flush()).toBe(false));
      expect(result.current.form.get(path.name).value).toBe(t.name);
      expect((await fetchStored(t.key)).name).toBe(t.name);
      await waitFor(() =>
        expect(result.current.failures).toEqual([
          expect.objectContaining({
            name: t.name,
            description: "The change was undone. Not ready",
          }),
        ]),
      );
    });
  });

  it("should flush a batch that changes nothing", async () => {
    const t = await createTask();
    const { result } = await renderForm(t.key);
    act(() =>
      result.current.form.batch(() =>
        result.current.form.set(path.config.routingKey, ROUTING_KEY),
      ),
    );
    await act(async () => expect(await result.current.flush()).toBe(true));
  });

  it("should send the valid edits it holds when it unmounts", async () => {
    const t = await createTask();
    const { result, unmount } = await renderForm(t.key);
    act(() => result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY));
    unmount();
    await waitFor(async () =>
      expect((await fetchStored(t.key)).config).toMatchObject({
        routingKey: OTHER_ROUTING_KEY,
      }),
    );
  });

  it("should drop an edit that fails its schema when it unmounts", async () => {
    const t = await createTask();
    const { result, unmount } = await renderForm(t.key);
    act(() => result.current.form.set(path.config.routingKey, ""));
    unmount();
    await formClient.tasks.settled(t.key);
    const cached = formClient.tasks.watch(t.key).getCached() as task.Task;
    expect(cached.config).toMatchObject({ routingKey: ROUTING_KEY });
    expect((await fetchStored(t.key)).config).toMatchObject({
      routingKey: ROUTING_KEY,
    });
  });

  it("should edit the new document when the key changes", async () => {
    const first = await createTask();
    const secondKey = await createRoutingKey();
    const editedKey = await createRoutingKey();
    const second = await createTask({ routingKey: secondKey });
    await formClient.tasks.retrieve(second.key);
    const { result, rerender } = await renderForm(first.key);
    rerender({ key: second.key });
    expect(result.current.form.value().config.routingKey).toBe(secondKey);
    act(() => result.current.form.set(path.config.routingKey, editedKey));
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect((await fetchStored(second.key)).config).toMatchObject({
      routingKey: editedKey,
    });
    expect((await fetchStored(first.key)).config).toMatchObject({
      routingKey: ROUTING_KEY,
    });
  });

  it("should keep its values and take no edits after a remote delete", async () => {
    // The form stays mounted after the delete, as it does until it renders again.
    const useMountedForm = Flux.createDocumentForm<task.Key, task.Task, typeof schema>({
      name: "Task",
      schema,
      domain: (client) => client.tasks,
      useEnsure: () => {},
      toValues: ({ payload: { name, config } }) => ({ name, config }) as Values,
    });
    const t = await createTask();
    await formClient.tasks.retrieve(t.key);
    const { result } = await renderHookSuspended(
      () => useMountedForm({ query: { key: t.key } }),
      { wrapper },
    );
    const values = result.current.form.value();
    await act(async () => await client.tasks.delete(t.key));
    await waitFor(() =>
      expect(query.isLive(formClient.tasks.watch(t.key).getCached())).toBe(false),
    );
    const send = spyOnSend(formClient);
    act(() => {
      result.current.form.set(path.name, "renamed");
      result.current.form.batch(() =>
        result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY),
      );
    });
    await act(async () => expect(await result.current.flush()).toBe(true));
    expect(countDispatches(send, t.key)).toBe(0);
    expect(result.current.form.value()).toEqual(values);
  });

  it("should throw when no client is connected", () => {
    const useDisconnectedForm = Flux.createDocumentForm<
      task.Key,
      task.Task,
      typeof schema
    >({
      name: "Task",
      schema,
      domain: (client) => client.tasks,
      useEnsure: () => {},
      toValues: ({ payload: { name, config } }) => ({ name, config }) as Values,
    });
    expect(() =>
      renderHook(() => useDisconnectedForm({ query: { key: id.create() } }), {
        wrapper: createSynnaxWrapper({ client: null }),
      }),
    ).toThrow(new DisconnectedError("Cannot edit Task: no Core connected"));
  });

  describe("pathOf", () => {
    const configSchema = schema.shape.config;
    const useConfigForm = Flux.createDocumentForm<
      task.Key,
      task.Task,
      typeof configSchema
    >({
      name: "Task",
      schema: configSchema,
      domain: (client) => client.tasks,
      useEnsure,
      toValues: ({ payload: { config } }) => config as Values["config"],
      pathOf: () => ["config"],
    });

    const renderConfigForm = async (key: task.Key) =>
      await renderHookSuspended(() => useConfigForm({ query: { key } }), { wrapper });

    it("should show the part of the document at the path", async () => {
      const t = await createTask();
      const { result } = await renderConfigForm(t.key);
      expect(result.current.form.value()).toMatchObject({ routingKey: ROUTING_KEY });
    });

    it("should send an edit to a field below the path", async () => {
      const t = await createTask();
      const { result } = await renderConfigForm(t.key);
      const send = spyOnSend(formClient);
      act(() => result.current.form.set(config.routingKey, OTHER_ROUTING_KEY));
      await act(async () => expect(await result.current.flush()).toBe(true));
      const [req] = dispatchesTo(send, "/task/dispatch", t.key);
      expect(req).toMatchObject({
        actions: [{ type: "set", set: { path: ["config", "routing_key"] } }],
      });
      expect((await fetchStored(t.key)).config).toMatchObject({
        routingKey: OTHER_ROUTING_KEY,
      });
    });

    it("should keep its values and take no edits after a remote removal", async () => {
      const useAlertForm = Flux.createDocumentForm<task.Key, task.Task, typeof alertZ>({
        name: "Task",
        schema: alertZ,
        domain: (client) => client.tasks,
        useEnsure,
        toValues: ({ payload: { config } }) =>
          (config as Values["config"]).alerts.find(({ key }) => key === "a"),
        pathOf: () => ["config", "alerts", "a"],
      });
      const t = await createTask();
      const { result } = await renderHookSuspended(
        () => useAlertForm({ query: { key: t.key } }),
        { wrapper },
      );
      await act(async () => {
        await client.tasks.dispatch(
          t.key,
          task.remove({ path: ["config", "alerts"], key: "a" }),
        );
      });
      await waitFor(() => {
        const cached = formClient.tasks.watch(t.key).getCached() as task.Task;
        expect((cached.config as Values["config"]).alerts).toEqual([]);
      });
      expect(result.current.form.value()).toMatchObject({ key: "a", status: "st-a" });
      const send = spyOnSend(formClient);
      act(() => result.current.form.set(alert.status, "st-b"));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(countDispatches(send, t.key)).toBe(0);
      expect((await fetchStored(t.key)).config).toMatchObject({ alerts: [] });
    });

    it("should insert a list entry below the path", async () => {
      const t = await createTask();
      const { result } = await renderConfigForm(t.key);
      act(() =>
        result.current.form.insert(config.alerts, { key: "b", status: "st-b" }, "a"),
      );
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect((await fetchStored(t.key)).config).toMatchObject({
        alerts: [
          { key: "a", status: "st-a" },
          { key: "b", status: "st-b" },
        ],
      });
    });
  });

  describe("preprocess", () => {
    const RENAMED = "renamed by preprocess";
    const rename: patch.Action = {
      type: "set",
      set: { path: ["name"], value: RENAMED, guards: [] },
    };
    const preprocess = vi.fn<actions.Preprocess<task.Task, patch.Action>>(
      (_, added) => [...added, rename],
    );
    const usePreprocessedForm = Flux.createDocumentForm<
      task.Key,
      task.Task,
      typeof schema
    >({
      name: "Task",
      schema,
      domain: (client) => client.tasks,
      useEnsure,
      toValues: ({ payload: { name, config } }) => ({ name, config }) as Values,
      preprocess,
    });

    /** spyOnAdds records the actions of each add to each transaction of the form. */
    const spyOnAdds = (): unknown[][][] => {
      const transactions: unknown[][][] = [];
      const begin = formClient.tasks.beginTransaction.bind(formClient.tasks);
      vi.spyOn(formClient.tasks, "beginTransaction").mockImplementation((key) => {
        const tx = begin(key);
        const adds: unknown[][] = [];
        transactions.push(adds);
        return {
          ...tx,
          add: (added) => {
            adds.push(array.toArray(added));
            tx.add(added);
          },
        };
      });
      return transactions;
    };

    beforeEach(() => {
      preprocess.mockClear();
    });

    it("should run once on each add, and add its actions to the same transaction", async () => {
      const t = await createTask();
      const { result } = await renderHookSuspended(
        () => usePreprocessedForm({ query: { key: t.key } }),
        { wrapper },
      );
      const transactions = spyOnAdds();
      const send = spyOnSend(formClient);
      act(() => result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(preprocess).toHaveBeenCalledTimes(1);
      expect(preprocess).toHaveBeenCalledWith(
        expect.objectContaining({ payload: expect.objectContaining({ name: t.name }) }),
        [
          expect.objectContaining({
            set: expect.objectContaining({ path: ["config", "routingKey"] }),
          }),
        ],
      );
      // One transaction holds the edit and what the preprocess adds, so they send as
      // one dispatch and undo as one step.
      expect(transactions).toEqual([
        [
          [
            expect.objectContaining({
              set: expect.objectContaining({ path: ["config", "routingKey"] }),
            }),
            rename,
          ],
        ],
      ]);
      expect(dispatchedActions(send, t.key)).toEqual([
        [
          setRoutingKey(OTHER_ROUTING_KEY),
          { type: "set", set: expect.objectContaining({ path: ["name"] }) },
        ],
      ]);
      expect(await fetchStored(t.key)).toMatchObject({
        name: RENAMED,
        config: { routingKey: OTHER_ROUTING_KEY },
      });
    });

    it("should add only the form's actions when the form has no preprocess", async () => {
      const t = await createTask();
      const { result } = await renderForm(t.key);
      const transactions = spyOnAdds();
      const send = spyOnSend(formClient);
      act(() => result.current.form.set(path.config.routingKey, OTHER_ROUTING_KEY));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(transactions).toEqual([
        [
          [
            expect.objectContaining({
              set: expect.objectContaining({ path: ["config", "routingKey"] }),
            }),
          ],
        ],
      ]);
      expect(dispatchedActions(send, t.key)).toEqual([
        [setRoutingKey(OTHER_ROUTING_KEY)],
      ]);
      expect(preprocess).not.toHaveBeenCalled();
    });
  });
});
