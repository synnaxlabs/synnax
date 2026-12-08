// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type device, icd, mqtt, type rack, type Synnax } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
  holdRequests,
  rejectRequests,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { DataType, id, type payload, TimeStamp, uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterAll, beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";

import { MQTT } from "@/feature/mqtt";
import {
  createBroker,
  openAddData,
  openScanner,
  type Scanner,
  type ScannerReply,
} from "@/feature/mqtt/testutil";
import { ICD } from "@/platform/icd";
import {
  createFirstKey,
  createICDClient,
  createICDReaderClient,
  focusedIn,
  holdBatches,
  pickMessage,
  pickMessageFormat,
  pickNewMessage,
  removeField,
  retrieveNames,
  retrieveStoredStates,
  retype,
  searchMessageFormats,
  selectedIn,
} from "@/platform/icd/testutil";
import {
  clickDeploy,
  clickFailedDeploy,
  deployAndAwaitTask,
  expectRedeployTooltip,
  findDetailsButton,
  findDetailsPane,
  findListButton,
  preloadForms,
  renderTaskFormTab,
  reportTaskRunning,
  reportTaskStopped,
  START_FAILURE,
} from "@/platform/task/testutil";
import { createKeyEndingIn, findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

/** The reply of the Core when it cannot reach the broker. */
const UNREACHABLE = {
  variant: "error",
  message: "Failed to reach broker",
  description:
    "Could not reach dev1:1883: dial tcp 127.0.0.1:1883: connect: connection " +
    "refused. Check the host and the port, and that the network of the Core can " +
    "reach the broker.",
} as const satisfies ScannerReply;

preloadForms(MQTT.Task.FORMS);

const TOPIC = "plant/oven";

/** The number of ICDs that the message format field reads per page. */
const PAGE_SIZE = 50;

const createField = (name: string, kind: payload.Kind): icd.JSONField =>
  icd.jsonFieldZ.parse({ name, pointer: `/${name}`, type: kind });

const createTimeField = (
  name = "time",
  timeFormat: payload.TimeFormat = "unix_ms",
): icd.JSONField =>
  icd.jsonFieldZ.parse({ name, pointer: `/${name}`, type: "timestamp", timeFormat });

const createTagEntry = (
  tag: string,
  overrides: Partial<MQTT.Task.SparkplugReadEntry> = {},
): MQTT.Task.SparkplugReadEntry =>
  mqtt.sparkplugReadEntryZ.parse({
    type: "sparkplug",
    key: uuid.create(),
    group: "plant",
    edgeNode: "line1",
    tag,
    ...overrides,
  });

interface EntryParams {
  /** The fields of the topic's message format. */
  fields: icd.JSONField[];
  topic?: string;
  index?: string;
  /** The channel of each field the task reads, by field key. All fields by default. */
  bound?: Record<string, number>;
  /** The key of the ICD that holds the message. Random by default. */
  icdKey?: icd.Key;
  match?: icd.JSONMatch;
}

interface RenderParams extends Partial<Omit<EntryParams, "topic">> {
  properties?: Partial<MQTT.Device.Properties>;
  /** The entries the task reads after the one that the fields make. */
  entries?: MQTT.Task.ReadEntry[];
  /**
   * Runs after the task is saved, before the form opens. The Core saves no task that an
   * ICD edit here would make invalid.
   */
  beforeRender?: (dev: device.Device) => Promise<unknown>;
  /** The client that renders the form, when not the one that saves the task. */
  as?: Synnax;
}

/** Creates an ICD that holds one message, and an entry that reads it. */
const createEntry = async ({
  fields,
  topic = TOPIC,
  index,
  bound = Object.fromEntries(fields.map(({ key }) => [key, 0])),
  icdKey,
  match,
}: EntryParams): Promise<MQTT.Task.PlainReadEntry> => {
  const message: icd.Message = {
    key: uuid.create(),
    name: topic,
    payload: { format: "json", match, fields },
  };
  const format = await client.icds.create({
    key: icdKey,
    name: uniqueName("format"),
    messages: [message],
  });
  const bindings = Object.entries(bound).map(([field, channel]) => ({
    field,
    channel,
  }));
  return mqtt.plainReadEntryZ.parse({
    type: "plain",
    icd: format.key,
    topic,
    messages: [{ message: message.key, index, bindings }],
  });
};

// The form body renders against a configured broker only.
const renderRead = async ({
  fields,
  index,
  bound,
  properties,
  entries = [],
  beforeRender,
  as,
}: RenderParams = {}) => {
  const dev = await createBroker(client, { properties });
  const first = fields == null ? [] : [await createEntry({ fields, index, bound })];
  const config = MQTT.Task.READ_SCHEMAS.config.parse({
    device: dev.key,
    entries: [...first, ...entries],
  });
  const draft = await client.tasks.create(
    { name: "MQTT read task", type: MQTT.Task.READ_TYPE, config },
    MQTT.Task.READ_SCHEMAS,
  );
  await beforeRender?.(dev);
  const statuses: Status.NotificationSpec[] = [];
  const result = await renderTaskFormTab(MQTT.Task.FORMS[MQTT.Task.READ_TYPE], {
    client,
    as,
    taskKey: draft.key,
    onStatuses: (next) => {
      statuses.length = 0;
      statuses.push(...next);
    },
  });
  return { ...result, dev, draft, statuses };
};

const retrieveEntries = async (key: string) =>
  (await client.tasks.retrieve({ key, schemas: MQTT.Task.READ_SCHEMAS })).config
    .entries;

const plainOf = (entry?: MQTT.Task.ReadEntry): MQTT.Task.PlainReadEntry => {
  if (entry?.type !== "plain") throw new Error("expected a plain entry");
  return entry;
};

const sparkplugOf = (entry?: MQTT.Task.ReadEntry): MQTT.Task.SparkplugReadEntry => {
  if (entry?.type !== "sparkplug") throw new Error("expected a Sparkplug B entry");
  return entry;
};

/** @returns the bindings of the first message of the first entry. */
const retrieveBindings = async (key: string) =>
  plainOf((await retrieveEntries(key))[0]).messages[0].bindings;

const deploy = async (container: HTMLElement, key: string) =>
  await deployAndAwaitTask(client, container, key, MQTT.Task.READ_SCHEMAS);

/** Removes the message of the entry from its ICD. */
const removeMessage = async ({ icd: key, messages }: MQTT.Task.PlainReadEntry) =>
  await client.icds.dispatch(
    key,
    icd.remove({ path: ["messages"], key: messages[0].message }),
  );

/** @returns the ICD and key of the first message that the entry reads. */
const messageOf = ({ icd: key, messages }: MQTT.Task.PlainReadEntry) => ({
  icd: key,
  message: messages[0].message,
});

/** @returns the fields of the first message of an ICD. */
const jsonFieldsOf = ({ messages: [first] }: icd.ICD): icd.JSONField[] =>
  first.payload.format === "json" ? first.payload.fields : [];

/** A field to pick in Add data: a number, or a string with labels. */
type PickedField = string | { name: string; labels: string[] };

/** Picks fields of one scanned document of topic in Add data, and adds them. */
const addFields = async (rackKey: rack.Key, topic: string, ...picks: PickedField[]) => {
  const scanner = await openScanner(client, rackKey);
  const dialog = await openAddData();
  const fields = picks.map((pick) => {
    const { name, labels } =
      typeof pick === "string" ? { name: pick, labels: [] } : pick;
    const labeled = labels.length > 0;
    return {
      pointer: `/${name}`,
      type: labeled ? "string" : "number",
      kind: labeled ? "string" : "float",
      sample: labeled ? `"${labels[0]}"` : "1",
      enumLabels: labels,
      optional: false,
    };
  });
  const members = fields.map(
    ({ pointer, sample }) => `"${pointer.slice(1)}": ${sample}`,
  );
  const scanned = {
    topic,
    payload: `{${members.join(", ")}}`,
    shapes: [{ fields, count: 1 }],
    retained: true,
  };
  await scanner.answer({ data: { topics: [scanned], truncated: false } });
  for (const { pointer } of fields)
    fireEvent.click(
      await dialog.findByRole("checkbox", { name: `Record ${pointer.slice(1)}` }),
    );
  const count = fields.length === 1 ? "1 field" : `${fields.length} fields`;
  fireEvent.click(dialog.getByRole("button", { name: `Add ${count}` }));
};

/** Moves a field of the entry's message to the pointer /name, in the ICD. */
const repoint = async (
  { icd: key, messages }: MQTT.Task.PlainReadEntry,
  field: icd.JSONField,
  name: string,
) => {
  const path = ["messages", messages[0].message, "payload", "fields"];
  await client.icds.dispatch(key, [
    icd.remove({ path, key: field.key }),
    icd.insert({ path, value: { ...field, name, pointer: `/${name}` } }),
  ]);
};

// The details of a field show once its item in the tree is selected.
const selectField = async (name: string) =>
  fireEvent.click(
    await screen.findByRole("treeitem", { name: new RegExp(`^${name}`) }),
  );

/** Renders a topic whose message, once the task exists, has the payload. */
const renderPayload = async (
  value: icd.Message["payload"],
  beforeRender?: RenderParams["beforeRender"],
) => {
  const entry = await createEntry({
    fields: [createField("temperature", "float")],
    bound: {},
  });
  const { icd: key, message } = messageOf(entry);
  await renderRead({
    entries: [entry],
    beforeRender: async (dev) => {
      await client.icds.dispatch(
        key,
        icd.set({ path: ["messages", message, "payload"], value }),
      );
      await beforeRender?.(dev);
    },
  });
  return async () =>
    (await client.icds.retrieve(key)).messages.find((m) => m.key === message)?.payload;
};

const edit = async (label: string | RegExp, value: string) => {
  const input = await screen.findByLabelText(label);
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
};

const retrieveRead = async (key: string) =>
  (await client.devices.retrieve({ key, schemas: MQTT.Device.SCHEMAS })).properties
    .read;

/** @returns the channels that the device stores for the message of the topic. */
const retrieveStored = async (key: string, message: string) =>
  (await retrieveRead(key))[`${TOPIC}#${message}`];

/** @returns the key of the first message that the task reads. */
const firstMessage = ({ config }: { config: { entries: MQTT.Task.ReadEntry[] } }) =>
  plainOf(config.entries[0]).messages[0].message;

/** Adds a message to the ICD of the entry after its last, and reads each field. */
const addMessage = async (
  entry: MQTT.Task.PlainReadEntry,
  name: string,
  fields: icd.JSONField[],
  match?: icd.JSONMatch,
): Promise<icd.Message> => {
  const message: icd.Message = {
    key: uuid.create(),
    name,
    payload: { format: "json", match, fields },
  };
  await client.icds.dispatch(
    entry.icd,
    icd.insert({
      path: ["messages"],
      value: message,
      after: entry.messages.at(-1)?.message,
    }),
  );
  const bindings = fields.map(({ key }) => ({ field: key, channel: 0 }));
  entry.messages.push(icd.readMessageZ.parse({ message: message.key, bindings }));
  return message;
};

/** Inserts a message into the ICD of entry, which the entry does not read. */
const insertMessage = async (
  entry: MQTT.Task.PlainReadEntry,
  name: string,
  fields: icd.JSONField[],
  match?: icd.JSONMatch,
): Promise<icd.Message> => {
  const message: icd.Message = {
    key: uuid.create(),
    name,
    payload: { format: "json", match, fields },
  };
  await client.icds.dispatch(
    entry.icd,
    icd.insert({ path: ["messages"], value: message }),
  );
  return message;
};

/** @returns the name of a message select, which ends with the message that it shows. */
const selectOf = (title: string) => new RegExp(`^Message of ${title} `);

const KIND_MATCH: icd.JSONMatch = { type: "string", pointer: "/kind", value: "status" };

const MISSING_TEXT =
  "The ICD no longer has this message. Pick another message format, or remove it from the task.";

const createTimeChannel = async () =>
  await client.channels.create({
    name: uniqueName("time"),
    dataType: DataType.TIMESTAMP,
    isIndex: true,
  });

/** A browsed topic that a nanosecond time indexes, with a second time. */
const TIMED_TOPIC = {
  topic: TOPIC,
  payload:
    '{"time": 1763900000000000000, "count": 3, "temperature": 21.5, ' +
    '"updated": "2026-11-23T10:00:00Z"}',
  shapes: [
    {
      fields: [
        {
          pointer: "/time",
          type: "number",
          sample: "1763900000000000000",
          kind: "timestamp",
          timeFormat: "unix_ns",
          enumLabels: [],
          optional: false,
        },
        {
          pointer: "/count",
          type: "number",
          sample: "3",
          kind: "integer",
          enumLabels: [],
          optional: false,
        },
        {
          pointer: "/temperature",
          type: "number",
          sample: "21.5",
          kind: "float",
          enumLabels: [],
          optional: false,
        },
        {
          pointer: "/updated",
          type: "string",
          sample: '"2026-11-23T10:00:00Z"',
          kind: "timestamp",
          timeFormat: "iso8601",
          enumLabels: [],
          optional: false,
        },
      ],
      index: "/time",
      count: 1,
    },
  ],
  retained: true,
};

/** Opens Add data on a broker that publishes the timed topic. */
const openTimedTopic = async (rackKey: rack.Key) => {
  const scanner = await openScanner(client, rackKey);
  const dialog = await openAddData();
  await scanner.answer({ data: { topics: [TIMED_TOPIC], truncated: false } });
  return dialog;
};

/** A browsed topic with a string field that repeats two labels. */
const STATE_TOPIC = {
  topic: TOPIC,
  payload: '{"state": "ON"}',
  shapes: [
    {
      fields: [
        {
          pointer: "/state",
          type: "string",
          kind: "string",
          sample: '"ON"',
          enumLabels: ["OFF", "ON"],
          optional: false,
        },
      ],
      count: 3,
    },
  ],
  retained: true,
};

/** Opens Add data on a broker that publishes the state topic. */
const openStateTopic = async (rackKey: rack.Key) => {
  const scanner = await openScanner(client, rackKey);
  const dialog = await openAddData();
  await scanner.answer({ data: { topics: [STATE_TOPIC], truncated: false } });
  return dialog;
};

/** @returns a shape with the time of TIMED_TOPIC and a number that only it holds. */
const createShape = (pointer: string, kind: string, count: number) => ({
  fields: [
    TIMED_TOPIC.shapes[0].fields[0],
    { pointer, type: "number", sample: "1", kind, enumLabels: [], optional: false },
  ],
  index: "/time",
  present: pointer,
  count,
});

/** Opens Add data on a topic of 44 messages with /temperature and 11 with /fault. */
const openShapedTopic = async (rackKey: rack.Key) => {
  const scanner = await openScanner(client, rackKey);
  const dialog = await openAddData();
  await scanner.answer({
    data: {
      topics: [
        {
          topic: TOPIC,
          payload: '{"time": 1763900000000000000, "fault": 1}',
          shapes: [
            createShape("/temperature", "float", 44),
            createShape("/fault", "integer", 11),
          ],
          retained: true,
        },
      ],
      truncated: false,
    },
  });
  return dialog;
};

/** @returns the item of the value named name in the Add data dialog. */
const findValue = async (
  dialog: Awaited<ReturnType<typeof openAddData>>,
  name: string,
) => {
  const box = await dialog.findByRole("checkbox", { name: `Record ${name}` });
  const item = box.closest<HTMLElement>('[role="option"]');
  assertDefined(item);
  return within(item);
};

/** @returns the fields of the first message of the ICD. */
const retrieveFields = async (key: string): Promise<icd.JSONField[]> => {
  const [message] = (await client.icds.retrieve(key)).messages;
  return message.payload.format === "json" ? message.payload.fields : [];
};

describe("MQTT read form", () => {
  // This first test pays the one-time load of the lazy form, which takes over 10 s on
  // a loaded CI runner.
  it("should create a format named after the device and add later picks to it", async () => {
    const TOPICS = [
      {
        topic: TOPIC,
        payload: '{"temperature": 21.5, "label": "ok"}',
        shapes: [
          {
            fields: [
              {
                pointer: "/temperature",
                type: "number",
                kind: "float",
                sample: "21.5",
                enumLabels: [],
                optional: false,
              },
              {
                pointer: "/label",
                type: "string",
                kind: "string",
                sample: '"ok"',
                enumLabels: [],
                optional: false,
              },
            ],
            count: 1,
          },
        ],
        retained: true,
      },
    ];
    const { dev, draft } = await renderRead();
    await screen.findByText("No entry selected");
    const scanner = await openScanner(client, dev.rack);
    let dialog = await openAddData();
    await scanner.answer({ data: { topics: TOPICS, truncated: false } });
    fireEvent.click(
      await dialog.findByRole("checkbox", { name: "Record temperature" }),
    );
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    const [entry] = await waitFor(async () => {
      const entries = await retrieveEntries(draft.key);
      expect(entries).toHaveLength(1);
      return entries.map(plainOf);
    });
    dialog = await openAddData();
    await scanner.answer({ data: { topics: TOPICS, truncated: false } });
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Record label" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    const [temperature, label] = await waitFor(async () => {
      const format = await client.icds.retrieve(entry.icd);
      expect(format.name).toBe(dev.name);
      expect(format.messages).toMatchObject([
        {
          key: entry.messages[0].message,
          name: TOPIC,
          payload: {
            format: "json",
            fields: [
              { name: "temperature", pointer: "/temperature", type: "float" },
              { name: "label", pointer: "/label", type: "string" },
            ],
          },
        },
      ]);
      return format.messages[0].payload.format === "json"
        ? format.messages[0].payload.fields
        : [];
    });
    await waitFor(async () =>
      expect(await retrieveBindings(draft.key)).toEqual([
        { field: temperature.key, channel: 0 },
        { field: label.key, channel: 0 },
      ]),
    );
    expect(await retrieveEntries(draft.key)).toHaveLength(1);
  }, 30_000);

  it("should pick and read the string field of a topic with its numbers", async () => {
    const { dev, draft } = await renderRead();
    const scanner = await openScanner(client, dev.rack);
    const dialog = await openAddData();
    await scanner.answer({
      data: {
        topics: [
          {
            topic: TOPIC,
            payload: '{"temperature": 21.5, "label": "ok"}',
            shapes: [
              {
                fields: [
                  {
                    pointer: "/temperature",
                    type: "number",
                    kind: "float",
                    sample: "21.5",
                    enumLabels: [],
                    optional: false,
                  },
                  {
                    pointer: "/label",
                    type: "string",
                    kind: "string",
                    sample: '"ok"',
                    enumLabels: [],
                    optional: false,
                  },
                ],
                count: 1,
              },
            ],
            retained: true,
          },
        ],
        truncated: false,
      },
    });
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Pick oven" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
    await waitFor(async () =>
      expect(await retrieveBindings(draft.key)).toHaveLength(2),
    );
  });

  it("should show the inferred data type of each browsed value", async () => {
    const { dev } = await renderRead();
    const dialog = await openTimedTopic(dev.rack);
    (await findValue(dialog, "count")).getByText("int64");
    (await findValue(dialog, "temperature")).getByText("float64");
    (await findValue(dialog, "updated")).getByText("timestamp");
  });

  it("should show int64 for a browsed string field with enum labels", async () => {
    const { dev } = await renderRead();
    const dialog = await openStateTopic(dev.rack);
    (await findValue(dialog, "state")).getByText("int64");
  });

  it("should add a string field with enum labels as an integer that links a new enumeration of them", async () => {
    const { dev, draft } = await renderRead();
    const dialog = await openStateTopic(dev.rack);
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Record state" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    const entry = await waitFor(async () => {
      const [read] = (await retrieveEntries(draft.key)).map(plainOf);
      expect(await retrieveFields(read.icd)).toMatchObject([
        { pointer: "/state", type: "integer" },
      ]);
      return read;
    });
    expect(await retrieveStoredStates(entry.icd, "/state")).toEqual({
      name: `${dev.name}: state`,
      entries: [
        { name: "OFF", value: 0, words: ["OFF"] },
        { name: "ON", value: 1, words: ["ON"] },
      ],
    });
  });

  it("should lock the index of a topic and add it with a picked field", async () => {
    const { dev, draft } = await renderRead();
    const dialog = await openTimedTopic(dev.rack);
    const time = await findValue(dialog, "time");
    time.getByText("Index");
    expect(time.getByRole<HTMLInputElement>("checkbox").checked).toBe(true);
    fireEvent.click(dialog.getByRole("checkbox", { name: "Record count" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    const [entry] = await waitFor(async () => {
      const entries = await retrieveEntries(draft.key);
      expect(entries).toHaveLength(1);
      return entries.map(plainOf);
    });
    const fields = await retrieveFields(entry.icd);
    expect(fields).toMatchObject([
      { name: "time", pointer: "/time", type: "timestamp", timeFormat: "unix_ns" },
      { name: "count", pointer: "/count", type: "integer" },
    ]);
    const [read] = entry.messages;
    expect(read.index).toBe(fields[0].key);
    expect(read.bindings.map(({ field }) => field)).toEqual(fields.map((f) => f.key));
  });

  it("should add the index of a topic picked as a whole", async () => {
    const { dev, draft } = await renderRead();
    const dialog = await openTimedTopic(dev.rack);
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Pick oven" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
    const [entry] = await waitFor(async () => {
      const entries = await retrieveEntries(draft.key);
      expect(entries).toHaveLength(1);
      return entries.map(plainOf);
    });
    const fields = await retrieveFields(entry.icd);
    expect(fields).toMatchObject([
      { pointer: "/time", type: "timestamp", timeFormat: "unix_ns" },
      { pointer: "/count", type: "integer" },
      { pointer: "/temperature", type: "float" },
      { pointer: "/updated", type: "timestamp", timeFormat: "iso8601" },
    ]);
    expect(entry.messages[0].index).toBe(fields[0].key);
  });

  it("should not lock the index of a topic that the task reads", async () => {
    const { dev, draft } = await renderRead({
      fields: [createField("count", "integer")],
    });
    const dialog = await openTimedTopic(dev.rack);
    (await findValue(dialog, "count")).getByText("In task");
    (await findValue(dialog, "time")).getByText("timestamp");
    fireEvent.click(dialog.getByRole("checkbox", { name: "Record time" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(async () => {
      const [entry] = (await retrieveEntries(draft.key)).map(plainOf);
      expect(await retrieveFields(entry.icd)).toMatchObject([
        { pointer: "/count", type: "integer" },
        { pointer: "/time", type: "timestamp", timeFormat: "unix_ns" },
      ]);
      expect(entry.messages[0].index).toBeUndefined();
    });
  });

  it("should lock the index of a topic whose message has no fields", async () => {
    const { dev, draft } = await renderRead({ fields: [] });
    const dialog = await openTimedTopic(dev.rack);
    (await findValue(dialog, "time")).getByText("Index");
    fireEvent.click(dialog.getByRole("checkbox", { name: "Record count" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(async () => {
      const [entry] = (await retrieveEntries(draft.key)).map(plainOf);
      const fields = await retrieveFields(entry.icd);
      expect(fields).toMatchObject([
        { pointer: "/time", type: "timestamp", timeFormat: "unix_ns" },
        { pointer: "/count", type: "integer" },
      ]);
      expect(entry.messages[0].index).toBe(fields[0].key);
    });
  });

  it("should lock the index of a topic whose message is gone", async () => {
    const entry = await createEntry({ fields: [createField("temperature", "float")] });
    const { dev, draft } = await renderRead({
      entries: [entry],
      beforeRender: () => removeMessage(entry),
    });
    await screen.findByText("Message not found");
    const dialog = await openTimedTopic(dev.rack);
    (await findValue(dialog, "time")).getByText("Index");
    fireEvent.click(dialog.getByRole("checkbox", { name: "Record count" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(async () => {
      const [read] = plainOf((await retrieveEntries(draft.key))[0]).messages;
      const fields = await retrieveFields(entry.icd);
      expect(fields).toMatchObject([{ pointer: "/time" }, { pointer: "/count" }]);
      expect(read.index).toBe(fields[0].key);
    });
  });

  it("should pick the index of a topic whose only value is its index", async () => {
    const { dev, draft } = await renderRead();
    const scanner = await openScanner(client, dev.rack);
    const dialog = await openAddData();
    await scanner.answer({
      data: {
        topics: [
          {
            ...TIMED_TOPIC,
            payload: '{"time": 1763900000000000000}',
            shapes: [
              { ...TIMED_TOPIC.shapes[0], fields: [TIMED_TOPIC.shapes[0].fields[0]] },
            ],
          },
        ],
        truncated: false,
      },
    });
    expect((await findValue(dialog, "time")).queryByText("Index")).toBeNull();
    fireEvent.click(dialog.getByRole("checkbox", { name: "Pick oven" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(async () => {
      const [entry] = (await retrieveEntries(draft.key)).map(plainOf);
      const fields = await retrieveFields(entry.icd);
      expect(fields).toMatchObject([
        { pointer: "/time", type: "timestamp", timeFormat: "unix_ns" },
      ]);
      expect(entry.messages[0].index).toBe(fields[0].key);
    });
  });

  it("should show a partial pick of a topic with some of its fields picked, and pick the rest on a click", async () => {
    const { dev } = await renderRead();
    const dialog = await openShapedTopic(dev.rack);
    fireEvent.click(
      await dialog.findByRole("checkbox", { name: "Record temperature" }),
    );
    const topic = dialog.getByRole<HTMLInputElement>("checkbox", { name: "Pick oven" });
    await waitFor(() => expect(topic.closest(".lyra--indeterminate")).not.toBeNull());
    expect(topic.checked).toBe(false);
    fireEvent.click(topic);
    await waitFor(() => expect(topic.checked).toBe(true));
    expect(topic.closest(".lyra--indeterminate")).toBeNull();
    expect(dialog.getByRole("button", { name: "Add 2 fields" })).toBeTruthy();
  });

  it("should list the type of a boolean value as boolean", async () => {
    const { dev } = await renderRead();
    const scanner = await openScanner(client, dev.rack);
    const dialog = await openAddData();
    await scanner.answer({
      data: {
        topics: [
          {
            topic: TOPIC,
            payload: '{"running": true}',
            shapes: [
              {
                fields: [
                  {
                    pointer: "/running",
                    type: "boolean",
                    kind: "boolean",
                    sample: "true",
                    enumLabels: [],
                    optional: false,
                  },
                ],
                count: 1,
              },
            ],
            retained: true,
          },
        ],
        truncated: false,
      },
    });
    const value = await findValue(dialog, "running");
    expect(value.getByText("boolean")).toBeTruthy();
  });

  it("should add a message for each shape of a new topic, named after the field that matches its documents", async () => {
    const { dev, draft } = await renderRead();
    const dialog = await openShapedTopic(dev.rack);
    await dialog.findByText("Messages that have /temperature");
    expect(dialog.getByText("Messages that have /fault")).toBeTruthy();
    fireEvent.click(dialog.getByRole("checkbox", { name: "Pick oven" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
    await waitFor(async () => {
      const entries = (await retrieveEntries(draft.key)).map(plainOf);
      expect(entries).toHaveLength(1);
      const { messages } = await client.icds.retrieve(entries[0].icd);
      expect(messages).toMatchObject([
        {
          name: `${TOPIC} temperature`,
          payload: {
            match: { type: "present", pointer: "/temperature" },
            fields: [{ pointer: "/time" }, { pointer: "/temperature" }],
          },
        },
        {
          name: `${TOPIC} fault`,
          payload: {
            match: { type: "present", pointer: "/fault" },
            fields: [{ pointer: "/time" }, { pointer: "/fault" }],
          },
        },
      ]);
      const timeKeys = messages.map((m) =>
        m.payload.format === "json" ? m.payload.fields[0].key : "",
      );
      expect(entries[0].messages).toMatchObject(
        messages.map(({ key }, i) => ({ message: key, index: timeKeys[i] })),
      );
    });
  });

  it("should read the whole payload of a topic that is not JSON as a string", async () => {
    const { dev, draft } = await renderRead();
    const scanner = await openScanner(client, dev.rack);
    const dialog = await openAddData();
    await scanner.answer({
      data: {
        topics: [{ topic: TOPIC, payload: "ON", shapes: [], retained: true }],
        truncated: false,
      },
    });
    (await findValue(dialog, "Whole payload")).getByText("ON");
    fireEvent.click(dialog.getByRole("checkbox", { name: "Record Whole payload" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(async () => {
      const [entry] = (await retrieveEntries(draft.key)).map(plainOf);
      expect(await retrieveFields(entry.icd)).toMatchObject([
        { pointer: "", type: "string" },
      ]);
    });
  });

  it("should append the picks of each shape to the message of a topic that the task reads", async () => {
    const { dev, draft } = await renderRead({
      fields: [createField("count", "integer")],
    });
    const dialog = await openShapedTopic(dev.rack);
    fireEvent.click(
      await dialog.findByRole("checkbox", { name: "Record temperature" }),
    );
    fireEvent.click(dialog.getByRole("checkbox", { name: "Record fault" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
    await waitFor(async () => {
      const entries = (await retrieveEntries(draft.key)).map(plainOf);
      expect(entries).toHaveLength(1);
      expect(entries[0].messages).toHaveLength(1);
      expect(await retrieveFields(entries[0].icd)).toMatchObject([
        { pointer: "/count" },
        { pointer: "/temperature" },
        { pointer: "/fault" },
      ]);
    });
  });

  describe("a topic with a message for each kind", () => {
    const STATUS = {
      pointer: "/status",
      type: "string",
      sample: '"ok"',
      kind: "string",
      enumLabels: [],
      optional: false,
    };

    // Opens Add data on the shapes of TOPIC, each named by the pointer that it holds.
    const openKinds = async (rackKey: rack.Key, ...shapes: object[]) => {
      const scanner = await openScanner(client, rackKey);
      const dialog = await openAddData();
      await scanner.answer({
        data: {
          topics: [{ topic: TOPIC, payload: "{}", shapes, retained: true }],
          truncated: false,
        },
      });
      return dialog;
    };

    const withStatus = (shape: ReturnType<typeof createShape>) => ({
      ...shape,
      fields: [...shape.fields, STATUS],
    });

    it("should offer a field of a kind that only the message of another kind reads, and add it to the message of its kind", async () => {
      const time = createTimeField();
      const entry = await createEntry({
        fields: [
          time,
          createField("temperature", "float"),
          createField("status", "string"),
        ],
        index: time.key,
      });
      await addMessage(
        entry,
        `${TOPIC} fault`,
        [createTimeField(), createField("fault", "integer")],
        {
          type: "present",
          pointer: "/fault",
        },
      );
      const { dev, draft } = await renderRead({ entries: [entry] });
      const dialog = await openKinds(
        dev.rack,
        withStatus(createShape("/temperature", "float", 44)),
        withStatus(createShape("/fault", "integer", 11)),
      );
      const [taken, free] = await dialog.findAllByRole<HTMLInputElement>("checkbox", {
        name: "Record status",
      });
      expect(taken.disabled).toBe(true);
      expect(free.disabled).toBe(false);
      fireEvent.click(free);
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      await waitFor(async () => {
        const { messages } = await client.icds.retrieve(entry.icd);
        expect(
          messages.map((m) =>
            (m.payload.format === "json" ? m.payload.fields : []).map((f) => f.pointer),
          ),
        ).toEqual([
          ["/time", "/temperature", "/status"],
          ["/time", "/fault", "/status"],
        ]);
        const [, read] = plainOf((await retrieveEntries(draft.key))[0]).messages;
        expect(read.bindings).toHaveLength(3);
      });
    });

    it("should count a field that two shapes of one held message share once", async () => {
      const time = createTimeField();
      const entry = await createEntry({
        fields: [time, createField("temperature", "float")],
        index: time.key,
      });
      const { dev } = await renderRead({ entries: [entry] });
      const dialog = await openKinds(
        dev.rack,
        withStatus(createShape("/temperature", "float", 44)),
        withStatus(createShape("/fault", "integer", 11)),
      );
      fireEvent.click(await dialog.findByRole("checkbox", { name: "Pick oven" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      await waitFor(async () =>
        expect((await retrieveFields(entry.icd)).map((f) => f.pointer)).toEqual([
          "/time",
          "/temperature",
          "/status",
          "/fault",
        ]),
      );
    });

    it("should link a field that two shapes of one held message share to one new enumeration of the labels of both", async () => {
      const time = createTimeField();
      const entry = await createEntry({
        fields: [time, createField("temperature", "float")],
        index: time.key,
      });
      const { dev } = await renderRead({ entries: [entry] });
      const withState = (shape: ReturnType<typeof createShape>, labels: string[]) => ({
        ...shape,
        fields: [...shape.fields, { ...STATUS, enumLabels: labels }],
      });
      const dialog = await openKinds(
        dev.rack,
        withState(createShape("/temperature", "float", 44), ["OFF", "ON"]),
        withState(createShape("/fault", "integer", 11), ["FAULT", "OFF"]),
      );
      fireEvent.click(await dialog.findByRole("checkbox", { name: "Pick oven" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const { name } = await client.icds.retrieve({ key: entry.icd });
      // The form saves the field only after the batch creates its enumeration.
      await waitFor(async () =>
        expect(await retrieveStoredStates(entry.icd, "/status")).toEqual({
          name: `${name}: status`,
          entries: [
            { name: "FAULT", value: 0, words: ["FAULT"] },
            { name: "OFF", value: 1, words: ["OFF"] },
            { name: "ON", value: 2, words: ["ON"] },
          ],
        }),
      );
      expect(
        (await retrieveFields(entry.icd)).find(({ pointer }) => pointer === "/status"),
      ).toMatchObject({ type: "integer" });
    });

    describe("split by value", () => {
      const KIND = {
        pointer: "/kind",
        type: "string",
        sample: '"status"',
        kind: "string",
        enumLabels: [],
        optional: false,
      };

      // Holds a message of each value at /kind: status with /code and reading with
      // /temperature. The shape holds count messages, and found sets the sample, the
      // enum labels, or the constant flag of /kind in it.
      const renderKinds = async (
        count: number,
        found: { sample?: string; enumLabels?: string[]; constant?: boolean },
        ...pointers: string[]
      ) => {
        const time = createTimeField();
        const kind = createField("kind", "string");
        const entry = await createEntry({
          fields: [time, kind, createField("code", "integer")],
          index: time.key,
          match: KIND_MATCH,
        });
        const reading = await addMessage(
          entry,
          `${TOPIC} reading`,
          [
            createTimeField(),
            createField("kind", "string"),
            createField("temperature", "float"),
          ],
          { ...KIND_MATCH, value: "reading" },
        );
        const { dev } = await renderRead({ entries: [entry] });
        const dialog = await openKinds(dev.rack, {
          fields: [
            TIMED_TOPIC.shapes[0].fields[0],
            { ...KIND, ...found },
            ...pointers.map((pointer) => ({
              pointer,
              type: "number",
              sample: "1",
              kind: "float",
              enumLabels: [],
              optional: false,
            })),
          ],
          index: "/time",
          count,
        });
        return { dialog, entry, reading };
      };

      it("should give a shape to the message of the value that its sample meets", async () => {
        // The status message reads more of the fields: /time, /kind, and /code.
        const { dialog, entry, reading } = await renderKinds(
          1,
          { sample: '"reading"', constant: true },
          "/code",
          "/rpm",
        );
        fireEvent.click(await dialog.findByRole("checkbox", { name: "Record rpm" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        await waitFor(async () => {
          const { messages } = await client.icds.retrieve(entry.icd);
          const held = messages.find(({ key }) => key === reading.key);
          if (held?.payload.format !== "json") throw new Error("reading is not JSON");
          expect(held.payload.fields.map((f) => f.pointer)).toEqual([
            "/time",
            "/kind",
            "/temperature",
            "/rpm",
          ]);
          expect(messages).toHaveLength(2);
        });
      });

      it("should lock a shape whose enum labels meet the values of two messages", async () => {
        const { dialog } = await renderKinds(
          5,
          { enumLabels: ["reading", "status"] },
          "/temperature",
          "/flow",
        );
        await dialog.findByText(
          "Split by the value at /kind. Add fields in the ICD editor.",
        );
        const flow = dialog.getByRole<HTMLInputElement>("checkbox", {
          name: "Record flow",
        });
        expect(flow.disabled).toBe(true);
        expect(flow.checked).toBe(false);
      });

      it("should lock a shape of many messages that two messages of a value read as much of", async () => {
        // The last sample is one of many values, so it does not choose the message.
        const { dialog } = await renderKinds(5, { sample: '"reading"' }, "/flow");
        await dialog.findByText(
          "Split by the value at /kind. Add fields in the ICD editor.",
        );
        const flow = dialog.getByRole<HTMLInputElement>("checkbox", {
          name: "Record flow",
        });
        expect(flow.disabled).toBe(true);
        expect(flow.checked).toBe(false);
      });
    });

    it("should add a message for a new kind of a held topic after its other messages", async () => {
      const time = createTimeField();
      const entry = await createEntry({
        fields: [time, createField("temperature", "float")],
        index: time.key,
        match: { type: "present", pointer: "/temperature" },
      });
      const { dev, draft } = await renderRead({ entries: [entry] });
      const dialog = await openKinds(
        dev.rack,
        createShape("/temperature", "float", 44),
        createShape("/fault", "integer", 11),
      );
      fireEvent.click(await dialog.findByRole("checkbox", { name: "Record fault" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      await waitFor(async () => {
        const reads = plainOf((await retrieveEntries(draft.key))[0]).messages;
        expect(reads).toHaveLength(2);
        const { messages } = await client.icds.retrieve(entry.icd);
        expect(messages).toMatchObject([
          { key: reads[0].message, payload: { fields: [{}, {}] } },
          {
            key: reads[1].message,
            name: `${TOPIC} fault`,
            payload: {
              match: { type: "present", pointer: "/fault" },
              fields: [{ pointer: "/time" }, { pointer: "/fault" }],
            },
          },
        ]);
      });
    });

    it("should read a held message that the topic does not read for a new kind, and append the picked values that it lacks", async () => {
      const time = createTimeField();
      const entry = await createEntry({
        fields: [time, createField("temperature", "float")],
        index: time.key,
        match: { type: "present", pointer: "/temperature" },
      });
      const heldTime = createTimeField("time", "unix_ns");
      const held = await insertMessage(
        entry,
        `${TOPIC} fault`,
        [heldTime, createField("fault", "integer")],
        { type: "present", pointer: "/fault" },
      );
      const { dev, draft } = await renderRead({ entries: [entry] });
      const ic = await client.icds.retrieve({ key: entry.icd });
      const fault = createShape("/fault", "integer", 11);
      const code = { ...fault.fields[1], pointer: "/code" };
      const dialog = await openKinds(
        dev.rack,
        createShape("/temperature", "float", 44),
        { ...fault, fields: [...fault.fields, code] },
      );
      const select = await screen.findByRole("button", {
        name: selectOf("Messages that have /fault"),
      });
      expect(select.textContent).toBe(`${TOPIC} fault of ${ic.name}`);
      await dialog.findByText(`Adds to ${TOPIC} fault`);
      fireEvent.click(dialog.getByRole("checkbox", { name: "Record fault" }));
      fireEvent.click(dialog.getByRole("checkbox", { name: "Record code" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const reads = await waitFor(async () => {
        const next = plainOf((await retrieveEntries(draft.key))[0]).messages;
        expect(next).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve({ key: entry.icd });
      expect(messages).toHaveLength(2);
      const grown = messages.find(({ key }) => key === held.key);
      if (grown?.payload.format !== "json")
        throw new Error("expected the held message");
      const { fields } = grown.payload;
      expect(fields.map(({ pointer }) => pointer)).toEqual([
        "/time",
        "/fault",
        "/code",
      ]);
      expect(reads[1]).toMatchObject({ message: held.key, index: heldTime.key });
      expect(reads[1].bindings.map(({ field }) => field)).toEqual(
        fields.map(({ key }) => key),
      );
    });

    it("should offer no held message for a new kind when the message would take the documents of another kind", async () => {
      const time = createTimeField();
      const entry = await createEntry({
        fields: [time, createField("temperature", "float")],
        index: time.key,
        match: { type: "present", pointer: "/temperature" },
      });
      const nsTime = () => createTimeField("time", "unix_ns");
      // The rule of any code takes the documents of /fault and of /alarm.
      await insertMessage(
        entry,
        "any code",
        [nsTime(), createField("code", "integer")],
        {
          type: "present",
          pointer: "/code",
        },
      );
      await insertMessage(
        entry,
        `${TOPIC} fault`,
        [nsTime(), createField("fault", "integer")],
        { type: "present", pointer: "/fault" },
      );
      const { dev } = await renderRead({ entries: [entry] });
      const ic = await client.icds.retrieve({ key: entry.icd });
      const withCode = (shape: ReturnType<typeof createShape>) => ({
        ...shape,
        fields: [...shape.fields, { ...shape.fields[1], pointer: "/code" }],
      });
      await openKinds(
        dev.rack,
        createShape("/temperature", "float", 44),
        withCode(createShape("/fault", "integer", 11)),
        withCode(createShape("/alarm", "integer", 3)),
      );
      const select = await screen.findByRole("button", {
        name: selectOf("Messages that have /fault"),
      });
      expect(select.textContent).toBe(`${TOPIC} fault of ${ic.name}`);
      expect(
        screen.queryByRole("button", { name: selectOf("Messages that have /alarm") }),
      ).toBeNull();
      fireEvent.click(select);
      await screen.findByRole("option", { name: "New message" });
      expect(
        screen.queryByRole("option", { name: `any code of ${ic.name}` }),
      ).toBeNull();
    });

    it("should offer no held message for a new kind whose value rule tests another pointer than the value rules of the topic", async () => {
      const time = createTimeField();
      const entry = await createEntry({
        fields: [time, createField("temperature", "float")],
        index: time.key,
        match: KIND_MATCH,
      });
      const nsTime = () => createTimeField("time", "unix_ns");
      // The Core refuses value rules of one topic at two pointers.
      await insertMessage(
        entry,
        "type x",
        [nsTime(), createField("fault", "integer")],
        { type: "string", pointer: "/type", value: "x" },
      );
      await insertMessage(
        entry,
        `${TOPIC} fault`,
        [nsTime(), createField("fault", "integer")],
        { type: "string", pointer: "/kind", value: "fault" },
      );
      const { dev } = await renderRead({ entries: [entry] });
      const ic = await client.icds.retrieve({ key: entry.icd });
      const constant = (pointer: string, value: string) => ({
        pointer,
        type: "string",
        sample: JSON.stringify(value),
        kind: "string",
        enumLabels: [],
        optional: false,
        constant: true,
      });
      const status = createShape("/temperature", "float", 44);
      const fault = createShape("/fault", "integer", 11);
      await openKinds(
        dev.rack,
        { ...status, fields: [...status.fields, constant("/kind", "status")] },
        {
          ...fault,
          fields: [...fault.fields, constant("/kind", "fault"), constant("/type", "x")],
        },
      );
      const select = await screen.findByRole("button", {
        name: selectOf("Messages that have /fault"),
      });
      expect(select.textContent).toBe(`${TOPIC} fault of ${ic.name}`);
      fireEvent.click(select);
      await screen.findByRole("option", { name: "New message" });
      expect(screen.queryByRole("option", { name: `type x of ${ic.name}` })).toBeNull();
    });

    it("should offer no held message for a new kind that holds the time of the kind in a field that is not a timestamp", async () => {
      const time = createTimeField();
      const entry = await createEntry({
        fields: [time, createField("temperature", "float")],
        index: time.key,
        match: { type: "present", pointer: "/temperature" },
      });
      const match: icd.JSONMatch = { type: "present", pointer: "/fault" };
      const fault = () => createField("fault", "integer");
      await insertMessage(
        entry,
        "string time",
        [createField("time", "string"), fault()],
        match,
      );
      await insertMessage(
        entry,
        `${TOPIC} fault`,
        [createTimeField("time", "iso8601"), fault()],
        match,
      );
      const { dev } = await renderRead({ entries: [entry] });
      const ic = await client.icds.retrieve({ key: entry.icd });
      const isoTime = {
        pointer: "/time",
        type: "string",
        sample: '"2026-11-23T10:00:00Z"',
        kind: "timestamp",
        timeFormat: "iso8601",
        enumLabels: [],
        optional: false,
      };
      const withIsoTime = ({ fields, ...rest }: ReturnType<typeof createShape>) => ({
        ...rest,
        fields: [isoTime, fields[1]],
      });
      await openKinds(
        dev.rack,
        withIsoTime(createShape("/temperature", "float", 44)),
        withIsoTime(createShape("/fault", "integer", 11)),
      );
      const select = await screen.findByRole("button", {
        name: selectOf("Messages that have /fault"),
      });
      expect(select.textContent).toBe(`${TOPIC} fault of ${ic.name}`);
      fireEvent.click(select);
      await screen.findByRole("option", { name: "New message" });
      expect(
        screen.queryByRole("option", { name: `string time of ${ic.name}` }),
      ).toBeNull();
    });

    it("should lock a shape that meets the present rules of two messages", async () => {
      const time = createTimeField();
      const entry = await createEntry({
        fields: [time, createField("temperature", "float")],
        index: time.key,
        match: { type: "present", pointer: "/temperature" },
      });
      await addMessage(
        entry,
        `${TOPIC} fault`,
        [createTimeField(), createField("fault", "integer")],
        { type: "present", pointer: "/fault" },
      );
      const { dev } = await renderRead({ entries: [entry] });
      const shape = createShape("/temperature", "float", 5);
      const dialog = await openKinds(dev.rack, {
        ...shape,
        fields: [...shape.fields, { ...shape.fields[1], pointer: "/fault" }],
      });
      await dialog.findByText(
        `Matches messages ${TOPIC} and ${TOPIC} fault. The Core refuses these documents. Change a match rule in the ICD editor.`,
      );
      expect(dialog.getAllByText("Matches 2 messages")).toHaveLength(3);
      const fault = dialog.getByRole<HTMLInputElement>("checkbox", {
        name: "Record fault",
      });
      expect(fault.disabled).toBe(true);
      expect(fault.checked).toBe(false);
    });

    it("should lock a shape whose array meets one present rule and whose field meets another", async () => {
      const time = createTimeField();
      const entry = await createEntry({
        fields: [time, createField("temperature", "float")],
        index: time.key,
        match: { type: "present", pointer: "/temperature" },
      });
      await addMessage(entry, `${TOPIC} fault`, [createTimeField()], {
        type: "present",
        pointer: "/fault",
      });
      const { dev } = await renderRead({ entries: [entry] });
      const dialog = await openKinds(dev.rack, {
        ...createShape("/temperature", "float", 5),
        containers: [{ pointer: "/fault", optional: false }],
      });
      await dialog.findByText(
        `Matches messages ${TOPIC} and ${TOPIC} fault. The Core refuses these documents. Change a match rule in the ICD editor.`,
      );
      expect(dialog.getAllByText("Matches 2 messages")).toHaveLength(2);
    });

    it("should lock a shape of one message that meets a present rule and a value rule", async () => {
      const time = createTimeField();
      const entry = await createEntry({
        fields: [time, createField("temperature", "float")],
        index: time.key,
        match: { type: "present", pointer: "/temperature" },
      });
      await addMessage(entry, `${TOPIC} status`, [createTimeField()], KIND_MATCH);
      const { dev } = await renderRead({ entries: [entry] });
      const shape = createShape("/temperature", "float", 1);
      const kind = {
        pointer: "/kind",
        type: "string",
        sample: '"status"',
        kind: "string",
        enumLabels: [],
        optional: false,
        constant: true,
      };
      const dialog = await openKinds(dev.rack, {
        ...shape,
        fields: [...shape.fields, kind],
      });
      await dialog.findByText(
        `Matches messages ${TOPIC} and ${TOPIC} status. The Core refuses these documents. Change a match rule in the ICD editor.`,
      );
      expect(dialog.getAllByText("Matches 2 messages")).toHaveLength(3);
    });
  });

  it("should show the reply of a broker that the Core cannot reach", async () => {
    const { dev } = await renderRead();
    const scanner = await openScanner(client, dev.rack);
    const dialog = await openAddData();
    await scanner.answer(UNREACHABLE);
    await dialog.findByText("Failed to list topics");
    dialog.getByText(`${UNREACHABLE.message}. ${UNREACHABLE.description}`);
  });

  it("should show the reply when it cannot list the Sparkplug B nodes", async () => {
    const { dev } = await renderRead();
    const scanner = await openScanner(client, dev.rack);
    const dialog = await openAddData();
    await scanner.answer({ data: { topics: [], truncated: false } });
    fireEvent.click(dialog.getByRole("button", { name: "Sparkplug B" }));
    await scanner.answer(UNREACHABLE);
    await dialog.findByText("Failed to list tags");
    dialog.getByText(`${UNREACHABLE.message}. ${UNREACHABLE.description}`);
  });

  it("should show the error of a rack that has no scan task", async () => {
    const { dev } = await renderRead();
    const dialog = await openAddData();
    await dialog.findByText("Failed to list topics");
    dialog.getByText(`Found no task where rack = ${dev.rack} and type = "mqtt_scan"`);
  });

  it("should focus the topic of the prompt that adds a topic by name", async () => {
    await renderRead();
    const dialog = await openAddData();
    fireEvent.click(dialog.getByRole("button", { name: "Add a topic by name" }));
    const topic = await screen.findByPlaceholderText("Topic");
    await waitFor(() => expect(document.activeElement).toBe(topic));
  });

  it("should add a topic by name", async () => {
    const { draft } = await renderRead();
    const dialog = await openAddData();
    fireEvent.click(dialog.getByRole("button", { name: "Add a topic by name" }));
    fireEvent.change(await screen.findByPlaceholderText("Topic"), {
      target: { value: "plant/kiln" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    await waitFor(async () =>
      expect(await retrieveEntries(draft.key)).toMatchObject([
        { type: "plain", topic: "plant/kiln" },
      ]),
    );
    const labels = await screen.findAllByText("plant/kiln");
    expect(labels.map(treatment)).not.toContain("code");
  });

  describe("reusing a held message", () => {
    // The task reads TOPIC, so the dialog lists a new topic.
    const PUMP = "plant/pump";
    const SELECT = selectOf(PUMP);

    const TIME = {
      pointer: "/time",
      type: "number",
      sample: "1700000000000",
      kind: "timestamp",
      timeFormat: "unix_ms",
      enumLabels: [],
      optional: false,
    };

    const createValue = (name: string, kind = "float") => ({
      pointer: `/${name}`,
      type: "number",
      sample: "1",
      kind,
      enumLabels: [],
      optional: false,
    });

    /** @returns a shape of PUMP that the time indexes, with a value at each name. */
    const createPumpShape = (...names: string[]) => ({
      fields: [TIME, ...names.map((name) => createValue(name))],
      index: "/time",
      count: 1,
    });

    /** Opens Add data on a broker that publishes PUMP in each of shapes. */
    const openPump = async (rackKey: rack.Key, ...shapes: object[]) => {
      const scanner = await openScanner(client, rackKey);
      const dialog = await openAddData();
      await scanner.answer({
        data: {
          topics: [{ topic: PUMP, payload: "{}", shapes, retained: true }],
          truncated: false,
        },
      });
      return dialog;
    };

    /** @returns the entry of the task that reads PUMP, once the task saves it. */
    const retrievePump = async (key: string) =>
      await waitFor(async () => {
        const entry = (await retrieveEntries(key)).find(
          (e) => e.type === "plain" && e.topic === PUMP,
        );
        return plainOf(entry);
      });

    const createHeld = async (...extra: icd.JSONField[]) => {
      const time = createTimeField();
      const temperature = createField("temperature", "float");
      const entry = await createEntry({
        fields: [time, temperature, ...extra],
        index: time.key,
      });
      return { time, temperature, entry };
    };

    it("should read the held message that fits a new topic, binding the field that holds each value", async () => {
      const { time, temperature, entry } = await createHeld();
      const { dev, draft } = await renderRead({ entries: [entry] });
      const ic = await client.icds.retrieve({ key: entry.icd });
      const dialog = await openPump(dev.rack, createPumpShape("temperature"));
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record temperature" }),
      );
      expect((await screen.findByRole("button", { name: SELECT })).textContent).toBe(
        `${TOPIC} of ${ic.name}`,
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const pump = await retrievePump(draft.key);
      expect(pump.icd).toBe(entry.icd);
      expect(pump.messages).toHaveLength(1);
      expect(pump.messages[0]).toMatchObject({
        message: entry.messages[0].message,
        index: time.key,
      });
      expect(pump.messages[0].bindings.map(({ field }) => field)).toEqual([
        time.key,
        temperature.key,
      ]);
      expect((await client.icds.retrieve({ key: entry.icd })).messages).toHaveLength(1);
    });

    it("should append the fields that the held message lacks to it", async () => {
      const { entry } = await createHeld();
      const { dev, draft } = await renderRead({ entries: [entry] });
      const dialog = await openPump(
        dev.rack,
        createPumpShape("temperature", "pressure"),
      );
      await dialog.findByText(`Adds to ${TOPIC}`);
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record temperature" }),
      );
      fireEvent.click(dialog.getByRole("checkbox", { name: "Record pressure" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const pump = await retrievePump(draft.key);
      const fields = await waitFor(async () => {
        const next = await retrieveFields(entry.icd);
        expect(next.map(({ pointer }) => pointer)).toEqual([
          "/time",
          "/temperature",
          "/pressure",
        ]);
        return next;
      });
      expect(pump.messages[0].message).toBe(entry.messages[0].message);
      expect(pump.messages[0].bindings.map(({ field }) => field)).toEqual(
        fields.map(({ key }) => key),
      );
    });

    /**
     * Opens Add data on a broker that publishes TOPIC and PUMP with a pressure value
     * that the held message lacks, picks each topic of picks in order, and adds.
     */
    const addPressure = async (rackKey: rack.Key, picks: string[]) => {
      const scanner = await openScanner(client, rackKey);
      const dialog = await openAddData();
      const shapes = [createPumpShape("temperature", "pressure")];
      await scanner.answer({
        data: {
          topics: [TOPIC, PUMP].map((topic) => ({
            topic,
            payload: "{}",
            shapes,
            retained: true,
          })),
          truncated: false,
        },
      });
      for (const name of picks)
        fireEvent.click(await dialog.findByRole("checkbox", { name }));
      fireEvent.click(await dialog.findByRole("button", { name: /^Add \d+ fields$/ }));
    };

    /** Expects one field of held at /pressure, which TOPIC and PUMP both bind. */
    const expectOnePressure = async (
      held: MQTT.Task.PlainReadEntry,
      taskKey: string,
    ) => {
      const pressure = await waitFor(async () => {
        const fields = await retrieveFields(held.icd);
        expect(fields.map(({ pointer }) => pointer)).toEqual([
          "/time",
          "/temperature",
          "/pressure",
        ]);
        return fields[2];
      });
      await waitFor(async () => {
        const entries = (await retrieveEntries(taskKey)).map(plainOf);
        for (const topic of [TOPIC, PUMP]) {
          const [read] = entries.find((e) => e.topic === topic)?.messages ?? [];
          expect(read?.message).toBe(held.messages[0].message);
          expect(read?.bindings.map(({ field }) => field)).toContain(pressure.key);
        }
      });
    };

    it.each([
      ["the held topic", ["Pick oven", "Pick pump"]],
      ["the new topic", ["Pick pump", "Pick oven"]],
    ])(
      "should add one field to a held message for a value that a held topic and a new topic both add, and bind it in both, when the user picks %s first",
      async (_, picks) => {
        const { entry } = await createHeld();
        const { dev, draft } = await renderRead({ entries: [entry] });
        await addPressure(dev.rack, picks);
        await expectOnePressure(entry, draft.key);
      },
    );

    it("should add one field to a held message for a value that two topics that read it both add, and bind it in both", async () => {
      const { entry } = await createHeld();
      const pump = mqtt.plainReadEntryZ.parse({
        type: "plain",
        icd: entry.icd,
        topic: PUMP,
        messages: entry.messages,
      });
      const { dev, draft } = await renderRead({ entries: [entry, pump] });
      await addPressure(dev.rack, ["Pick oven", "Pick pump"]);
      await expectOnePressure(entry, draft.key);
    });

    it("should make a new message for a new topic when the user picks New message", async () => {
      const { entry } = await createHeld();
      const { dev, draft } = await renderRead({ entries: [entry] });
      const dialog = await openPump(dev.rack, createPumpShape("temperature"));
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record temperature" }),
      );
      await pickMessage(SELECT, "New message");
      await waitFor(() =>
        expect(screen.getByRole("button", { name: SELECT }).textContent).toBe(
          "New message",
        ),
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const pump = await retrievePump(draft.key);
      const { messages } = await client.icds.retrieve({ key: entry.icd });
      expect(messages.map(({ key }) => key)).toEqual([
        entry.messages[0].message,
        pump.messages[0].message,
      ]);
    });

    it("should read no held message when two fit a new topic equally", async () => {
      const { entry } = await createHeld();
      await insertMessage(entry, "twin", [
        createTimeField(),
        createField("temperature", "float"),
      ]);
      const { dev, draft } = await renderRead({ entries: [entry] });
      const dialog = await openPump(dev.rack, createPumpShape("temperature"));
      await dialog.findByText("Fits 2 messages");
      expect(screen.getByRole("button", { name: SELECT }).textContent).toBe(
        "New message",
      );
      fireEvent.click(dialog.getByRole("checkbox", { name: "Record temperature" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const pump = await retrievePump(draft.key);
      const { messages } = await client.icds.retrieve({ key: entry.icd });
      expect(messages).toHaveLength(3);
      expect(messages[2].key).toBe(pump.messages[0].message);
    });

    it("should read the held message whose channels the device stores at the topic before a message that fits as well", async () => {
      const { entry } = await createHeld();
      const held = createField("temperature", "float");
      const twin = await insertMessage(entry, "twin", [createTimeField(), held]);
      const time = await createTimeChannel();
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        index: time.key,
      });
      const stored = { index: time.key, channels: { "/temperature": ch.key } };
      const { dev, draft } = await renderRead({
        entries: [entry],
        properties: { read: { [`${PUMP}#${twin.key}`]: stored } },
      });
      const ic = await client.icds.retrieve({ key: entry.icd });
      const dialog = await openPump(dev.rack, createPumpShape("temperature"));
      expect((await screen.findByRole("button", { name: SELECT })).textContent).toBe(
        `twin of ${ic.name}`,
      );
      fireEvent.click(dialog.getByRole("checkbox", { name: "Record temperature" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const pump = await retrievePump(draft.key);
      expect(pump.messages[0].message).toBe(twin.key);
      expect(pump.messages[0].bindings).toContainEqual(
        expect.objectContaining({ field: held.key, channel: ch.key }),
      );
    });

    it("should read a held message whose value rule takes every document of a new topic", async () => {
      const time = createTimeField();
      const temperature = createField("temperature", "float");
      const entry = await createEntry({
        fields: [time, temperature],
        index: time.key,
        match: KIND_MATCH,
      });
      const { dev, draft } = await renderRead({ entries: [entry] });
      const kind = {
        pointer: "/kind",
        type: "string",
        sample: '"status"',
        kind: "string",
        enumLabels: [],
        optional: false,
        constant: true,
      };
      const shape = createPumpShape("temperature");
      const dialog = await openPump(dev.rack, {
        ...shape,
        fields: [...shape.fields, kind],
      });
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record temperature" }),
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const pump = await retrievePump(draft.key);
      expect(pump.messages[0].message).toBe(entry.messages[0].message);
      expect((await retrieveFields(entry.icd)).map(({ pointer }) => pointer)).toEqual([
        "/time",
        "/temperature",
      ]);
    });

    it("should move each kind of a new topic to the ICD of the latest choice, and note the kind that moved", async () => {
      const nsTime = () => createTimeField("time", "unix_ns");
      // Each ICD holds a message for each kind of PUMP, so the two tie.
      const createKinds = async (topic: string) => {
        const entry = await createEntry({
          topic,
          fields: [nsTime(), createField("fault", "integer")],
          match: { type: "present", pointer: "/fault" },
        });
        await addMessage(
          entry,
          `${topic} temperature`,
          [nsTime(), createField("temperature", "float")],
          { type: "present", pointer: "/temperature" },
        );
        return entry;
      };
      const x = await createKinds("plant/x");
      const y = await createKinds("plant/y");
      // The task reads home most, and no message of home fits PUMP.
      const home = await createEntry({
        topic: TOPIC,
        fields: [createField("level", "string")],
      });
      const { dev, draft } = await renderRead({
        entries: [x, y, home, { ...home, key: uuid.create(), topic: "plant/z" }],
      });
      const [xICD, yICD] = await client.icds.retrieve([x.icd, y.icd]);
      const dialog = await openPump(
        dev.rack,
        createShape("/fault", "integer", 11),
        createShape("/temperature", "float", 44),
      );
      const FAULT = selectOf("Messages that have /fault");
      const TEMPERATURE = selectOf("Messages that have /temperature");
      expect(await dialog.findAllByText("Fits 2 messages")).toHaveLength(2);
      await pickMessage(FAULT, `plant/y of ${yICD.name}`);
      await pickMessage(TEMPERATURE, `plant/x temperature of ${xICD.name}`);
      await dialog.findByText("Moved with Messages that have /temperature");
      expect(screen.getByRole("button", { name: FAULT }).textContent).toBe(
        `plant/x of ${xICD.name}`,
      );
      fireEvent.click(dialog.getByRole("checkbox", { name: "Record fault" }));
      fireEvent.click(dialog.getByRole("checkbox", { name: "Record temperature" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const pump = await retrievePump(draft.key);
      expect(pump.icd).toBe(x.icd);
      expect(pump.messages.map(({ message }) => message).sort()).toEqual(
        x.messages.map(({ message }) => message).sort(),
      );
    });

    it("should keep the add on for a held message that holds each picked value, and turn it off for one that lacks a value, when the user cannot update its ICD", async () => {
      const { entry } = await createHeld();
      const { dev } = await renderRead({
        entries: [entry],
        as: await createICDReaderClient(client),
      });
      const ic = await client.icds.retrieve({ key: entry.icd });
      const dialog = await openPump(
        dev.rack,
        createPumpShape("temperature", "pressure"),
      );
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record temperature" }),
      );
      const add1 = dialog.getByRole("button", { name: "Add 1 field" });
      await screen.findByRole("button", { name: SELECT });
      expect(add1.getAttribute("aria-disabled")).toBeNull();
      fireEvent.click(dialog.getByRole("checkbox", { name: "Record pressure" }));
      const add2 = dialog.getByRole("button", { name: "Add 2 fields" });
      await waitFor(() => expect(add2.getAttribute("aria-disabled")).toBe("true"));
      fireEvent.pointerOver(add2, { pointerType: "mouse" });
      expect((await screen.findByRole("tooltip")).textContent).toBe(
        `Adds to ${TOPIC} of ${ic.name}, which you cannot edit`,
      );
    });

    describe("a stored message of an ICD that no entry reads", () => {
      interface ElsewhereParams {
        entries?: MQTT.Task.ReadEntry[];
        /** The client that renders the task. */
        as?: Synnax;
      }

      /**
       * Renders a task with entries, while the device stores channels at PUMP for twin,
       * a message of another ICD that holds a time and a temperature. Deletes the task
       * and that ICD after the test.
       */
      const renderElsewhere = async ({ entries = [], as }: ElsewhereParams = {}) => {
        const time = createTimeField();
        const twin: icd.Message = {
          key: uuid.create(),
          name: "twin",
          payload: {
            format: "json",
            fields: [time, createField("temperature", "float")],
          },
        };
        const elsewhere = await client.icds.create({
          name: uniqueName("elsewhere"),
          messages: [twin],
        });
        const rendered = await renderRead({
          entries,
          as,
          properties: {
            read: { [`${PUMP}#${twin.key}`]: { index: 0, channels: {} } },
          },
        });
        // The Core deletes no ICD that a task uses.
        onTestFinished(async () => {
          await client.tasks.delete(rendered.draft.key);
          await client.icds.delete(elsewhere.key);
        });
        return { ...rendered, time, twin, elsewhere };
      };

      /** Waits until the message select of PUMP shows twin of elsewhere. */
      const findTwin = async (elsewhere: icd.ICD) =>
        await waitFor(() =>
          expect(screen.getByRole("button", { name: SELECT }).textContent).toBe(
            `twin of ${elsewhere.name}`,
          ),
        );

      it("should read a stored message of an ICD that no entry reads", async () => {
        const { entry } = await createHeld();
        const { dev, draft, time, twin, elsewhere } = await renderElsewhere({
          entries: [entry],
        });
        const dialog = await openPump(dev.rack, createPumpShape("temperature"));
        await findTwin(elsewhere);
        fireEvent.click(dialog.getByRole("checkbox", { name: "Record temperature" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        const pump = await retrievePump(draft.key);
        expect(pump.icd).toBe(elsewhere.key);
        expect(pump.messages).toHaveLength(1);
        expect(pump.messages[0]).toMatchObject({ message: twin.key, index: time.key });
        expect((await client.icds.retrieve({ key: elsewhere.key })).messages).toEqual([
          twin,
        ]);
        expect((await client.icds.retrieve({ key: entry.icd })).messages).toHaveLength(
          1,
        );
      });

      it("should add a field to a stored message of an ICD that no entry reads", async () => {
        const { entry } = await createHeld();
        const { dev, draft, elsewhere } = await renderElsewhere({ entries: [entry] });
        const dialog = await openPump(
          dev.rack,
          createPumpShape("temperature", "pressure"),
        );
        await findTwin(elsewhere);
        fireEvent.click(dialog.getByRole("checkbox", { name: "Record temperature" }));
        fireEvent.click(dialog.getByRole("checkbox", { name: "Record pressure" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
        const pump = await retrievePump(draft.key);
        const fields = await waitFor(async () => {
          const next = await retrieveFields(elsewhere.key);
          expect(next.map(({ pointer }) => pointer)).toEqual([
            "/time",
            "/temperature",
            "/pressure",
          ]);
          return next;
        });
        expect(pump.messages[0].bindings.map(({ field }) => field)).toEqual(
          fields.map(({ key }) => key),
        );
      });

      it("should add to a found ICD with no new ICD when the task reads no entries", async () => {
        // The Core refuses this client a new ICD, so the add works only if it makes
        // none.
        const fresh = await createICDClient(client, ["retrieve", "update"]);
        const { dev, draft, twin, elsewhere } = await renderElsewhere({ as: fresh });
        const dialog = await openPump(
          dev.rack,
          createPumpShape("temperature", "pressure"),
        );
        await findTwin(elsewhere);
        fireEvent.click(dialog.getByRole("checkbox", { name: "Record temperature" }));
        fireEvent.click(dialog.getByRole("checkbox", { name: "Record pressure" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
        const pump = await retrievePump(draft.key);
        expect(pump.icd).toBe(elsewhere.key);
        expect(pump.messages.map(({ message }) => message)).toEqual([twin.key]);
      });

      it("should make a new ICD and add to a found ICD in one batch when the task reads no entries", async () => {
        const { dev, draft, twin, elsewhere } = await renderElsewhere();
        const scanner = await openScanner(client, dev.rack);
        const dialog = await openAddData();
        const kiln = { fields: [createValue("pressure")], count: 1 };
        await scanner.answer({
          data: {
            topics: [
              {
                topic: PUMP,
                payload: "{}",
                shapes: [createPumpShape("temperature", "pressure")],
                retained: true,
              },
              { topic: "plant/kiln", payload: "{}", shapes: [kiln], retained: true },
            ],
            truncated: false,
          },
        });
        fireEvent.click(await dialog.findByRole("checkbox", { name: "Pick pump" }));
        fireEvent.click(dialog.getByRole("checkbox", { name: "Pick kiln" }));
        fireEvent.click(dialog.getByText("pump"));
        await findTwin(elsewhere);
        // A second batch could fail after the first made the new ICD.
        const send = vi.spyOn(client.batch, "send");
        onTestFinished(() => send.mockRestore());
        fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
        const pump = await retrievePump(draft.key);
        expect(pump.icd).toBe(elsewhere.key);
        expect(pump.messages.map(({ message }) => message)).toEqual([twin.key]);
        const entries = (await retrieveEntries(draft.key)).map(plainOf);
        const added = entries.find(({ topic }) => topic === "plant/kiln");
        assertDefined(added);
        expect(added.icd).not.toBe(elsewhere.key);
        expect(send).toHaveBeenCalledTimes(1);
      });

      it("should link a new enumeration, named after a found ICD, from a field with labels that the ICD gains", async () => {
        const { dev, draft, elsewhere } = await renderElsewhere();
        const shape = createPumpShape("temperature");
        const state = {
          pointer: "/state",
          type: "string",
          sample: '"OFF"',
          kind: "string",
          enumLabels: ["OFF", "ON"],
          optional: false,
        };
        const dialog = await openPump(dev.rack, {
          ...shape,
          fields: [...shape.fields, state],
        });
        await findTwin(elsewhere);
        fireEvent.click(dialog.getByRole("checkbox", { name: "Record state" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        await retrievePump(draft.key);
        expect(await retrieveStoredStates(elsewhere.key, "/state")).toEqual({
          name: `${elsewhere.name}: state`,
          entries: [
            { name: "OFF", value: 0, words: ["OFF"] },
            { name: "ON", value: 1, words: ["ON"] },
          ],
        });
      });

      describe("searching the ICDs", () => {
        // The query of the list that the dialog searches.
        const LIST = { limit: PAGE_SIZE };
        // A full first page of ICDs that the Core lists before random ones.
        let firstPage: icd.ICD[] = [];
        beforeAll(async () => {
          firstPage = await client.icds.create(
            Array.from({ length: PAGE_SIZE }, () => ({
              key: createFirstKey(),
              name: uniqueName("first"),
              messages: [],
            })),
          );
        });
        afterAll(async () => await client.icds.delete(firstPage.map(({ key }) => key)));

        /** @returns a new client, whose list of ICDs starts empty, and that list. */
        const createFresh = () => {
          const fresh = createTestClient();
          onTestFinished(async () => await fresh.close());
          return { fresh, list: fresh.icds.watch(LIST) };
        };

        /**
         * Holds each read of a page after the first of list until release.
         * @returns release.
         */
        const holdMore = (list: ReturnType<Synnax["icds"]["watch"]>) => {
          const read = list.more.bind(list);
          let release = () => {};
          const gate = new Promise<void>((resolve) => {
            release = resolve;
          });
          onTestFinished(() => release());
          vi.spyOn(list, "more").mockImplementation(async (size) => {
            await gate;
            return await read(size);
          });
          return release;
        };

        it("should search the ICDs only while Add data is open", async () => {
          const { fresh, list } = createFresh();
          const retrieve = vi.spyOn(list, "retrieve");
          const more = vi.spyOn(list, "more");
          const { entry } = await createHeld();
          const { dev, elsewhere } = await renderElsewhere({
            entries: [entry],
            as: fresh,
          });
          await screen.findByRole("treeitem", { name: new RegExp(`JSON.*${TOPIC}`) });
          expect(retrieve).not.toHaveBeenCalled();
          await openPump(dev.rack, createPumpShape("temperature"));
          await findTwin(elsewhere);
          expect(more).toHaveBeenCalled();
        });

        it("should not search for a stored message that an open ICD holds", async () => {
          const { fresh, list } = createFresh();
          const more = vi.spyOn(list, "more");
          const { entry } = await createHeld();
          const { dev } = await renderRead({
            entries: [entry],
            as: fresh,
            properties: {
              read: {
                [`${PUMP}#${entry.messages[0].message}`]: { index: 0, channels: {} },
              },
            },
          });
          const ic = await client.icds.retrieve({ key: entry.icd });
          await openPump(dev.rack, createPumpShape("temperature"));
          await waitFor(() =>
            expect(screen.getByRole("button", { name: SELECT }).textContent).toBe(
              `${TOPIC} of ${ic.name}`,
            ),
          );
          expect(more).not.toHaveBeenCalled();
        });

        it("should wait for a search to finish before it adds", async () => {
          const { fresh, list } = createFresh();
          const release = holdMore(list);
          const { entry } = await createHeld();
          const { dev, draft, twin, elsewhere } = await renderElsewhere({
            entries: [entry],
            as: fresh,
          });
          const dialog = await openPump(dev.rack, createPumpShape("temperature"));
          await dialog.findByText(ICD.Reuse.SEARCHING);
          fireEvent.click(dialog.getByRole("checkbox", { name: "Record temperature" }));
          fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
          expect(screen.getByRole("button", { name: "Add 1 field" })).toBeDefined();
          expect(await retrieveEntries(draft.key)).toHaveLength(1);
          release();
          const pump = await retrievePump(draft.key);
          expect(pump.icd).toBe(elsewhere.key);
          expect(pump.messages.map(({ message }) => message)).toEqual([twin.key]);
        });

        it("should refuse a held add once the search finds an ICD that the user cannot update", async () => {
          const reader = await createICDReaderClient(client);
          const release = holdMore(reader.icds.watch(LIST));
          const { dev, draft, elsewhere } = await renderElsewhere({ as: reader });
          const dialog = await openPump(
            dev.rack,
            createPumpShape("temperature", "pressure"),
          );
          await dialog.findByText(ICD.Reuse.SEARCHING);
          fireEvent.click(dialog.getByRole("checkbox", { name: "Record temperature" }));
          fireEvent.click(dialog.getByRole("checkbox", { name: "Record pressure" }));
          fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
          release();
          await waitFor(() =>
            expect(dialog.queryByText(ICD.Reuse.SEARCHING)).toBeNull(),
          );
          await act(async () => {});
          const add = dialog.getByRole("button", { name: "Add 2 fields" });
          expect(add.getAttribute("aria-disabled")).toBe("true");
          fireEvent.pointerOver(add, { pointerType: "mouse" });
          expect((await screen.findByRole("tooltip")).textContent).toBe(
            `Adds to twin of ${elsewhere.name}, which you cannot edit`,
          );
          expect(await retrieveEntries(draft.key)).toHaveLength(0);
          expect(
            (await retrieveFields(elsewhere.key)).map(({ pointer }) => pointer),
          ).toEqual(["/time", "/temperature"]);
        });

        it("should not wait for the search of a topic that the add does not use", async () => {
          const { fresh, list } = createFresh();
          holdMore(list);
          const { entry } = await createHeld();
          const { dev, draft } = await renderElsewhere({
            entries: [entry],
            as: fresh,
          });
          const scanner = await openScanner(client, dev.rack);
          const dialog = await openAddData();
          const kiln = { fields: [createValue("pressure")], count: 1 };
          await scanner.answer({
            data: {
              topics: [
                {
                  topic: PUMP,
                  payload: "{}",
                  shapes: [createPumpShape("temperature")],
                  retained: true,
                },
                { topic: "plant/kiln", payload: "{}", shapes: [kiln], retained: true },
              ],
              truncated: false,
            },
          });
          fireEvent.click(await dialog.findByRole("checkbox", { name: "Pick kiln" }));
          await dialog.findByText("1 value from 1 topic selected");
          fireEvent.click(dialog.getByText("pump"));
          await dialog.findByText(ICD.Reuse.SEARCHING);
          fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
          await waitFor(async () =>
            expect(
              (await retrieveEntries(draft.key)).map((e) => plainOf(e).topic),
            ).toEqual([TOPIC, "plant/kiln"]),
          );
        });
      });
    });

    describe("defaults", () => {
      const createOptional = (name: string) => ({
        ...createValue(name),
        optional: true,
      });

      type Dialog = Awaited<ReturnType<typeof openPump>>;

      /** Types text in the Default input of the value named name. */
      const typeDefault = async (dialog: Dialog, name: string, text: string) =>
        fireEvent.change(
          await dialog.findByRole("textbox", { name: `Default of ${name}` }),
          { target: { value: text } },
        );

      /** @returns the default of the field at pointer of the first message of key. */
      const heldDefaultOf = async (key: icd.Key, pointer: string) =>
        await waitFor(async () => {
          const field = (await retrieveFields(key)).find((f) => f.pointer === pointer);
          if (field == null) throw new Error(`No field is at ${pointer}`);
          return field.default;
        });

      /** @returns the default of the field at pointer of the message PUMP reads. */
      const pumpDefaultOf = async (task: string, pointer: string) =>
        await waitFor(async () => {
          const pump = await retrievePump(task);
          const { messages } = await client.icds.retrieve({ key: pump.icd });
          const read = messages.find(({ key }) => key === pump.messages[0].message);
          const field = ICD.jsonFields(read).find((f) => f.pointer === pointer);
          if (field == null) throw new Error(`No field is at ${pointer}`);
          return field.default;
        });

      it("should append a field that the reused message lacks with the default of its Default input", async () => {
        const { entry } = await createHeld();
        const { dev } = await renderRead({ entries: [entry] });
        const dialog = await openPump(
          dev.rack,
          createPumpShape("temperature", "pressure"),
        );
        fireEvent.click(
          await dialog.findByRole("checkbox", { name: "Record temperature" }),
        );
        fireEvent.click(dialog.getByRole("checkbox", { name: "Record pressure" }));
        await typeDefault(dialog, "pressure", "0.5");
        fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
        expect(await heldDefaultOf(entry.icd, "/pressure")).toBe(0.5);
      });

      it("should give no Default input to a field that the reused message holds", async () => {
        // A held field that some messages lack fits only with a default.
        const time = createTimeField();
        const temperature = icd.jsonFieldZ.parse({
          ...createField("temperature", "float"),
          default: 1,
        });
        const entry = await createEntry({
          fields: [time, temperature],
          index: time.key,
        });
        const { dev } = await renderRead({ entries: [entry] });
        const dialog = await openPump(dev.rack, {
          fields: [TIME, createOptional("temperature"), createValue("pressure")],
          index: "/time",
          count: 1,
        });
        await dialog.findByText("Missing from some messages");
        fireEvent.click(
          await dialog.findByRole("checkbox", { name: "Record temperature" }),
        );
        fireEvent.click(dialog.getByRole("checkbox", { name: "Record pressure" }));
        await dialog.findByRole("textbox", { name: "Default of pressure" });
        expect(
          dialog.queryByRole("textbox", { name: "Default of temperature" }),
        ).toBeNull();
      });

      it("should give no Default input to the timestamp that a reused message gains", async () => {
        const entry = await createEntry({
          fields: [createField("temperature", "float")],
        });
        const { dev } = await renderRead({ entries: [entry] });
        const dialog = await openPump(
          dev.rack,
          createPumpShape("temperature", "pressure"),
        );
        fireEvent.click(
          await dialog.findByRole("checkbox", { name: "Record pressure" }),
        );
        await dialog.findByRole("textbox", { name: "Default of pressure" });
        expect(dialog.queryByRole("textbox", { name: "Default of time" })).toBeNull();
      });

      it("should give an optional field of a new message the default of its Default input, and no input to a field that every message holds", async () => {
        const { dev, draft } = await renderRead();
        const dialog = await openPump(dev.rack, {
          fields: [TIME, createOptional("flow"), createValue("speed")],
          index: "/time",
          count: 1,
        });
        await dialog.findByText("Missing from some messages");
        fireEvent.click(await dialog.findByRole("checkbox", { name: "Record flow" }));
        fireEvent.click(dialog.getByRole("checkbox", { name: "Record speed" }));
        await typeDefault(dialog, "flow", "2");
        expect(dialog.queryByRole("textbox", { name: "Default of speed" })).toBeNull();
        fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
        expect(await pumpDefaultOf(draft.key, "/flow")).toBe(2);
      });

      it("should refuse an add while a Default input spells no default, and focus it in its topic", async () => {
        const { dev, draft } = await renderRead();
        const scanner = await openScanner(client, dev.rack);
        const dialog = await openAddData();
        const pump = {
          fields: [TIME, createOptional("flow")],
          index: "/time",
          count: 1,
        };
        await scanner.answer({
          data: {
            topics: [
              { topic: PUMP, payload: "{}", shapes: [pump], retained: true },
              {
                topic: "plant/kiln",
                payload: "{}",
                shapes: [{ fields: [createValue("level")], count: 1 }],
                retained: true,
              },
            ],
            truncated: false,
          },
        });
        fireEvent.click(await dialog.findByRole("checkbox", { name: "Record flow" }));
        await typeDefault(dialog, "flow", "fast");
        fireEvent.click(dialog.getByRole("checkbox", { name: "Pick kiln" }));
        fireEvent.click(dialog.getByText("kiln"));
        await dialog.findByRole("checkbox", { name: "Record level" });
        fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
        const input = await dialog.findByRole("textbox", { name: "Default of flow" });
        await waitFor(() => expect(document.activeElement).toBe(input));
        await typeDefault(dialog, "flow", "2");
        fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
        expect(await pumpDefaultOf(draft.key, "/flow")).toBe(2);
      });

      it("should clear a search that hides the topic of a refused Default input", async () => {
        const { dev } = await renderRead();
        const scanner = await openScanner(client, dev.rack);
        const dialog = await openAddData();
        const pump = {
          fields: [TIME, createOptional("flow")],
          index: "/time",
          count: 1,
        };
        await scanner.answer({
          data: {
            topics: [
              { topic: PUMP, payload: "{}", shapes: [pump], retained: true },
              {
                topic: "plant/kiln",
                payload: "{}",
                shapes: [{ fields: [createValue("level")], count: 1 }],
                retained: true,
              },
            ],
            truncated: false,
          },
        });
        fireEvent.click(await dialog.findByRole("checkbox", { name: "Record flow" }));
        await typeDefault(dialog, "flow", "fast");
        fireEvent.click(dialog.getByRole("checkbox", { name: "Pick kiln" }));
        const search = dialog.getByPlaceholderText<HTMLInputElement>("Search topics");
        fireEvent.change(search, { target: { value: "kiln" } });
        await waitFor(() => expect(dialog.queryByText("pump")).toBeNull());
        fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
        const input = await dialog.findByRole("textbox", { name: "Default of flow" });
        await waitFor(() => expect(document.activeElement).toBe(input));
        expect(search.value).toBe("");
        expect(dialog.getByText("pump")).toBeTruthy();
      });

      it("should give an optional field that extends a held message the default of its Default input", async () => {
        const { entry } = await createHeld();
        const { dev } = await renderRead({ entries: [entry] });
        const scanner = await openScanner(client, dev.rack);
        const dialog = await openAddData();
        const shape = {
          fields: [TIME, createValue("temperature"), createOptional("flow")],
          index: "/time",
          count: 1,
        };
        await scanner.answer({
          data: {
            topics: [{ topic: TOPIC, payload: "{}", shapes: [shape], retained: true }],
            truncated: false,
          },
        });
        fireEvent.click(await dialog.findByRole("checkbox", { name: "Record flow" }));
        await typeDefault(dialog, "flow", "3");
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        expect(await heldDefaultOf(entry.icd, "/flow")).toBe(3);
      });

      it("should give one Default input to a field that two topics add to one message", async () => {
        const { entry } = await createHeld();
        const { dev } = await renderRead({ entries: [entry] });
        const scanner = await openScanner(client, dev.rack);
        const dialog = await openAddData();
        const shapes = [createPumpShape("temperature", "pressure")];
        await scanner.answer({
          data: {
            topics: [PUMP, "plant/kiln"].map((topic) => ({
              topic,
              payload: "{}",
              shapes,
              retained: true,
            })),
            truncated: false,
          },
        });
        fireEvent.click(await dialog.findByRole("checkbox", { name: "Pick pump" }));
        fireEvent.click(dialog.getByRole("checkbox", { name: "Pick kiln" }));
        await dialog.findByText("4 values from 2 topics selected");
        await dialog.findByText(`Adds to ${TOPIC}`);
        expect(
          dialog.queryByRole("textbox", { name: "Default of pressure" }),
        ).toBeNull();
        fireEvent.click(dialog.getByText("pump"));
        await dialog.findByRole("textbox", { name: "Default of pressure" });
      });
    });
  });

  describe("an ICD that the user cannot edit", () => {
    /** Renders a task that reads TOPIC, as a user who can only read ICDs. */
    const renderLocked = async () => {
      const result = await renderRead({
        fields: [createField("temperature", "float")],
        as: await createICDReaderClient(client),
      });
      const entry = plainOf((await retrieveEntries(result.draft.key))[0]);
      return { ...result, ic: await client.icds.retrieve(entry.icd) };
    };

    /** Opens Add data on a broker where the topic publishes the number at /name. */
    const openOnTopic = async (rackKey: rack.Key, topic: string, name: string) => {
      const scanner = await openScanner(client, rackKey);
      const dialog = await openAddData();
      const scanned = {
        topic,
        payload: `{"${name}": 1}`,
        shapes: [
          {
            fields: [
              {
                pointer: `/${name}`,
                type: "number",
                kind: "float",
                sample: "1",
                enumLabels: [],
                optional: false,
              },
            ],
            count: 1,
          },
        ],
        retained: true,
      };
      await scanner.answer({ data: { topics: [scanned], truncated: false } });
      fireEvent.click(await dialog.findByRole("checkbox", { name: `Record ${name}` }));
      return dialog;
    };

    /** Checks that the button is off and says why, then clicks it. */
    const expectRefused = async (button: HTMLElement, reason: string) => {
      expect(button.getAttribute("aria-disabled")).toBe("true");
      fireEvent.pointerOver(button, { pointerType: "mouse" });
      expect((await screen.findByRole("tooltip")).textContent).toBe(reason);
      fireEvent.click(button);
    };

    const expectUnchanged = async (taskKey: string, ic: icd.ICD) => {
      expect(await retrieveEntries(taskKey)).toHaveLength(1);
      expect((await client.icds.retrieve(ic.key)).messages).toEqual(ic.messages);
    };

    it("should turn off adding a topic by name", async () => {
      const { draft, ic } = await renderLocked();
      const dialog = await openAddData();
      await expectRefused(
        dialog.getByRole("button", { name: "Add a topic by name" }),
        `New messages go to ${ic.name}, which you cannot edit`,
      );
      await expectUnchanged(draft.key, ic);
    });

    it("should leave adding a topic that the task reads by name on, since it adds no fields", async () => {
      await renderLocked();
      const dialog = await openAddData();
      fireEvent.change(dialog.getByPlaceholderText("Search topics"), {
        target: { value: TOPIC },
      });
      const add = await dialog.findByRole("button", {
        name: `Add “${TOPIC}” as a topic`,
      });
      expect(add.getAttribute("aria-disabled")).not.toBe("true");
    });

    it("should turn off adding the values of a topic that the task does not read", async () => {
      const { draft, dev, ic } = await renderLocked();
      const dialog = await openOnTopic(dev.rack, "plant/kiln", "pressure");
      await expectRefused(
        dialog.getByRole("button", { name: "Add 1 field" }),
        `New messages go to ${ic.name}, which you cannot edit`,
      );
      await expectUnchanged(draft.key, ic);
    });

    it("should turn off adding values to the message of a topic that the task reads", async () => {
      const { draft, dev, ic } = await renderLocked();
      const dialog = await openOnTopic(dev.rack, TOPIC, "pressure");
      await expectRefused(
        dialog.getByRole("button", { name: "Add 1 field" }),
        `Adds to ${ic.messages[0].name} of ${ic.name}, which you cannot edit`,
      );
      await expectUnchanged(draft.key, ic);
    });

    it("should turn off adding a tag by name while a picked value needs a new message", async () => {
      const { draft, dev, ic } = await renderLocked();
      const dialog = await openOnTopic(dev.rack, "plant/kiln", "pressure");
      fireEvent.click(dialog.getByRole("button", { name: "Sparkplug B" }));
      await expectRefused(
        await dialog.findByRole("button", { name: "Add a tag by name" }),
        `New messages go to ${ic.name}, which you cannot edit`,
      );
      await expectUnchanged(draft.key, ic);
    });

    it("should add a tag by name, since a tag needs no ICD", async () => {
      const { draft, ic } = await renderLocked();
      const dialog = await openAddData();
      fireEvent.click(dialog.getByRole("button", { name: "Sparkplug B" }));
      fireEvent.click(await dialog.findByRole("button", { name: "Add a tag by name" }));
      await waitFor(async () =>
        expect(await retrieveEntries(draft.key)).toMatchObject([
          { type: "plain" },
          { type: "sparkplug" },
        ]),
      );
      expect((await client.icds.retrieve(ic.key)).messages).toEqual(ic.messages);
    });
  });

  it("should draw the topic names of the Add data tree in Inter", async () => {
    const { dev } = await renderRead();
    const scanner = await openScanner(client, dev.rack);
    const dialog = await openAddData();
    const scanned = {
      topic: TOPIC,
      payload: '{"temperature": 1}',
      shapes: [
        {
          fields: [
            {
              pointer: "/temperature",
              type: "number",
              kind: "float",
              sample: "1",
              enumLabels: [],
              optional: false,
            },
          ],
          count: 1,
        },
      ],
      retained: true,
    };
    await scanner.answer({ data: { topics: [scanned], truncated: false } });
    expect(treatment(await dialog.findByText("plant"))).toBe("prose");
  });

  it("should open one Add data dialog for a double click", async () => {
    await renderRead();
    const button = await findListButton("Add data");
    fireEvent.click(button);
    fireEvent.click(button);
    await screen.findByRole("dialog");
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
  });

  it("should open Add data from the empty details pane", async () => {
    await renderRead();
    fireEvent.click(await findDetailsButton("Add data"));
    await screen.findByRole("dialog");
  });

  it("should offer no add in the empty details pane while it cannot bind", async () => {
    const missing = 2 ** 31 - 1;
    await renderRead({
      properties: { read: { stored: { index: 0, channels: { "/x": missing } } } },
    });
    const details = await findDetailsPane();
    await within(details).findByText("No entry selected");
    expect(within(details).queryByRole("button", { name: "Add data" })).toBeNull();
  });

  it("should offer no add in the empty details pane of a preview", async () => {
    await renderRead({ as: await createTestClientWithRole(client, "Viewer") });
    const details = await findDetailsPane();
    await within(details).findByText("No entry selected");
    expect(within(details).queryByRole("button", { name: "Add data" })).toBeNull();
  });

  it("should focus the tree on the entry that an add selects", async () => {
    const { dev } = await renderRead();
    await addFields(dev.rack, TOPIC, "temperature");
    const item = await screen.findByRole("treeitem", {
      name: new RegExp(`JSON.*${TOPIC}`),
    });
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("tree")));
    expect(item.getAttribute("aria-selected")).toBe("true");
  });

  it("should name a new ICD after the device while the task has no name", async () => {
    const { dev, draft } = await renderRead();
    const name = await screen.findByLabelText("Name");
    fireEvent.change(name, { target: { value: "" } });
    fireEvent.blur(name);
    await addFields(dev.rack, TOPIC, "temperature");
    const [entry] = await waitFor(async () => {
      const entries = await retrieveEntries(draft.key);
      expect(entries).toHaveLength(1);
      return entries;
    });
    expect((await client.icds.retrieve(plainOf(entry).icd)).name).toBe(dev.name);
  });

  it("should show the format of a field from the ICD of its entry", async () => {
    const kiln = await createEntry({
      topic: "plant/kiln",
      fields: [createField("pressure", "float")],
    });
    await renderRead({
      fields: [createField("temperature", "float")],
      entries: [kiln],
    });
    await selectField("temperature");
    await screen.findByDisplayValue("/temperature");
    await selectField("pressure");
    await screen.findByDisplayValue("/pressure");
    expect(screen.queryByDisplayValue("/temperature")).toBeNull();
  });

  it("should add a field to the message of a topic, read it, and select it", async () => {
    const temperature = createField("temperature", "float");
    const { draft } = await renderRead({ fields: [temperature] });
    fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*plant\/oven/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
    await screen.findByDisplayValue("Field 2");
    const { icd: icdKey, messages } = plainOf((await retrieveEntries(draft.key))[0]);
    await waitFor(async () =>
      expect((await client.icds.retrieve(icdKey)).messages[0].payload).toMatchObject({
        fields: [{ key: temperature.key }, { name: "Field 2", pointer: "/field_2" }],
      }),
    );
    const [, added] = jsonFieldsOf(await client.icds.retrieve(icdKey));
    await waitFor(async () =>
      expect(await retrieveBindings(draft.key)).toEqual([
        messages[0].bindings[0],
        { field: added.key, channel: 0 },
      ]),
    );
  });

  it("should delete a field from the ICD and from each topic that reads it", async () => {
    const temperature = createField("temperature", "float");
    const pressure = createField("pressure", "float");
    const first = await createEntry({ fields: [temperature, pressure] });
    const second = mqtt.plainReadEntryZ.parse({
      ...first,
      key: uuid.create(),
      topic: `${TOPIC}/2`,
    });
    const { draft } = await renderRead({ entries: [first, second] });
    const [item] = await screen.findAllByRole("treeitem", { name: /^pressure/ });
    fireEvent.contextMenu(item);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete from ICD" }));
    fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
    await waitFor(async () =>
      expect(
        jsonFieldsOf(await client.icds.retrieve(first.icd)).map(({ key }) => key),
      ).toEqual([temperature.key]),
    );
    expect(screen.queryByRole("treeitem", { name: /^pressure/ })).toBeNull();
    await waitFor(async () => {
      const entries = (await retrieveEntries(draft.key)).map(plainOf);
      const reads = entries.map(({ messages: [m] }) => m.bindings.map((b) => b.field));
      expect(reads).toEqual([[temperature.key], [temperature.key]]);
    });
  });

  it("should clear the index of a topic whose index field is deleted", async () => {
    const time = createTimeField();
    const temperature = createField("temperature", "float");
    const first = await createEntry({ fields: [time, temperature] });
    const second = mqtt.plainReadEntryZ.parse({
      ...first,
      key: uuid.create(),
      topic: `${TOPIC}/2`,
      messages: [{ ...first.messages[0], index: time.key }],
    });
    const { draft } = await renderRead({ entries: [first, second] });
    const [item] = await screen.findAllByRole("treeitem", { name: /^time/ });
    fireEvent.contextMenu(item);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete from ICD" }));
    fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
    await waitFor(async () => {
      const [, indexed] = (await retrieveEntries(draft.key)).map(plainOf);
      expect(indexed.messages[0].index).toBeUndefined();
      expect(indexed.messages[0].bindings.map(({ field }) => field)).toEqual([
        temperature.key,
      ]);
    });
  });

  it("should let the user read the arrival time when the index field stops being a timestamp", async () => {
    const time = createTimeField();
    const temperature = createField("temperature", "float");
    const entry = await createEntry({ fields: [time, temperature], index: time.key });
    const { draft } = await renderRead({ entries: [entry] });
    await screen.findByRole("button", { name: "Payload value" });
    await retype(client, messageOf(entry), time, "float");
    await screen.findByText(
      "The field time is no longer a timestamp, so it cannot be the index.",
    );
    fireEvent.click(screen.getByRole("button", { name: "Arrival time" }));
    await waitFor(async () => {
      const [read] = plainOf((await retrieveEntries(draft.key))[0]).messages;
      expect(read.index).toBeUndefined();
      expect(read.bindings.map(({ field }) => field)).toEqual([temperature.key]);
    });
  });

  it("should store the default and mapping set in the details of a field", async () => {
    const { draft } = await renderRead({ fields: [createField("state", "string")] });
    await selectField("state");
    fireEvent.click(await screen.findByRole("checkbox", { name: "Optional" }));
    fireEvent.click(await screen.findByRole("button", { name: "Add mapping" }));
    for (const [label, value] of [
      ["Label 1", "RUN"],
      ["Value 1", "running"],
    ]) {
      const input = await screen.findByLabelText(label);
      fireEvent.change(input, { target: { value } });
      fireEvent.blur(input);
    }
    const { icd: icdKey } = plainOf((await retrieveEntries(draft.key))[0]);
    await waitFor(async () =>
      expect(jsonFieldsOf(await client.icds.retrieve(icdKey))[0]).toMatchObject({
        default: "",
        enumValues: [{ label: "RUN", value: "running" }],
      }),
    );
  });

  it("should show float64 as the default data type of a scaled field", async () => {
    await renderRead({ fields: [createField("count", "integer")] });
    await selectField("count");
    await screen.findByText("int64");
    const scale = await screen.findByLabelText("Scale");
    // A read multiplies, as the label says, so only a write field explains its scale.
    expect(screen.queryByText("The task sends (value − offset) ÷ scale.")).toBeNull();
    fireEvent.change(scale, { target: { value: "0.5" } });
    fireEvent.blur(scale);
    await screen.findByText("float64");
    fireEvent.click(await findDialogTriggerByText("float64"));
    const dialogs = await screen.findAllByRole("dialog");
    const options = within(dialogs[dialogs.length - 1]);
    expect(options.getByText("float32")).toBeTruthy();
    expect(options.queryByText("int64")).toBeNull();
  });

  it.each([
    [
      "timestamp",
      createTimeField(),
      { type: "constant", value: TimeStamp.ZERO },
      "Now",
    ],
    [
      "UUID",
      createField("station", "uuid"),
      { type: "constant", value: uuid.ZERO },
      "Random",
    ],
  ] as const)(
    "should give an optional %s field a constant zero default in its details",
    async (_, field, zero, generated) => {
      const { draft } = await renderRead({
        fields: [field],
        bound: { [field.key]: 0 },
      });
      await selectField(field.name);
      fireEvent.click(await screen.findByRole("checkbox", { name: "Optional" }));
      const { icd: icdKey } = plainOf((await retrieveEntries(draft.key))[0]);
      await waitFor(async () =>
        expect(jsonFieldsOf(await client.icds.retrieve(icdKey))[0]).toMatchObject({
          default: zero,
        }),
      );
      expect(await screen.findByText("Default")).toBeTruthy();
      // A read ignores a generated default, so its details offer none.
      expect(screen.queryByText(generated)).toBeNull();
    },
  );

  it("should remove the default of a timestamp field in its details", async () => {
    const at = TimeStamp.milliseconds(1_700_000_000_000);
    const time = icd.jsonFieldZ.parse({
      ...createTimeField(),
      default: { type: "constant", value: at },
    });
    const { draft } = await renderRead({ fields: [time], bound: { [time.key]: 0 } });
    await selectField("time");
    expect(await screen.findByRole("button", { name: /2023/ })).toBeTruthy();
    fireEvent.click(await screen.findByRole("checkbox", { name: "Optional" }));
    const { icd: icdKey } = plainOf((await retrieveEntries(draft.key))[0]);
    await waitFor(async () =>
      expect(jsonFieldsOf(await client.icds.retrieve(icdKey))[0]).not.toHaveProperty(
        "default",
      ),
    );
    expect(
      screen.getByRole<HTMLInputElement>("checkbox", { name: "Optional" }).checked,
    ).toBe(false);
    expect(screen.queryByRole("button", { name: /2023/ })).toBeNull();
  });

  it("should add fields to a topic in the ICD of its entry and read them", async () => {
    const kiln = await createEntry({
      topic: "plant/kiln",
      fields: [createField("pressure", "float")],
    });
    const { dev, draft } = await renderRead({
      fields: [createField("temperature", "float")],
      entries: [kiln],
    });
    await screen.findByRole("treeitem", { name: /^temperature/ });
    await addFields(dev.rack, "plant/kiln", "flow");
    await waitFor(async () =>
      expect((await client.icds.retrieve(kiln.icd)).messages).toMatchObject([
        {
          key: kiln.messages[0].message,
          payload: { fields: [{ pointer: "/pressure" }, { pointer: "/flow" }] },
        },
      ]),
    );
    await waitFor(async () =>
      expect(
        plainOf((await retrieveEntries(draft.key))[1]).messages[0].bindings,
      ).toEqual([
        kiln.messages[0].bindings[0],
        { field: expect.any(String), channel: 0 },
      ]),
    );
  });

  it("should link a new enumeration, named after the ICD of its entry, from a field with labels that its topic gains", async () => {
    const kiln = await createEntry({
      topic: "plant/kiln",
      fields: [createField("pressure", "float")],
    });
    const { dev } = await renderRead({
      fields: [createField("temperature", "float")],
      entries: [kiln],
    });
    await screen.findByRole("treeitem", { name: /^temperature/ });
    await addFields(dev.rack, "plant/kiln", { name: "state", labels: ["OFF", "ON"] });
    const { name } = await client.icds.retrieve({ key: kiln.icd });
    await waitFor(async () =>
      expect(await retrieveStoredStates(kiln.icd, "/state")).toEqual({
        name: `${name}: state`,
        entries: [
          { name: "OFF", value: 0, words: ["OFF"] },
          { name: "ON", value: 1, words: ["ON"] },
        ],
      }),
    );
  });

  it("should read a new message for a topic whose message is removed while the add saves", async () => {
    const entry = await createEntry({ fields: [createField("temperature", "float")] });
    const { dev, draft } = await renderRead({ entries: [entry] });
    await screen.findByRole("treeitem", { name: /^temperature/ });
    const { held, release } = holdBatches(client);
    await addFields(dev.rack, TOPIC, { name: "state", labels: ["OFF", "ON"] });
    await waitFor(() => expect(held).toHaveBeenCalled());
    await removeMessage(entry);
    await screen.findByText("Message not found");
    release();
    const [state] = await waitFor(async () => {
      const fields = await retrieveFields(entry.icd);
      expect(fields.map(({ pointer }) => pointer)).toEqual(["/state"]);
      return fields;
    });
    const [message] = (await client.icds.retrieve({ key: entry.icd })).messages;
    await waitFor(async () =>
      expect(plainOf((await retrieveEntries(draft.key))[0]).messages).toEqual([
        expect.objectContaining({
          message: message.key,
          bindings: [expect.objectContaining({ field: state.key })],
        }),
      ]),
    );
  });

  it("should bind no field of a pointer that the message gains while the add saves", async () => {
    const temperature = createField("temperature", "float");
    const entry = await createEntry({ fields: [temperature] });
    const { dev, draft } = await renderRead({ entries: [entry] });
    await screen.findByRole("treeitem", { name: /^temperature/ });
    const { held, release } = holdBatches(client);
    await addFields(dev.rack, TOPIC, { name: "state", labels: ["OFF", "ON"] }, "flow");
    await waitFor(() => expect(held).toHaveBeenCalled());
    const state = createField("state", "integer");
    await client.icds.dispatch(
      entry.icd,
      icd.insert({
        path: ["messages", entry.messages[0].message, "payload", "fields"],
        value: state,
        after: temperature.key,
      }),
    );
    await screen.findByRole("treeitem", { name: /^state/ });
    release();
    const fields = await waitFor(async () => {
      const next = await retrieveFields(entry.icd);
      expect(next.map(({ pointer }) => pointer)).toEqual([
        "/temperature",
        "/state",
        "/flow",
      ]);
      return next;
    });
    expect(fields[1].key).toBe(state.key);
    await waitFor(async () =>
      expect((await retrieveBindings(draft.key)).map(({ field }) => field)).toEqual([
        temperature.key,
        fields[2].key,
      ]),
    );
  });

  it("should index a topic by the time field that its message gains while the add saves", async () => {
    const entry = await createEntry({ fields: [] });
    const { dev, draft } = await renderRead({ entries: [entry] });
    await screen.findByRole("treeitem", { name: /plant\/oven/ });
    const { held, release } = holdBatches(client);
    const scanner = await openScanner(client, dev.rack);
    const dialog = await openAddData();
    const [shape] = TIMED_TOPIC.shapes;
    const state = {
      pointer: "/state",
      type: "string",
      sample: '"OFF"',
      kind: "string",
      enumLabels: ["OFF", "ON"],
      optional: false,
    };
    const topic = {
      ...TIMED_TOPIC,
      shapes: [{ ...shape, fields: [shape.fields[0], state] }],
    };
    await scanner.answer({ data: { topics: [topic], truncated: false } });
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Record state" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(() => expect(held).toHaveBeenCalled());
    const time = createTimeField();
    await client.icds.dispatch(
      entry.icd,
      icd.insert({
        path: ["messages", entry.messages[0].message, "payload", "fields"],
        value: time,
      }),
    );
    await screen.findByRole("treeitem", { name: /^time/ });
    release();
    await waitFor(async () =>
      expect(plainOf((await retrieveEntries(draft.key))[0]).messages[0].index).toBe(
        time.key,
      ),
    );
    expect((await retrieveFields(entry.icd)).map(({ pointer }) => pointer)).toEqual([
      "/time",
      "/state",
    ]);
  });

  it("should number a picked field whose name a field of its message holds", async () => {
    const rate = icd.jsonFieldZ.parse({
      name: "flow",
      pointer: "/rate",
      type: "float",
    });
    const kiln = await createEntry({ topic: "plant/kiln", fields: [rate] });
    const { dev } = await renderRead({
      fields: [createField("temperature", "float")],
      entries: [kiln],
    });
    await screen.findByRole("treeitem", { name: /^temperature/ });
    await addFields(dev.rack, "plant/kiln", "flow");
    await waitFor(async () =>
      expect((await client.icds.retrieve(kiln.icd)).messages).toMatchObject([
        {
          payload: {
            fields: [
              { name: "flow", pointer: "/rate" },
              { name: "flow_2", pointer: "/flow" },
            ],
          },
        },
      ]),
    );
  });

  it("should reuse a channel stored under another message of a topic it adds", async () => {
    const time = await createTimeChannel();
    const flow = await client.channels.create({
      name: uniqueName("flow"),
      dataType: DataType.FLOAT64,
      index: time.key,
    });
    const { dev, draft } = await renderRead({
      fields: [createField("temperature", "float")],
      properties: {
        read: {
          [`plant/kiln#${uuid.create()}`]: {
            index: time.key,
            channels: { "/flow": flow.key },
          },
        },
      },
    });
    await screen.findByRole("treeitem", { name: /^temperature/ });
    await addFields(dev.rack, "plant/kiln", "flow");
    await waitFor(async () =>
      expect(
        plainOf((await retrieveEntries(draft.key))[1]).messages[0].bindings,
      ).toEqual([{ field: expect.any(String), channel: flow.key }]),
    );
  });

  it("should not reuse a channel stored for another message of the topic", async () => {
    const time = await createTimeChannel();
    const flow = await client.channels.create({
      name: uniqueName("flow"),
      dataType: DataType.FLOAT64,
      index: time.key,
    });
    const entry = await createEntry({ fields: [createField("temperature", "float")] });
    const status = await addMessage(entry, "status", [], KIND_MATCH);
    const { dev, draft } = await renderRead({
      entries: [entry],
      properties: {
        read: {
          [`${TOPIC}#${status.key}`]: {
            index: time.key,
            channels: { "/flow": flow.key },
          },
        },
      },
    });
    await screen.findByRole("treeitem", { name: /^temperature/ });
    await addFields(dev.rack, TOPIC, "flow");
    await waitFor(async () =>
      expect((await retrieveBindings(draft.key)).map(({ channel }) => channel)).toEqual(
        [0, 0],
      ),
    );
  });

  it("should show an error for a topic whose message is gone", async () => {
    const entry = await createEntry({ fields: [createField("temperature", "float")] });
    await renderRead({ entries: [entry], beforeRender: () => removeMessage(entry) });
    expect((await screen.findByText("Message not found")).classList).toContain(
      "lyra--status-error",
    );
  });

  it("should mark a topic whose message is gone in the tree with an error", async () => {
    const entry = await createEntry({ fields: [createField("temperature", "float")] });
    await renderRead({ entries: [entry], beforeRender: () => removeMessage(entry) });
    const item = await screen.findByRole("treeitem", { name: /plant\/oven/ });
    const mark = await within(item).findByRole("img", { name: "Message not found" });
    expect(mark.style.color).toBe("var(--pluto-error-z)");
  });

  it("should drop the mark of a topic once its message has a field", async () => {
    const entry = await createEntry({ fields: [] });
    await renderRead({ entries: [entry] });
    const item = await screen.findByRole("treeitem", { name: /plant\/oven/ });
    await within(item).findByRole("img", { name: "Message has no fields" });
    await client.icds.dispatch(
      entry.icd,
      icd.set({
        path: ["messages", entry.messages[0].message, "payload"],
        value: { format: "json", fields: [createField("temperature", "float")] },
      }),
    );
    await waitFor(() =>
      expect(
        within(item).queryByRole("img", { name: "Message has no fields" }),
      ).toBeNull(),
    );
  });

  it("should not offer Add field for a topic whose message is gone", async () => {
    const entry = await createEntry({ fields: [createField("temperature", "float")] });
    await renderRead({ entries: [entry], beforeRender: () => removeMessage(entry) });
    await screen.findByText("Message not found");
    expect(screen.queryByRole("button", { name: "Add field" })).toBeNull();
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /plant\/oven/ }));
    await screen.findByRole("menuitem", { name: "Add message" });
    expect(screen.queryByRole("menuitem", { name: "Add field" })).toBeNull();
  });

  it("should point a topic whose message is gone at a new message", async () => {
    const time = createTimeField();
    const timeCh = await createTimeChannel();
    const entry = await createEntry({
      fields: [time, createField("temperature", "float")],
      index: time.key,
      bound: { [time.key]: timeCh.key },
    });
    const { dev, draft } = await renderRead({
      entries: [entry],
      beforeRender: () => removeMessage(entry),
    });
    await screen.findByText("Message not found");
    await addFields(dev.rack, TOPIC, "temperature");
    await waitFor(async () => {
      const { messages } = plainOf((await retrieveEntries(draft.key))[0]);
      expect(messages).toEqual([
        {
          message: expect.any(String),
          bindings: [{ field: expect.any(String), channel: 0 }],
        },
      ]);
      expect((await client.icds.retrieve(entry.icd)).messages).toMatchObject([
        {
          key: messages[0].message,
          name: TOPIC,
          payload: { fields: [{ pointer: "/temperature" }] },
        },
      ]);
    });
  });

  it("should disable and enable a topic through the context menu", async () => {
    const { draft } = await renderRead({
      fields: [createField("temperature", "float")],
    });
    const item = () => screen.findByRole("treeitem", { name: /plant\/oven/ });
    fireEvent.contextMenu(await item());
    const disable = await screen.findByText("Disable");
    expect(screen.queryByText("Enable")).toBeNull();
    fireEvent.click(disable);
    await waitFor(async () =>
      expect((await retrieveEntries(draft.key))[0].disabled).toBe(true),
    );
    fireEvent.contextMenu(await item());
    fireEvent.click(await screen.findByText("Enable"));
    await waitFor(async () =>
      expect((await retrieveEntries(draft.key))[0].disabled).toBe(false),
    );
  });

  it("should preview a new index after its index field while the entry is disabled", async () => {
    const ts = createTimeField("ts");
    const temperature = createField("temperature", "float");
    const entry = await createEntry({ fields: [temperature, ts], index: ts.key });
    const { dev } = await renderRead({ entries: [{ ...entry, disabled: true }] });
    await screen.findByDisplayValue(`${dev.name}_plant_oven_ts`);
  });

  it("should read the time from the first timestamp field on payload timing", async () => {
    const time = createTimeField();
    const temperature = createField("temperature", "float");
    const { dev, draft } = await renderRead({
      fields: [temperature, time],
      bound: { [temperature.key]: 0 },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Payload value" }));
    await waitFor(async () =>
      expect(plainOf((await retrieveEntries(draft.key))[0]).messages[0]).toEqual({
        message: expect.any(String),
        index: time.key,
        bindings: [
          { field: temperature.key, channel: 0 },
          { field: time.key, channel: 0 },
        ],
      }),
    );
    await screen.findByDisplayValue(`${dev.name}_plant_oven_time`);
    expect(screen.queryByRole("treeitem", { name: /^time/ })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Arrival time" }));
    await waitFor(async () =>
      expect(plainOf((await retrieveEntries(draft.key))[0]).messages[0]).toEqual({
        message: expect.any(String),
        bindings: [{ field: temperature.key, channel: 0 }],
      }),
    );
    const box = await screen.findByRole("checkbox", { name: "Read time" });
    expect((box as HTMLInputElement).checked).toBe(false);
  });

  it("should read the time only from a timestamp field with no constant default", async () => {
    const started = icd.jsonFieldZ.parse({
      name: "started",
      pointer: "/started",
      type: "timestamp",
      timeFormat: "unix_ms",
      default: { type: "constant", value: TimeStamp.milliseconds(1_700_000_000_000) },
    });
    const time = createTimeField();
    const { draft } = await renderRead({ fields: [started, time] });
    fireEvent.click(await screen.findByRole("button", { name: "Payload value" }));
    await waitFor(async () =>
      expect(plainOf((await retrieveEntries(draft.key))[0]).messages[0].index).toBe(
        time.key,
      ),
    );
    fireEvent.click(await screen.findByRole("button", { name: /^Field/ }));
    const option = await screen.findByRole("option", { name: /^started/ });
    expect(option.getAttribute("aria-disabled")).toBe("true");
    expect(option.textContent).toContain(
      "It has a constant default, so it cannot be the index.",
    );
  });

  describe("messages", () => {
    it("should list each message of a topic that reads several, with its fields", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      await addMessage(entry, "status", [createField("mode", "string")], KIND_MATCH);
      await renderRead({ entries: [entry] });
      await screen.findByRole("treeitem", { name: TOPIC });
      expect(screen.getByRole("treeitem", { name: "status" })).toBeTruthy();
      expect(screen.getByRole("checkbox", { name: "Read temperature" })).toBeTruthy();
      expect(screen.getByRole("checkbox", { name: "Read mode" })).toBeTruthy();
    });

    it("should open the editor at the selected message", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const status = await addMessage(
        entry,
        "status",
        [createField("mode", "string")],
        KIND_MATCH,
      );
      const { store } = await renderRead({ entries: [entry] });
      fireEvent.click(await screen.findByRole("treeitem", { name: "status" }));
      fireEvent.click(await screen.findByRole("button", { name: "Open in editor" }));
      expect(selectedIn(store, entry.icd)).toEqual([status.key]);
    });

    it("should not offer the editor at a message that its ICD no longer holds", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      await addMessage(entry, "status", [createField("mode", "string")], KIND_MATCH);
      await renderRead({ entries: [entry], beforeRender: () => removeMessage(entry) });
      fireEvent.click(
        await screen.findByRole("treeitem", { name: /^Message not found/ }),
      );
      await screen.findByText(MISSING_TEXT);
      expect(screen.queryByRole("button", { name: "Open in editor" })).toBeNull();
    });

    it.each([
      { item: "topic", name: /JSON.*plant\/oven/ },
      { item: "message", name: /^Message not found/ },
    ])(
      "should tell the user how to recover a later message that is gone from the $item",
      async ({ name }) => {
        const entry = await createEntry({
          fields: [createField("temperature", "float")],
        });
        const status = await addMessage(
          entry,
          "status",
          [createField("mode", "string")],
          KIND_MATCH,
        );
        await renderRead({
          entries: [entry],
          beforeRender: () =>
            client.icds.dispatch(
              entry.icd,
              icd.remove({ path: ["messages"], key: status.key }),
            ),
        });
        fireEvent.click(
          await screen.findByRole("treeitem", { name: /^Message not found/ }),
        );
        await screen.findByText(MISSING_TEXT);
        const item = screen.getByRole("treeitem", { name });
        const mark = within(item).getByRole("img", { name: "Message not found" });
        fireEvent.pointerOver(mark, { pointerType: "mouse" });
        expect((await screen.findByRole("tooltip")).textContent).toContain(
          MISSING_TEXT,
        );
      },
    );

    it("should open the editor at the message of the selected field", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const status = await addMessage(
        entry,
        "status",
        [createField("mode", "string")],
        KIND_MATCH,
      );
      const { store } = await renderRead({ entries: [entry] });
      fireEvent.click(await screen.findByRole("treeitem", { name: "status" }));
      fireEvent.click(await screen.findByRole("treeitem", { name: /^mode/ }));
      fireEvent.click(await screen.findByRole("button", { name: "Open in editor" }));
      expect(selectedIn(store, entry.icd)).toEqual([status.key]);
      expect(focusedIn(store, entry.icd)).toBe(status.payload.fields[0].key);
    });

    it("should add a message that matches at the pointer of the others", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      await addMessage(entry, "status", [createField("mode", "string")], KIND_MATCH);
      const { draft } = await renderRead({ entries: [entry] });
      fireEvent.click(
        await screen.findByRole("treeitem", { name: /JSON.*plant\/oven/ }),
      );
      fireEvent.click(await screen.findByRole("button", { name: "Add message" }));
      await screen.findByDisplayValue(`${TOPIC} 3`);
      expect(screen.getByDisplayValue("/kind")).toBeTruthy();
      await waitFor(async () => {
        const { messages } = await client.icds.retrieve({ key: entry.icd });
        expect(messages).toHaveLength(3);
        expect(messages[2]).toMatchObject({
          name: `${TOPIC} 3`,
          payload: { format: "json", match: { ...KIND_MATCH, value: "" }, fields: [] },
        });
        const reads = plainOf((await retrieveEntries(draft.key))[0]).messages;
        expect(reads.map(({ message }) => message)).toEqual([
          entry.messages[0].message,
          entry.messages[1].message,
          messages[2].key,
        ]);
      });
    });

    it("should add a present match with an empty pointer beside another one", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      await addMessage(entry, "fault", [createField("code", "string")], {
        type: "present",
        pointer: "/fault",
      });
      await renderRead({ entries: [entry] });
      fireEvent.click(
        await screen.findByRole("treeitem", { name: /JSON.*plant\/oven/ }),
      );
      fireEvent.click(await screen.findByRole("button", { name: "Add message" }));
      await screen.findByDisplayValue(`${TOPIC} 3`);
      await waitFor(async () => {
        const { messages } = await client.icds.retrieve({ key: entry.icd });
        expect(messages).toHaveLength(3);
        expect(messages[2].payload).toEqual({
          format: "json",
          match: { type: "present", pointer: "" },
          fields: [],
        });
      });
    });

    it("should add a message from the context menu of a topic", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const { draft } = await renderRead({ entries: [entry] });
      fireEvent.contextMenu(
        await screen.findByRole("treeitem", { name: /JSON.*plant\/oven/ }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: "Add message" }));
      await screen.findByRole("treeitem", { name: new RegExp(`^${TOPIC} 2`) });
      await waitFor(async () =>
        expect(plainOf((await retrieveEntries(draft.key))[0]).messages).toHaveLength(2),
      );
    });

    it("should stop reading a message of a topic, keeping it in the ICD", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const status = await addMessage(
        entry,
        "status",
        [createField("mode", "string")],
        KIND_MATCH,
      );
      const { draft } = await renderRead({ entries: [entry] });
      fireEvent.contextMenu(await screen.findByRole("treeitem", { name: "status" }));
      fireEvent.click(await screen.findByText("Remove"));
      await waitFor(async () =>
        expect(plainOf((await retrieveEntries(draft.key))[0]).messages).toEqual([
          entry.messages[0],
        ]),
      );
      expect(screen.queryByRole("treeitem", { name: "status" })).toBeNull();
      const { messages } = await client.icds.retrieve({ key: entry.icd });
      expect(messages.map(({ key }) => key)).toContain(status.key);
    });

    it("should not offer to remove every message of a topic", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      await addMessage(entry, "status", [createField("mode", "string")], KIND_MATCH);
      await renderRead({ entries: [entry] });
      fireEvent.click(await screen.findByRole("treeitem", { name: TOPIC }));
      fireEvent.keyDown(window, { key: "Shift", shiftKey: true });
      fireEvent.click(screen.getByRole("treeitem", { name: "status" }), {
        shiftKey: true,
      });
      fireEvent.keyUp(window, { key: "Shift" });
      fireEvent.contextMenu(screen.getByRole("treeitem", { name: "status" }));
      await screen.findByText("Reload Console");
      expect(screen.queryByText("Remove")).toBeNull();
    });
  });

  it("should not rename the message of a topic when the topic changes", async () => {
    const { draft } = await renderRead({
      fields: [createField("temperature", "float")],
    });
    const input = await screen.findByDisplayValue(TOPIC);
    fireEvent.change(input, { target: { value: "plant/kiln" } });
    fireEvent.blur(input);
    const entry = await waitFor(async () => {
      const [first] = await retrieveEntries(draft.key);
      expect(plainOf(first).topic).toBe("plant/kiln");
      return plainOf(first);
    });
    expect((await client.icds.retrieve(entry.icd)).messages[0].name).toBe(TOPIC);
  });

  it("should number the name of a new message that the ICD already holds", async () => {
    const { dev, draft } = await renderRead({
      fields: [createField("temperature", "float")],
    });
    const input = await screen.findByDisplayValue(TOPIC);
    fireEvent.change(input, { target: { value: "plant/kiln" } });
    fireEvent.blur(input);
    const entry = await waitFor(async () => {
      const [first] = await retrieveEntries(draft.key);
      expect(plainOf(first).topic).toBe("plant/kiln");
      return plainOf(first);
    });
    await addFields(dev.rack, TOPIC, "flow");
    await waitFor(async () =>
      expect(
        (await client.icds.retrieve(entry.icd)).messages.map(({ name }) => name),
      ).toEqual([TOPIC, `${TOPIC} 2`]),
    );
  });

  describe("duplicate", () => {
    /** Creates a topic that reads temperature into a channel, and not pressure. */
    const createBoundEntry = async () => {
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      const temperature = createField("temperature", "float");
      const entry = await createEntry({
        fields: [temperature, createField("pressure", "float")],
        bound: { [temperature.key]: ch.key },
      });
      return { ch, temperature, entry };
    };

    it("should copy a field after it and read the copy into a new channel", async () => {
      const { ch, temperature, entry } = await createBoundEntry();
      const { draft, dev } = await renderRead({ entries: [entry] });
      fireEvent.contextMenu(
        await screen.findByRole("treeitem", { name: /^temperature/ }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: "Duplicate" }));
      const copy = await waitFor(async () => {
        const [message] = (await client.icds.retrieve(entry.icd)).messages;
        if (message.payload.format !== "json") throw new Error("expected JSON");
        expect(message.payload.fields).toMatchObject([
          { key: temperature.key },
          { name: "temperature_2", pointer: "/temperature", type: "float" },
          { name: "pressure" },
        ]);
        return message.payload.fields[1];
      });
      expect(copy.key).not.toBe(temperature.key);
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toEqual([
          { field: temperature.key, channel: ch.key },
          { field: copy.key, channel: 0 },
        ]),
      );
      await screen.findByRole("treeitem", { name: /^temperature_2/, selected: true });
      await screen.findByDisplayValue(`${dev.name}_plant_oven_temperature_2`);
    });

    it("should copy a field once for each topic that reads its message", async () => {
      const { ch, temperature, entry } = await createBoundEntry();
      const kiln = mqtt.plainReadEntryZ.parse({
        ...entry,
        key: uuid.create(),
        topic: "plant/kiln",
        messages: [
          { ...entry.messages[0], bindings: [{ field: temperature.key, channel: 0 }] },
        ],
      });
      const { draft } = await renderRead({ entries: [entry, kiln] });
      const [first, second] = await waitFor(() => {
        const found = screen.getAllByRole("treeitem", { name: /^temperature/ });
        expect(found).toHaveLength(2);
        return found;
      });
      fireEvent.click(first);
      fireEvent.keyDown(window, { key: "Control", ctrlKey: true });
      fireEvent.click(second, { ctrlKey: true });
      fireEvent.keyUp(window, { key: "Control" });
      fireEvent.contextMenu(second);
      fireEvent.click(await screen.findByRole("menuitem", { name: "Duplicate" }));
      const copy = await waitFor(async () => {
        const [message] = (await client.icds.retrieve(entry.icd)).messages;
        if (message.payload.format !== "json") throw new Error("expected JSON");
        expect(message.payload.fields.map(({ name }) => name)).toEqual([
          "temperature",
          "temperature_2",
          "pressure",
        ]);
        return message.payload.fields[1];
      });
      await waitFor(async () =>
        expect(
          (await retrieveEntries(draft.key)).map(
            (e) => plainOf(e).messages[0].bindings,
          ),
        ).toEqual([
          [
            { field: temperature.key, channel: ch.key },
            { field: copy.key, channel: 0 },
          ],
          [
            { field: temperature.key, channel: 0 },
            { field: copy.key, channel: 0 },
          ],
        ]),
      );
    });

    it("should read the copy only in the topic of the chosen field", async () => {
      const { ch, temperature, entry } = await createBoundEntry();
      const kiln = mqtt.plainReadEntryZ.parse({
        ...entry,
        key: uuid.create(),
        topic: "plant/kiln",
        messages: [
          { ...entry.messages[0], bindings: [{ field: temperature.key, channel: 0 }] },
        ],
      });
      const { draft } = await renderRead({ entries: [entry, kiln] });
      const [oven] = await waitFor(() => {
        const found = screen.getAllByRole("treeitem", { name: /^temperature/ });
        expect(found).toHaveLength(2);
        return found;
      });
      fireEvent.contextMenu(oven);
      fireEvent.click(await screen.findByRole("menuitem", { name: "Duplicate" }));
      const copy = await waitFor(async () => {
        const [message] = (await client.icds.retrieve(entry.icd)).messages;
        if (message.payload.format !== "json") throw new Error("expected JSON");
        expect(message.payload.fields).toHaveLength(3);
        return message.payload.fields[1];
      });
      await waitFor(async () =>
        expect(
          (await retrieveEntries(draft.key)).map(
            (e) => plainOf(e).messages[0].bindings,
          ),
        ).toEqual([
          [
            { field: temperature.key, channel: ch.key },
            { field: copy.key, channel: 0 },
          ],
          [{ field: temperature.key, channel: 0 }],
        ]),
      );
    });

    it("should copy a topic after it and read each field into a new channel", async () => {
      const { temperature, entry } = await createBoundEntry();
      const { draft } = await renderRead({ entries: [entry] });
      fireEvent.contextMenu(
        await screen.findByRole("treeitem", { name: /plant\/oven/ }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: "Duplicate" }));
      const [original, copy] = await waitFor(async () => {
        const entries = (await retrieveEntries(draft.key)).map(plainOf);
        expect(entries).toHaveLength(2);
        return entries;
      });
      expect(copy.key).not.toBe(original.key);
      expect(copy).toEqual({
        ...original,
        key: copy.key,
        messages: [
          {
            ...original.messages[0],
            bindings: [{ field: temperature.key, channel: 0 }],
          },
        ],
      });
    });

    it("should offer no Duplicate for a message of a topic that reads several", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      await addMessage(entry, "status", [createField("mode", "string")], KIND_MATCH);
      await renderRead({ entries: [entry] });
      fireEvent.contextMenu(await screen.findByRole("treeitem", { name: "status" }));
      await screen.findByText("Remove");
      expect(screen.queryByText("Duplicate")).toBeNull();
    });
  });

  describe("field details", () => {
    it("should show the scale, offset, units, and enumeration only for a number type", async () => {
      await renderRead({
        fields: [createField("temperature", "float"), createField("mode", "string")],
      });
      await selectField("temperature");
      await screen.findByText("Units");
      expect(screen.getByText("Scale")).toBeTruthy();
      expect(screen.getByText("Offset")).toBeTruthy();
      expect(screen.getByRole("button", { name: /^Enumeration/ })).toBeTruthy();
      await selectField("mode");
      await waitFor(() => expect(screen.queryByText("Units")).toBeNull());
      expect(screen.queryByText("Scale")).toBeNull();
      expect(screen.queryByRole("button", { name: /^Enumeration/ })).toBeNull();
      expect(screen.getByText("Enum mapping")).toBeTruthy();
    });

    it("should edit where each field of a text message sits", async () => {
      const retrievePayload = await renderPayload({
        format: "text",
        delimiter: ",",
        prefix: "",
        fields: [
          icd.textFieldZ.parse({
            key: uuid.create(),
            name: "temperature",
            encoding: "delimited",
            position: 1,
          }),
          icd.textFieldZ.parse({
            key: uuid.create(),
            name: "pressure",
            encoding: "tagged",
            tag: "P",
          }),
        ],
      });
      await selectField("temperature");
      await edit("Position", "2");
      expect(screen.queryByLabelText("Tag")).toBeNull();
      await selectField("pressure");
      await edit("Tag", "PR");
      expect(screen.getByText("Units")).toBeTruthy();
      await waitFor(async () =>
        expect(await retrievePayload()).toMatchObject({
          fields: [{ position: 2 }, { tag: "PR" }],
        }),
      );
    });

    it("should read a text field by its tag instead of its position", async () => {
      const retrievePayload = await renderPayload({
        format: "text",
        delimiter: ",",
        prefix: "",
        fields: [
          icd.textFieldZ.parse({
            key: uuid.create(),
            name: "temperature",
            encoding: "delimited",
            position: 2,
            units: "°C",
          }),
        ],
      });
      await selectField("temperature");
      fireEvent.click(await screen.findByRole("button", { name: "Tag" }));
      await edit("Tag", "T");
      expect(screen.queryByLabelText("Position")).toBeNull();
      await waitFor(async () =>
        expect(await retrievePayload()).toMatchObject({
          fields: [{ name: "temperature", encoding: "tagged", tag: "T", units: "°C" }],
        }),
      );
    });

    it("should read a field of a text message", async () => {
      await renderPayload({
        format: "text",
        delimiter: ",",
        prefix: "",
        fields: [
          icd.textFieldZ.parse({
            key: uuid.create(),
            name: "temperature",
            encoding: "delimited",
          }),
        ],
      });
      const read = await screen.findByRole<HTMLInputElement>("checkbox", {
        name: "Read temperature",
      });
      fireEvent.click(read);
      await waitFor(() => expect(read.checked).toBe(true));
    });

    it("should edit the bits and the type of a field of a binary message", async () => {
      const retrievePayload = await renderPayload({
        format: "binary",
        fields: [
          icd.binaryFieldZ.parse({
            key: uuid.create(),
            name: "gear",
            kind: "unsigned",
            bitLength: 16,
            default: "200",
          }),
        ],
      });
      await selectField("gear");
      await edit("Start bit", "8");
      fireEvent.click(await screen.findByText("Unsigned integer"));
      fireEvent.click(await screen.findByText("Signed integer"));
      fireEvent.click(await screen.findByText("Little endian"));
      fireEvent.click(await screen.findByText("Big endian"));
      await waitFor(async () =>
        expect(await retrievePayload()).toMatchObject({
          fields: [
            {
              startBit: 8,
              bitLength: 16,
              kind: "integer",
              default: "200",
              byteOrder: "big_endian",
            },
          ],
        }),
      );
    });
  });

  describe("text and binary messages", () => {
    const openText = async () =>
      fireEvent.click(
        await screen.findByRole("treeitem", { name: new RegExp(`TEXT.*${TOPIC}`) }),
      );

    it("should add a field to a text message at the next free position", async () => {
      const retrievePayload = await renderPayload({
        format: "text",
        delimiter: ",",
        prefix: "",
        fields: [
          icd.textFieldZ.parse({
            key: uuid.create(),
            name: "temperature",
            encoding: "delimited",
            position: 1,
          }),
        ],
      });
      await openText();
      fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
      await screen.findByLabelText("Position");
      await waitFor(async () =>
        expect((await retrievePayload())?.fields).toMatchObject([
          { name: "temperature" },
          { name: "Field 2", encoding: "delimited", position: 2 },
        ]),
      );
    });

    it("should add 8 unsigned bits after the last bit of a binary message", async () => {
      const retrievePayload = await renderPayload({
        format: "binary",
        fields: [
          icd.binaryFieldZ.parse({
            key: uuid.create(),
            name: "gear",
            kind: "unsigned",
            startBit: 8,
            bitLength: 16,
          }),
        ],
      });
      fireEvent.click(
        await screen.findByRole("treeitem", { name: new RegExp(`BINARY.*${TOPIC}`) }),
      );
      fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
      await screen.findByLabelText("Start bit");
      await waitFor(async () =>
        expect((await retrievePayload())?.fields).toMatchObject([
          { name: "gear" },
          { name: "Field 2", kind: "unsigned", startBit: 24, bitLength: 8 },
        ]),
      );
    });

    it("should edit the frame of a text message, whose time is its arrival", async () => {
      const retrievePayload = await renderPayload({
        format: "text",
        delimiter: ",",
        prefix: "",
        fields: [],
      });
      await openText();
      await screen.findByText(
        "A text message has no timestamp field to read the time from.",
      );
      await edit("Prefix", "$GP");
      await edit(/^Delimiter/, ";");
      await waitFor(async () =>
        expect(await retrievePayload()).toMatchObject({
          prefix: "$GP",
          delimiter: ";",
        }),
      );
    });

    it("should edit the identifier and the length of a binary message", async () => {
      const retrievePayload = await renderPayload({ format: "binary", fields: [] });
      fireEvent.click(
        await screen.findByRole("treeitem", { name: new RegExp(`BINARY.*${TOPIC}`) }),
      );
      fireEvent.click(await screen.findByRole("button", { name: /^Identifier/ }));
      fireEvent.click(await screen.findByText("CAN"));
      await edit(/^ID/, "0x123");
      await edit(/^Length/, "8");
      await waitFor(async () =>
        expect(await retrievePayload()).toMatchObject({
          identifier: { type: "can", id: 0x123 },
          length: 8,
        }),
      );
    });

    describe("last payload", () => {
      const TEXT: icd.Message["payload"] = {
        format: "text",
        delimiter: ",",
        prefix: "",
        fields: [],
      };

      /** @returns the answer of a sample that heard one message with the payload. */
      const sampled = (format: payload.Format, data: string, truncated = false) => ({
        data: {
          topics: [
            {
              topic: TOPIC,
              messages: [
                { time: 0, format, payload: data, truncated, retained: false },
              ],
            },
          ],
          shapes: [],
          truncated: false,
        },
      });

      /** Renders a topic with the message payload, and opens its last payload. */
      const openSampled = async (value: icd.Message["payload"]): Promise<Scanner> => {
        let scanner: Scanner | null = null;
        await renderPayload(value, async (dev) => {
          scanner = await openScanner(client, dev.rack);
        });
        assertDefined(scanner, "the scanner did not open");
        fireEvent.click(
          await screen.findByRole("treeitem", {
            name: new RegExp(`${value.format.toUpperCase()}.*${TOPIC}`),
          }),
        );
        return scanner;
      };

      it("should show each part of a text payload with its position", async () => {
        const scanner = await openSampled(TEXT);
        const cmd = await scanner.answer(sampled("text", "$GP,1.02,,7"));
        expect(cmd).toMatchObject({
          type: "sample",
          args: { topics: [TOPIC], count: 1 },
        });
        expect((await screen.findByText("1.02")).nextSibling?.textContent).toBe("1");
        expect(screen.getByText("$GP").nextSibling?.textContent).toBe("0");
        expect(screen.getByText("7").nextSibling?.textContent).toBe("3");
        expect(
          getComputedStyle(screen.getByText("1.02")).getPropertyValue(
            "-webkit-user-select",
          ),
        ).toBe("text");
      });

      it("should mark the part of a field and show its last value", async () => {
        const scanner = await openSampled({
          ...TEXT,
          fields: [
            icd.textFieldZ.parse({
              key: uuid.create(),
              name: "temperature",
              encoding: "delimited",
              position: 1,
            }),
            // The Core refuses an empty tag, so it labels no part.
            icd.textFieldZ.parse({
              key: uuid.create(),
              name: "new",
              encoding: "tagged",
              tag: "",
            }),
            // A part takes the longest tag that starts it.
            icd.textFieldZ.parse({
              key: uuid.create(),
              name: "phase",
              encoding: "tagged",
              tag: "P",
            }),
            icd.textFieldZ.parse({
              key: uuid.create(),
              name: "pressure",
              encoding: "tagged",
              tag: "P=",
            }),
          ],
        });
        await scanner.answer(sampled("text", "$LN,21.7, P=101.2 ,ok"));
        expect((await screen.findByText("P=101.2")).nextSibling?.textContent).toBe(
          "2 · P=",
        );
        expect(screen.getByText("$LN").nextSibling?.textContent).toBe("0");
        // The field shares the listen of its topic, so it shows the payload at once.
        fireEvent.click(screen.getByRole("treeitem", { name: /temperature/ }));
        await screen.findByText("Last value 21.7");
        expect(screen.getByText("21.7").parentElement?.className).toContain(
          "console--marked",
        );
        fireEvent.click(screen.getByRole("treeitem", { name: /pressure/ }));
        await screen.findByText("Last value 101.2");
        expect(screen.getByText("P=101.2").parentElement?.className).toContain(
          "console--marked",
        );
      });

      it("should say why a text field reads no part of the last payload", async () => {
        const scanner = await openSampled({
          ...TEXT,
          fields: [
            icd.textFieldZ.parse({
              key: uuid.create(),
              name: "humidity",
              encoding: "delimited",
              position: 5,
            }),
            icd.textFieldZ.parse({
              key: uuid.create(),
              name: "level",
              encoding: "tagged",
              tag: "L=",
            }),
          ],
        });
        await scanner.answer(sampled("text", "$LN,21.7"));
        await screen.findByText("21.7");
        fireEvent.click(screen.getByRole("treeitem", { name: /humidity/ }));
        await screen.findByText(
          "This field reads part 5, and the last payload has 2 parts.",
        );
        fireEvent.click(screen.getByRole("treeitem", { name: /level/ }));
        await screen.findByText("No part of the last payload has the tag L=.");
      });

      it("should say that a field reads an empty part", async () => {
        const scanner = await openSampled({
          ...TEXT,
          fields: [
            icd.textFieldZ.parse({
              key: uuid.create(),
              name: "humidity",
              encoding: "delimited",
              position: 1,
            }),
            icd.textFieldZ.parse({
              key: uuid.create(),
              name: "pressure",
              encoding: "tagged",
              tag: "P=",
            }),
          ],
        });
        await scanner.answer(sampled("text", "$LN,, P= ,ok"));
        await screen.findByText("ok");
        fireEvent.click(screen.getByRole("treeitem", { name: /humidity/ }));
        await screen.findByText("This field reads an empty part.");
        expect(screen.queryByText(/^Last value/)).toBeNull();
        fireEvent.click(screen.getByRole("treeitem", { name: /pressure/ }));
        await waitFor(() =>
          expect(screen.getByText("P=").parentElement?.className).toContain(
            "console--marked",
          ),
        );
        expect(screen.getByText("This field reads an empty part.")).toBeTruthy();
      });

      it("should read only the whole parts of a cut payload", async () => {
        const scanner = await openSampled({
          ...TEXT,
          fields: [
            icd.textFieldZ.parse({
              key: uuid.create(),
              name: "station",
              encoding: "delimited",
              position: 0,
            }),
            icd.textFieldZ.parse({
              key: uuid.create(),
              name: "humidity",
              encoding: "delimited",
              position: 2,
            }),
            icd.textFieldZ.parse({
              key: uuid.create(),
              name: "level",
              encoding: "tagged",
              tag: "L=",
            }),
          ],
        });
        // The Core cut the payload inside its last part.
        await scanner.answer(sampled("text", "$LN,21.7,L=4", true));
        await screen.findByText("Shows the start of the payload.");
        fireEvent.click(screen.getByRole("treeitem", { name: /station/ }));
        await screen.findByText("Last value $LN");
        fireEvent.click(screen.getByRole("treeitem", { name: /humidity/ }));
        await screen.findByText("This field reads part 2, past the whole parts shown.");
        fireEvent.click(screen.getByRole("treeitem", { name: /level/ }));
        await screen.findByText("No whole part shown has the tag L=.");
        expect(screen.getByText("L=4").parentElement?.className).not.toContain(
          "console--marked",
        );
      });

      /** @returns an unsigned binary field that reads the bits from startBit. */
      const createBinaryField = (
        name: string,
        startBit: number,
        bitLength: number,
        byteOrder: icd.ByteOrder = "little_endian",
      ): icd.BinaryField =>
        icd.binaryFieldZ.parse({
          key: uuid.create(),
          name,
          kind: "unsigned",
          startBit,
          bitLength,
          byteOrder,
        });

      it("should mark the bytes of a binary field", async () => {
        const scanner = await openSampled({
          format: "binary",
          fields: [
            createBinaryField("flow", 8, 16),
            // A big-endian start bit names the most significant bit of the field.
            createBinaryField("level", 7, 16, "big_endian"),
            // Bits 1 and 0 of byte 2, then bits 7 and 6 of byte 3.
            createBinaryField("tilt", 17, 4, "big_endian"),
          ],
        });
        await scanner.answer(sampled("binary", "0a1b2c3d"));
        await screen.findByText("0A");
        const marked = () =>
          ["0A", "1B", "2C", "3D"].filter((byte) =>
            screen.getByText(byte).className.includes("console--marked"),
          );
        expect(marked()).toEqual([]);
        fireEvent.click(screen.getByRole("treeitem", { name: /flow/ }));
        await waitFor(() => expect(marked()).toEqual(["1B", "2C"]));
        fireEvent.click(screen.getByRole("treeitem", { name: /level/ }));
        await waitFor(() => expect(marked()).toEqual(["0A", "1B"]));
        fireEvent.click(screen.getByRole("treeitem", { name: /tilt/ }));
        await waitFor(() => expect(marked()).toEqual(["2C", "3D"]));
      });

      it("should say where a binary field reads past the bytes shown", async () => {
        const scanner = await openSampled({
          format: "binary",
          fields: [
            createBinaryField("edge", 8 * 255, 16),
            createBinaryField("tail", 8 * 290, 16),
            createBinaryField("beyond", 2400, 8),
          ],
        });
        await scanner.answer(sampled("binary", "ab".repeat(300)));
        await screen.findByText("Shows the first 256 bytes.");
        fireEvent.click(screen.getByRole("treeitem", { name: /edge/ }));
        await screen.findByText(
          "This field reads bytes 255 to 256, and the bytes shown end at byte 255.",
        );
        expect(
          screen
            .getAllByText("AB")
            .map(({ className }) => className.includes("console--marked")),
        ).toEqual(Array.from({ length: 256 }, (_, i) => i === 255));
        fireEvent.click(screen.getByRole("treeitem", { name: /tail/ }));
        await screen.findByText(
          "This field reads bytes 290 to 291, and the bytes shown end at byte 255.",
        );
        fireEvent.click(screen.getByRole("treeitem", { name: /beyond/ }));
        await screen.findByText(
          "This field reads byte 300, and the last payload has 300 bytes.",
        );
      });

      it("should not give the length of a cut binary payload", async () => {
        const scanner = await openSampled({
          format: "binary",
          fields: [createBinaryField("beyond", 2400, 8)],
        });
        await scanner.answer(sampled("binary", "ab".repeat(300), true));
        await screen.findByText("Shows the first 256 bytes.");
        fireEvent.click(screen.getByRole("treeitem", { name: /beyond/ }));
        await screen.findByText(
          "This field reads byte 300, and the bytes shown end at byte 255.",
        );
      });

      it("should not show the payload of a topic on the next topic", async () => {
        const entries = await Promise.all(
          ["plant/a", "plant/b"].map(
            async (topic) =>
              await createEntry({
                fields: [createField("temperature", "float")],
                topic,
                bound: {},
              }),
          ),
        );
        const opened: { scanner?: Scanner } = {};
        await renderRead({
          entries,
          beforeRender: async (dev) => {
            for (const entry of entries) {
              const { icd: key, message } = messageOf(entry);
              await client.icds.dispatch(
                key,
                icd.set({ path: ["messages", message, "payload"], value: TEXT }),
              );
            }
            opened.scanner = await openScanner(client, dev.rack);
          },
        });
        const { scanner } = opened;
        assertDefined(scanner, "the scanner did not open");
        fireEvent.click(
          await screen.findByRole("treeitem", { name: /TEXT.*plant\/a/ }),
        );
        await scanner.answer(sampled("text", "$LN,21.7"));
        await screen.findByText("21.7");
        fireEvent.click(screen.getByRole("treeitem", { name: /TEXT.*plant\/b/ }));
        // The next topic shows no payload before its own listen answers.
        expect(screen.queryByText("21.7")).toBeNull();
        expect(screen.getByText(MQTT.Device.LISTENING)).toBeTruthy();
      });

      it("should say that the last payload is empty", async () => {
        const scanner = await openSampled({ format: "binary", fields: [] });
        await scanner.answer(sampled("binary", ""));
        await screen.findByText("The last payload is empty.");
      });

      it("should show the bytes of a binary payload with their offsets", async () => {
        const scanner = await openSampled({ format: "binary", fields: [] });
        await scanner.answer(sampled("binary", "0a1b2c3d4e5f60718293"));
        await screen.findByText("0A");
        expect(screen.getByText("82").previousSibling?.textContent).toBe("8");
        expect(screen.getByText("93")).toBeTruthy();
      });

      it("should show the bytes of a binary payload that the Core sends as text", async () => {
        const scanner = await openSampled({ format: "binary", fields: [] });
        await scanner.answer(sampled("text", "*é"));
        await screen.findByText("C3");
        expect(screen.getByText("2A").previousSibling?.textContent).toBe("0");
        expect(screen.getByText("A9")).toBeTruthy();
      });

      it("should show only the first 256 bytes of a long binary payload", async () => {
        const scanner = await openSampled({ format: "binary", fields: [] });
        await scanner.answer(sampled("binary", "ab".repeat(300)));
        await screen.findByText("Shows the first 256 bytes.");
        expect(screen.getAllByText("AB")).toHaveLength(256);
        expect(screen.getByText("248")).toBeTruthy();
        expect(screen.queryByText("256")).toBeNull();
      });

      it("should say that the topic sent nothing, then listen again", async () => {
        const scanner = await openSampled(TEXT);
        await scanner.answer({ data: { topics: [], shapes: [], truncated: false } });
        await screen.findByText(`No message on ${TOPIC} in 3 seconds.`);
        fireEvent.click(screen.getByRole("button", { name: "Listen again" }));
        await scanner.answer(sampled("text", "1.5,2"));
        expect((await screen.findByText("1.5")).nextSibling?.textContent).toBe("0");
      });

      it("should listen once the topic stops changing", async () => {
        const scanner = await openSampled(TEXT);
        await scanner.answer(sampled("text", "1.5,2"));
        await screen.findByText("1.5");
        // The Core refuses a task that reads a text message, and so undoes the edits.
        holdRequests(client, "/task/dispatch");
        for (const topic of ["plant/a", "plant/ab", "plant/abc"])
          await edit("Topic", topic);
        await screen.findByText("Listening for up to 3 seconds");
        expect(screen.queryByText("1.5")).toBeNull();
        const cmd = await scanner.answer(sampled("text", "7,8"));
        expect(cmd.args).toMatchObject({ topics: ["plant/abc"] });
        expect((await screen.findByText("7")).nextSibling?.textContent).toBe("0");
      });

      it("should show why it could not listen", async () => {
        const scanner = await openSampled(TEXT);
        await scanner.answer(UNREACHABLE);
        await screen.findByText("Failed to read the last payload");
        screen.getByText(/Could not reach dev1:1883/);
      });

      it("should not listen for a JSON message", async () => {
        await renderPayload({ format: "json", fields: [] });
        fireEvent.click(
          await screen.findByRole("treeitem", { name: new RegExp(`JSON.*${TOPIC}`) }),
        );
        await screen.findByText("Subscription");
        expect(screen.queryByText("Last payload")).toBeNull();
      });
    });

    it("should name a text message of a topic that reads several", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
        bound: {},
      });
      const status = await addMessage(entry, "status", [], KIND_MATCH);
      await renderRead({
        entries: [entry],
        beforeRender: async () =>
          await client.icds.dispatch(
            entry.icd,
            icd.set({
              path: ["messages", status.key, "payload"],
              value: { format: "text", delimiter: ",", prefix: "$ST", fields: [] },
            }),
          ),
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /^status/ }));
      const name = await screen.findByDisplayValue("status");
      fireEvent.change(name, { target: { value: "pump status" } });
      fireEvent.blur(name);
      expect(screen.getByRole("button", { name: "Add field" })).toBeTruthy();
      expect(screen.queryByText("Documents")).toBeNull();
      await waitFor(async () => {
        const { messages } = await client.icds.retrieve({ key: entry.icd });
        expect(messages.find((m) => m.key === status.key)?.name).toBe("pump status");
      });
    });
  });

  describe("message format", () => {
    /**
     * Creates an ICD that holds one message of the fields, with a unique name. The
     * message name is one word, so a search for it matches no other message.
     */
    const createShared = async (fields: icd.JSONField[], key?: icd.Key) => {
      const message: icd.Message = {
        key: uuid.create(),
        name: `status${id.create()}`,
        payload: { format: "json", fields },
      };
      const shared = await client.icds.create({
        key,
        name: uniqueName("pump"),
        messages: [message],
      });
      return { shared, message };
    };

    const openTopic = async (topic = TOPIC) =>
      fireEvent.click(
        await screen.findByRole("treeitem", { name: new RegExp(`JSON.*${topic}`) }),
      );

    /** Adds a topic through the Add data dialog. @returns its entry. */
    const addTopic = async (taskKey: string, topic: string) => {
      const dialog = await openAddData();
      fireEvent.click(dialog.getByRole("button", { name: "Add a topic by name" }));
      fireEvent.change(await screen.findByPlaceholderText("Topic"), {
        target: { value: topic },
      });
      fireEvent.click(screen.getByRole("button", { name: "Add" }));
      return await waitFor(async () => {
        const entry = (await retrieveEntries(taskKey)).find(
          (e) => e.type === "plain" && e.topic === topic,
        );
        return plainOf(entry);
      });
    };

    /** @returns the key of each message of the ICD. */
    const messageKeys = async (key: string) =>
      (await client.icds.retrieve({ key })).messages.map(({ key }) => key);

    it("should read a message of another ICD with each of its fields", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const pressure = createField("pressure", "float");
      const mode = createField("mode", "string");
      const { shared, message } = await createShared([pressure, mode]);
      const { draft } = await renderRead({ entries: [entry] });
      await openTopic();
      await pickMessageFormat(TOPIC, message.name, shared.name);
      await waitFor(async () =>
        expect(plainOf((await retrieveEntries(draft.key))[0])).toMatchObject({
          icd: shared.key,
          messages: [
            {
              message: message.key,
              bindings: [
                { field: pressure.key, channel: 0 },
                { field: mode.key, channel: 0 },
              ],
            },
          ],
        }),
      );
      await screen.findByRole("treeitem", { name: /^pressure/ });
      await screen.findByRole("treeitem", { name: /^mode/ });
      const { messages } = await client.icds.retrieve({ key: entry.icd });
      expect(messages.map(({ key }) => key)).toEqual([entry.messages[0].message]);
    });

    it("should open the editor at the message that the topic reads", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const { shared, message } = await createShared([
        createField("pressure", "float"),
      ]);
      const { store } = await renderRead({ entries: [entry] });
      await openTopic();
      await pickMessageFormat(TOPIC, message.name, shared.name);
      await findDialogTriggerByText(message.name);
      fireEvent.click(await screen.findByRole("button", { name: "Open in editor" }));
      expect(selectedIn(store, shared.key)).toEqual([message.key]);
    });

    it("should delete a message with no fields that the task made when its topic stops reading it", async () => {
      const { shared, message } = await createShared([
        createField("pressure", "float"),
      ]);
      const { draft } = await renderRead();
      const entry = await addTopic(draft.key, TOPIC);
      await pickMessageFormat(TOPIC, message.name, shared.name);
      await waitFor(async () => expect(await messageKeys(entry.icd)).toEqual([]));
    });

    it("should keep a message with fields that the task made when its topic stops reading it", async () => {
      const { shared, message } = await createShared([
        createField("pressure", "float"),
      ]);
      const { draft } = await renderRead();
      const entry = await addTopic(draft.key, TOPIC);
      fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
      await waitFor(async () =>
        expect(
          (await client.icds.retrieve({ key: entry.icd })).messages[0].payload,
        ).toMatchObject({ fields: [{ name: "Field 1" }] }),
      );
      await openTopic();
      await pickMessageFormat(TOPIC, message.name, shared.name);
      await waitFor(async () =>
        expect(plainOf((await retrieveEntries(draft.key))[0]).icd).toBe(shared.key),
      );
      expect(await messageKeys(entry.icd)).toEqual([entry.messages[0].message]);
    });

    it("should keep a message that the task made when another topic reads it", async () => {
      const stove = await createEntry({
        fields: [createField("temperature", "float")],
        topic: "plant/stove",
      });
      const { name: home } = await client.icds.retrieve({ key: stove.icd });
      const { shared, message } = await createShared([
        createField("pressure", "float"),
      ]);
      const { draft } = await renderRead({ entries: [stove] });
      const oven = await addTopic(draft.key, TOPIC);
      const made = oven.messages[0].message;
      await openTopic("plant/stove");
      await pickMessageFormat("plant/stove", TOPIC, home);
      await waitFor(async () =>
        expect(plainOf((await retrieveEntries(draft.key))[0]).messages).toMatchObject([
          { message: made },
        ]),
      );
      await openTopic();
      await pickMessageFormat(TOPIC, message.name, shared.name);
      await waitFor(async () =>
        expect(plainOf((await retrieveEntries(draft.key))[1]).icd).toBe(shared.key),
      );
      expect(await messageKeys(stove.icd)).toEqual([stove.messages[0].message, made]);
    });

    it("should keep a message with no fields that the task did not make", async () => {
      const entry = await createEntry({ fields: [] });
      const { shared, message } = await createShared([
        createField("pressure", "float"),
      ]);
      const { draft } = await renderRead({ entries: [entry] });
      await openTopic();
      await pickMessageFormat(TOPIC, message.name, shared.name);
      await waitFor(async () =>
        expect(plainOf((await retrieveEntries(draft.key))[0]).icd).toBe(shared.key),
      );
      expect(await messageKeys(entry.icd)).toEqual([entry.messages[0].message]);
    });

    it("should delete a message with no fields from Add message when its topic stops reading it", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const { shared, message } = await createShared([
        createField("pressure", "float"),
      ]);
      const { draft } = await renderRead({ entries: [entry] });
      fireEvent.contextMenu(
        await screen.findByRole("treeitem", { name: /JSON.*plant\/oven/ }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: "Add message" }));
      fireEvent.contextMenu(await screen.findByRole("treeitem", { name: TOPIC }));
      fireEvent.click(await screen.findByText("Remove"));
      await waitFor(async () => {
        const { messages } = plainOf((await retrieveEntries(draft.key))[0]);
        expect(messages).toHaveLength(1);
        expect(messages[0].message).not.toBe(entry.messages[0].message);
      });
      await openTopic();
      await pickMessageFormat(`${TOPIC} 2`, message.name, shared.name);
      await waitFor(async () =>
        expect(await messageKeys(entry.icd)).toEqual([entry.messages[0].message]),
      );
    });

    it("should delete a message with no fields from Add data for a topic whose message is gone", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const { shared, message } = await createShared([
        createField("pressure", "float"),
      ]);
      await renderRead({ entries: [entry], beforeRender: () => removeMessage(entry) });
      await screen.findByText("Message not found");
      const dialog = await openAddData();
      fireEvent.change(dialog.getByPlaceholderText("Search topics"), {
        target: { value: TOPIC },
      });
      fireEvent.click(
        await dialog.findByRole("button", { name: `Add “${TOPIC}” as a topic` }),
      );
      await waitFor(async () => expect(await messageKeys(entry.icd)).toHaveLength(1));
      await openTopic();
      await pickMessageFormat(TOPIC, message.name, shared.name);
      await waitFor(async () => expect(await messageKeys(entry.icd)).toEqual([]));
    });

    it.each([
      { name: "one timestamp field", times: ["time"], indexed: true },
      { name: "no timestamp field", times: [], indexed: false },
      { name: "two timestamp fields", times: ["time", "sent"], indexed: false },
    ])(
      "should take the time from the payload only for a message with $name",
      async ({ times, indexed }) => {
        const entry = await createEntry({
          fields: [createField("temperature", "float")],
        });
        const stamps = times.map((name) => ({
          ...createTimeField(),
          name,
          pointer: `/${name}`,
        }));
        const pressure = createField("pressure", "float");
        const { shared, message } = await createShared([...stamps, pressure]);
        const { draft } = await renderRead({ entries: [entry] });
        await openTopic();
        await pickMessageFormat(TOPIC, message.name, shared.name);
        await waitFor(async () => {
          const [read] = plainOf((await retrieveEntries(draft.key))[0]).messages;
          expect(read.message).toBe(message.key);
          expect(read.index).toBe(indexed ? stamps[0].key : undefined);
          expect(read.bindings).toContainEqual({
            field: pressure.key,
            channel: 0,
          });
        });
      },
    );

    it("should list the messages of every format, each with its format", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const text: icd.Message = {
        key: uuid.create(),
        name: uniqueName("line"),
        payload: { format: "text", delimiter: ",", prefix: "", fields: [] },
      };
      const binary: icd.Message = {
        key: uuid.create(),
        name: uniqueName("frame"),
        payload: { format: "binary", fields: [] },
      };
      const shared = await client.icds.create({
        name: uniqueName("pump"),
        messages: [text, binary],
      });
      await renderRead({ entries: [entry] });
      await openTopic();
      const dialog = await searchMessageFormats(TOPIC, shared.name);
      const option = async (name: string) =>
        (await dialog.findByRole("option", { name: new RegExp(name) })).textContent;
      expect(await option(text.name)).toBe(`TEXT${text.name}${shared.name}`);
      expect(await option(binary.name)).toBe(`BINARY${binary.name}${shared.name}`);
    });

    it("should find a message by its name", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const { shared, message } = await createShared([
        createField("pressure", "float"),
      ]);
      const { draft } = await renderRead({ entries: [entry] });
      await openTopic();
      const dialog = await searchMessageFormats(TOPIC, message.name);
      const option = await dialog.findByRole("option", {
        name: new RegExp(message.name),
      });
      expect(option.textContent).toContain(shared.name);
      fireEvent.click(option);
      await waitFor(async () =>
        expect(plainOf((await retrieveEntries(draft.key))[0])).toMatchObject({
          icd: shared.key,
          messages: [{ message: message.key }],
        }),
      );
    });

    it("should read a new message in the ICD of the topic", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const { draft } = await renderRead({ entries: [entry] });
      await openTopic();
      await pickNewMessage(TOPIC, "New JSON message");
      const created = await waitFor(async () => {
        const { messages } = await client.icds.retrieve({ key: entry.icd });
        expect(messages).toHaveLength(2);
        return messages[1];
      });
      expect(created).toMatchObject({
        name: `${TOPIC} 2`,
        payload: { format: "json", fields: [] },
      });
      await waitFor(async () =>
        expect(plainOf((await retrieveEntries(draft.key))[0])).toMatchObject({
          icd: entry.icd,
          messages: [{ message: created.key, bindings: [] }],
        }),
      );
    });

    it.each([
      ["New text message", { format: "text", delimiter: ",", prefix: "", fields: [] }],
      ["New binary message", { format: "binary", fields: [] }],
    ] as const)("should read an empty message from %s", async (item, payload) => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      await renderRead({ entries: [entry] });
      await openTopic();
      await pickNewMessage(TOPIC, item);
      await findDialogTriggerByText(`${TOPIC} 2`);
      await waitFor(async () => {
        const { messages } = await client.icds.retrieve({ key: entry.icd });
        expect(messages[1]).toMatchObject({ name: `${TOPIC} 2`, payload });
      });
    });

    it("should delete a message with no fields that the task made when a new message replaces it", async () => {
      const { draft } = await renderRead();
      const entry = await addTopic(draft.key, TOPIC);
      await pickNewMessage(TOPIC, "New JSON message");
      await waitFor(async () => {
        const keys = await messageKeys(entry.icd);
        expect(keys).toHaveLength(1);
        expect(keys).not.toContain(entry.messages[0].message);
      });
    });

    it("should list a message that is renamed while the topic is open", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const { shared, message } = await createShared([
        createField("pressure", "float"),
      ]);
      await renderRead({ entries: [entry] });
      await openTopic();
      const dialog = await searchMessageFormats(TOPIC, shared.name);
      await dialog.findByText(message.name);
      const renamed = uniqueName("alarm");
      await client.icds.dispatch(
        shared.key,
        icd.set({ path: ["messages", message.key, "name"], value: renamed }),
      );
      await dialog.findByText(renamed);
    });

    it("should list a message that is added while the topic is open", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const { shared, message } = await createShared([
        createField("pressure", "float"),
      ]);
      await renderRead({ entries: [entry] });
      await openTopic();
      const dialog = await searchMessageFormats(TOPIC, shared.name);
      await dialog.findByText(message.name);
      const added: icd.Message = {
        key: uuid.create(),
        name: uniqueName("alarm"),
        payload: { format: "json", fields: [createField("level", "float")] },
      };
      await client.icds.dispatch(
        shared.key,
        icd.insert({ path: ["messages"], value: added, after: message.key }),
      );
      await dialog.findByText(added.name);
    });

    /**
     * Renders a topic whose float temperature field the device stores in a channel,
     * then switches it to a shared message whose temperature field has the kind.
     */
    const switchTemperature = async (kind: payload.Kind) => {
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      const temperature = createField("temperature", "float");
      const entry = await createEntry({
        fields: [temperature],
        bound: { [temperature.key]: ch.key },
      });
      const next = createField("temperature", kind);
      const { shared, message } = await createShared([next]);
      const stored = `${TOPIC}#${entry.messages[0].message}`;
      const { draft } = await renderRead({
        entries: [entry],
        properties: {
          read: { [stored]: { index: 0, channels: { "/temperature": ch.key } } },
        },
      });
      await openTopic();
      await pickMessageFormat(TOPIC, message.name, shared.name);
      return { ch, next, draft };
    };

    it("should keep the channel of a pointer whose new field fits its data type", async () => {
      const { ch, next, draft } = await switchTemperature("integer");
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toEqual([
          { field: next.key, channel: ch.key },
        ]),
      );
    });

    it("should wait for the data types of the stored channels before it binds", async () => {
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      const temperature = createField("temperature", "float");
      const entry = await createEntry({
        fields: [temperature, createField("pressure", "float")],
        bound: { [temperature.key]: ch.key },
      });
      // A new client has no channels cached, so the form fetches the stored one.
      const viewer = createTestClient();
      await viewer.connect();
      const { release } = holdRequests(viewer, "/channel/retrieve");
      await renderRead({
        entries: [entry],
        properties: {
          read: {
            [`${TOPIC}#${entry.messages[0].message}`]: {
              index: 0,
              channels: { "/temperature": ch.key },
            },
          },
        },
        as: viewer,
      });
      await openTopic();
      const add = await findListButton("Add data");
      const addField = await screen.findByRole("button", { name: "Add field" });
      const format = await findDialogTriggerByText(TOPIC);
      const read = await screen.findByRole<HTMLInputElement>("checkbox", {
        name: "Read temperature",
      });
      expect(add.getAttribute("aria-disabled")).toBe("true");
      expect(addField.getAttribute("aria-disabled")).toBe("true");
      expect(format.getAttribute("aria-disabled")).toBe("true");
      expect(read.disabled).toBe(true);
      const pressure = () => screen.findByRole("treeitem", { name: /^pressure/ });
      fireEvent.contextMenu(await pressure());
      await screen.findByText("Delete from ICD");
      expect(screen.queryByText("Enable")).toBeNull();
      release();
      await waitFor(() => {
        expect(add.getAttribute("aria-disabled")).toBeNull();
        expect(addField.getAttribute("aria-disabled")).toBeNull();
        expect(format.getAttribute("aria-disabled")).toBeNull();
        expect(read.disabled).toBe(false);
      });
      fireEvent.contextMenu(await pressure());
      await screen.findByText("Enable");
    });

    it("should give a new channel to a pointer whose new field does not fit its data type", async () => {
      const { next, draft } = await switchTemperature("string");
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toEqual([
          { field: next.key, channel: 0 },
        ]),
      );
    });

    it("should not bind the stored integer channel of a scaled field that starts to read", async () => {
      const ch = await client.channels.create({
        name: uniqueName("count"),
        dataType: DataType.INT64,
        virtual: true,
      });
      const count = icd.jsonFieldZ.parse({
        ...createField("count", "integer"),
        scale: 0.5,
      });
      const entry = await createEntry({ fields: [count], bound: {} });
      const { draft } = await renderRead({
        entries: [entry],
        properties: {
          read: {
            [`${TOPIC}#${entry.messages[0].message}`]: {
              index: 0,
              channels: { "/count": ch.key },
            },
          },
        },
      });
      await openTopic();
      const read = () =>
        screen.getByRole<HTMLInputElement>("checkbox", { name: "Read count" });
      await waitFor(() => expect(read().disabled).toBe(false));
      fireEvent.click(read());
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toEqual([
          { field: count.key, channel: 0 },
        ]),
      );
    });

    it("should add a new topic to the ICD that most topics read", async () => {
      const lone = await createEntry({ fields: [createField("temperature", "float")] });
      const pump = await createEntry({
        fields: [createField("pressure", "float")],
        topic: "plant/pump/1",
      });
      const twin = mqtt.plainReadEntryZ.parse({
        type: "plain",
        icd: pump.icd,
        topic: "plant/pump/2",
        messages: [{ message: pump.messages[0].message }],
      });
      const { draft } = await renderRead({ entries: [lone, pump, twin] });
      const dialog = await openAddData();
      fireEvent.click(dialog.getByRole("button", { name: "Add a topic by name" }));
      fireEvent.change(await screen.findByPlaceholderText("Topic"), {
        target: { value: "plant/pump/3" },
      });
      fireEvent.click(screen.getByRole("button", { name: "Add" }));
      await waitFor(async () => {
        const entries = (await retrieveEntries(draft.key)).map(plainOf);
        expect(entries).toHaveLength(4);
        expect(entries[3].icd).toBe(pump.icd);
        const { messages } = await client.icds.retrieve({ key: pump.icd });
        expect(messages.map(({ key }) => key)).toContain(
          entries[3].messages[0].message,
        );
      });
    });

    describe("past the first page of ICDs", () => {
      /**
       * Creates a key that ends in byte and six zero bytes. It lists ahead of every
       * random key, and after the keys of a lower byte.
       */
      const createKeyListedAt = (byte: string): icd.Key => {
        const key = createKeyEndingIn("0");
        return `${key.slice(0, 21)}${byte}${key.slice(23)}`;
      };

      /**
       * Creates one page of ICDs with no messages, ahead of every other ICD in key
       * order, and deletes them when the test finishes.
       */
      const createEmptyPage = async () => {
        const created = await client.icds.create(
          Array.from({ length: PAGE_SIZE }, () => ({
            key: createKeyListedAt("00"),
            name: uniqueName("empty"),
          })),
        );
        onTestFinished(
          async () => await client.icds.delete(created.map(({ key }) => key)),
        );
      };

      it("should name the message of an ICD outside the first page", async () => {
        await createEmptyPage();
        const entry = await createEntry({
          fields: [createField("temperature", "float")],
          icdKey: createKeyEndingIn("f"),
        });
        await renderRead({ entries: [entry] });
        await openTopic();
        await findDialogTriggerByText(TOPIC);
      });

      it("should find a message of an ICD outside the first page by its ICD name", async () => {
        await createEmptyPage();
        const entry = await createEntry({
          fields: [createField("temperature", "float")],
        });
        const { shared, message } = await createShared(
          [createField("pressure", "float")],
          createKeyEndingIn("f"),
        );
        const { draft } = await renderRead({ entries: [entry] });
        await openTopic();
        await pickMessageFormat(TOPIC, message.name, shared.name);
        await waitFor(async () =>
          expect(plainOf((await retrieveEntries(draft.key))[0]).icd).toBe(shared.key),
        );
      });

      it("should list the messages of the page after a page with no messages", async () => {
        await createEmptyPage();
        const icds: icd.Key[] = [];
        const tasks: string[] = [];
        // The Core deletes no ICD that a task uses.
        onTestFinished(async () => {
          await client.tasks.delete(tasks);
          await client.icds.delete(icds);
        });
        // The dialog opens on the message that the topic reads, and renders only the
        // rows near it. Its ICD lists right after the one under test.
        const entry = await createEntry({
          fields: [createField("temperature", "float")],
          icdKey: createKeyListedAt("02"),
        });
        icds.push(entry.icd);
        const { shared, message } = await createShared(
          [createField("pressure", "float")],
          createKeyListedAt("01"),
        );
        icds.push(shared.key);
        tasks.push((await renderRead({ entries: [entry] })).draft.key);
        await openTopic();
        fireEvent.click(await findDialogTriggerByText(TOPIC));
        const dialogs = await screen.findAllByRole("dialog");
        await within(dialogs[dialogs.length - 1]).findByText(message.name);
      });
    });
  });

  describe("channels", () => {
    it("should stop and start reading a field, keeping the channel of its pointer", async () => {
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      const temperature = createField("temperature", "float");
      const { draft } = await renderRead({
        fields: [temperature, createField("pressure", "float")],
        bound: { [temperature.key]: ch.key },
        properties: {
          read: { [TOPIC]: { index: 0, channels: { "/temperature": ch.key } } },
        },
      });
      await selectField("temperature");
      const box = await screen.findByRole("checkbox", { name: "Read temperature" });
      await screen.findByDisplayValue(ch.name);
      fireEvent.click(box);
      await waitFor(async () => expect(await retrieveBindings(draft.key)).toEqual([]));
      expect(screen.queryByDisplayValue(ch.name)).toBeNull();
      fireEvent.click(box);
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toEqual([
          { field: temperature.key, channel: ch.key },
        ]),
      );
      await screen.findByDisplayValue(ch.name);
    });

    it("should start reading a field again with the channel that a deploy in the open form stored", async () => {
      const time = createTimeField();
      const temperature = createField("temperature", "float");
      const { container, dev, draft } = await renderRead({
        fields: [time, temperature],
        index: time.key,
      });
      const created = await deploy(container, draft.key);
      const { channels } = await retrieveStored(dev.key, firstMessage(created));
      const ch = channels["/temperature"];
      expect(ch).not.toBe(0);
      await selectField("temperature");
      const box = await screen.findByRole("checkbox", { name: "Read temperature" });
      fireEvent.click(box);
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).not.toContainEqual(
          expect.objectContaining({ field: temperature.key }),
        ),
      );
      fireEvent.click(box);
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toContainEqual({
          field: temperature.key,
          channel: ch,
        }),
      );
      const again = await deploy(container, draft.key);
      expect(plainOf(again.config.entries[0]).messages[0].bindings).toContainEqual({
        field: temperature.key,
        channel: ch,
      });
      expect((await retrieveStored(dev.key, firstMessage(again))).channels).toEqual(
        channels,
      );
    });

    it("should stop and start reading a field through the context menu", async () => {
      const temperature = createField("temperature", "float");
      const { draft } = await renderRead({ fields: [temperature] });
      const item = () => screen.findByRole("treeitem", { name: /^temperature/ });
      fireEvent.contextMenu(await item());
      const disable = await screen.findByText("Disable");
      expect(screen.queryByText("Enable")).toBeNull();
      fireEvent.click(disable);
      await waitFor(async () => expect(await retrieveBindings(draft.key)).toEqual([]));
      fireEvent.contextMenu(await item());
      fireEvent.click(await screen.findByText("Enable"));
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toEqual([
          { field: temperature.key, channel: 0 },
        ]),
      );
    });

    it("should name the channel of a new field after the broker, topic, and field", async () => {
      const { dev } = await renderRead({
        fields: [createField("temperature", "float")],
      });
      await selectField("temperature");
      const name = await screen.findByDisplayValue(
        `${dev.name}_plant_oven_temperature`,
      );
      expect((name as HTMLInputElement).disabled).toBe(true);
      const item = screen.getByRole("treeitem", { name: /^temperature/ });
      expect(within(item).getByRole("img", { name: "New channel" })).toBeTruthy();
    });

    it("should offer only the data types that the kind of a field converts to", async () => {
      const count = createField("count", "integer");
      const { container, dev, draft } = await renderRead({ fields: [count] });
      await selectField("count");
      fireEvent.click(await findDialogTriggerByText("int64"));
      const dialogs = await screen.findAllByRole("dialog");
      const options = within(dialogs[dialogs.length - 1]);
      expect(options.getByText("float64")).toBeTruthy();
      expect(options.queryByText("uint8")).toBeNull();
      expect(options.queryByText("String")).toBeNull();
      fireEvent.click(options.getByText("int32"));
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toEqual([
          { field: count.key, channel: 0, dataType: "int32" },
        ]),
      );
      await deploy(container, draft.key);
      const { channels } = await retrieveStored(dev.key, firstMessage(draft));
      const ch = await client.channels.retrieve(channels["/count"]);
      expect(ch.dataType.toString()).toBe("int32");
    });

    it("should lock the data type of a field to that of its channel", async () => {
      const ch = await client.channels.create({
        name: uniqueName("count"),
        dataType: DataType.INT16,
        virtual: true,
      });
      const count = createField("count", "integer");
      await renderRead({ fields: [count], bound: { [count.key]: ch.key } });
      await selectField("count");
      await screen.findByDisplayValue(ch.name);
      expect(screen.getByText("Set on the channel")).toBeTruthy();
      await findDialogTriggerByText("int16");
    });

    it("should rename the live channel of a field", async () => {
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      const temperature = createField("temperature", "float");
      await renderRead({
        fields: [temperature],
        bound: { [temperature.key]: ch.key },
      });
      await selectField("temperature");
      const input = await screen.findByDisplayValue(ch.name);
      const renamed = uniqueName("oven_temperature");
      fireEvent.change(input, { target: { value: renamed } });
      fireEvent.blur(input);
      await waitFor(async () =>
        expect((await client.channels.retrieve(ch.key)).name).toBe(renamed),
      );
    });

    /** Deploys the task, then @returns the channel that the field count reads into. */
    const deployCount = async ({
      container,
      dev,
      draft,
    }: Awaited<ReturnType<typeof renderRead>>) => {
      await deploy(container, draft.key);
      const { channels } = await retrieveStored(dev.key, firstMessage(draft));
      return await client.channels.retrieve(channels["/count"]);
    };

    /** Creates the int64 channel that an integer field named count reads into. */
    const createCount = async () => {
      const ch = await client.channels.create({
        name: uniqueName("count"),
        dataType: DataType.INT64,
        virtual: true,
      });
      const count = createField("count", "integer");
      return { ch, count };
    };

    it("should keep a channel that the kind of its field no longer converts to, and replace it on deploy", async () => {
      const { ch, count } = await createCount();
      const entry = await createEntry({
        fields: [count],
        bound: { [count.key]: ch.key },
      });
      const rendered = await renderRead({
        entries: [entry],
        beforeRender: () => retype(client, messageOf(entry), count, "float"),
      });
      await selectField("count");
      await screen.findByDisplayValue(`${rendered.dev.name}_plant_oven_count`);
      expect(await retrieveBindings(rendered.draft.key)).toEqual([
        { field: count.key, channel: ch.key },
      ]);
      const replaced = await deployCount(rendered);
      expect(replaced.key).not.toBe(ch.key);
      expect(replaced.dataType.toString()).toBe("float64");
    });

    it("should warn at the field that its channel no longer fits it", async () => {
      const { ch, count } = await createCount();
      const entry = await createEntry({
        fields: [count],
        bound: { [count.key]: ch.key },
      });
      await renderRead({
        entries: [entry],
        beforeRender: () => retype(client, messageOf(entry), count, "float"),
      });
      await selectField("count");
      const help = await screen.findByText(
        "This field no longer fits its channel. Deploy creates a new channel for it.",
      );
      expect(help.classList).toContain("lyra--status-warning");
    });

    it("should say at the field that its data type no longer fits it", async () => {
      const count = createField("count", "integer");
      const entry = await createEntry({ fields: [count] });
      const [read] = entry.messages;
      const binding = { field: count.key, channel: 0, dataType: "int64" };
      await renderRead({
        entries: [{ ...entry, messages: [{ ...read, bindings: [binding] }] }],
        beforeRender: () => retype(client, messageOf(entry), count, "float"),
      });
      await selectField("count");
      await screen.findByText(
        "This field no longer fits this data type. Pick another.",
      );
    });

    it("should replace an integer channel with a float channel on deploy when its field gains a scale", async () => {
      const { ch, count } = await createCount();
      const entry = await createEntry({
        fields: [count],
        bound: { [count.key]: ch.key },
      });
      const rendered = await renderRead({ entries: [entry] });
      await selectField("count");
      await edit("Scale", "0.5");
      const replaced = await deployCount(rendered);
      expect(replaced.key).not.toBe(ch.key);
      expect(replaced.dataType.toString()).toBe("float64");
    });

    it("should drop the data type of a binding that a scaled field does not take on deploy", async () => {
      const { ch, count } = await createCount();
      const entry = await createEntry({
        fields: [count],
        bound: { [count.key]: ch.key },
      });
      const [read] = entry.messages;
      const binding = { field: count.key, channel: ch.key, dataType: "int64" };
      const rendered = await renderRead({
        entries: [{ ...entry, messages: [{ ...read, bindings: [binding] }] }],
      });
      await selectField("count");
      await screen.findByDisplayValue(ch.name);
      await edit("Scale", "0.5");
      const replaced = await deployCount(rendered);
      expect(replaced.dataType.toString()).toBe("float64");
      expect(await retrieveBindings(rendered.draft.key)).toEqual([
        { field: count.key, channel: replaced.key },
      ]);
    });

    it("should keep the index of a field that is no longer a timestamp, and say that the task cannot start", async () => {
      const timeCh = await createTimeChannel();
      const time = createTimeField();
      const temperature = createField("temperature", "float");
      const entry = await createEntry({
        fields: [time, temperature],
        index: time.key,
        bound: { [time.key]: timeCh.key, [temperature.key]: 0 },
      });
      const { draft } = await renderRead({
        entries: [entry],
        beforeRender: () =>
          retype(
            client,
            messageOf(entry),
            { ...createField("time", "float"), key: time.key },
            "float",
          ),
      });
      await screen.findByText("Task cannot start");
      expect(plainOf((await retrieveEntries(draft.key))[0]).messages[0]).toEqual({
        message: entry.messages[0].message,
        index: time.key,
        bindings: [
          { field: time.key, channel: timeCh.key },
          { field: temperature.key, channel: 0 },
        ],
      });
    });

    it("should stop reading a field that leaves the message format", async () => {
      const temperature = createField("temperature", "float");
      const pressure = createField("pressure", "float");
      const entry = await createEntry({ fields: [temperature, pressure] });
      const { draft } = await renderRead({ entries: [entry] });
      await screen.findByRole("checkbox", { name: "Read pressure" });
      await removeField(client, messageOf(entry), pressure);
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toEqual([
          { field: temperature.key, channel: 0 },
        ]),
      );
    });
  });

  describe("channel name preview", () => {
    /** Renders a task whose first topic reads temperature, then selects the field. */
    const renderTemperature = async (beforeRender?: RenderParams["beforeRender"]) => {
      const time = createTimeField();
      const { dev } = await renderRead({
        fields: [time, createField("temperature", "float")],
        index: time.key,
        beforeRender,
      });
      await selectField("temperature");
      return `${dev.name}_plant_oven_temperature`;
    };

    it("should preview a numbered name for a new channel whose name is taken", async () => {
      const name = await renderTemperature(
        async (dev) =>
          await client.channels.create({
            name: `${dev.name}_plant_oven_temperature`,
            dataType: DataType.FLOAT64,
            virtual: true,
          }),
      );
      await screen.findByDisplayValue(`${name}_2`);
    });

    it("should preview the plain name for a new channel whose name is free", async () => {
      const name = await renderTemperature();
      await screen.findByDisplayValue(name);
      expect(screen.queryByDisplayValue(`${name}_2`)).toBeNull();
    });

    it("should preview the plain name for a channel that replaces the one holding it", async () => {
      const time = await createTimeChannel();
      const countCh = await client.channels.create({
        name: uniqueName("count"),
        dataType: DataType.INT64,
        index: time.key,
      });
      const timeField = createTimeField();
      const temperature = createField("temperature", "float");
      const count = createField("count", "integer");
      const entry = await createEntry({
        fields: [timeField, temperature, count],
        index: timeField.key,
        bound: {
          [timeField.key]: time.key,
          [temperature.key]: 0,
          [count.key]: countCh.key,
        },
      });
      const { dev } = await renderRead({
        entries: [entry],
        beforeRender: async (dev) => {
          await retype(client, messageOf(entry), count, "float", temperature.key);
          await client.channels.rename(countCh.key, `${dev.name}_plant_oven_count`);
          await client.channels.create({
            name: `${dev.name}_plant_oven_temperature`,
            dataType: DataType.FLOAT64,
            virtual: true,
          });
        },
        properties: {
          read: { [TOPIC]: { index: time.key, channels: { "/count": countCh.key } } },
        },
      });
      // The numbered name of temperature shows that the plan of the message is done.
      await selectField("temperature");
      await screen.findByDisplayValue(`${dev.name}_plant_oven_temperature_2`);
      await selectField("count");
      await screen.findByDisplayValue(`${dev.name}_plant_oven_count`);
      expect(screen.queryByDisplayValue(`${dev.name}_plant_oven_count_2`)).toBeNull();
    });

    it("should preview a numbered name for a new index whose name is taken", async () => {
      const time = createTimeField();
      const { dev } = await renderRead({
        fields: [time, createField("temperature", "float")],
        index: time.key,
        beforeRender: async (dev) =>
          await client.channels.create({
            name: `${dev.name}_plant_oven_time`,
            dataType: DataType.TIMESTAMP,
            isIndex: true,
          }),
      });
      fireEvent.click(
        await screen.findByRole("treeitem", { name: /JSON.*plant\/oven/ }),
      );
      await screen.findByDisplayValue(`${dev.name}_plant_oven_time_2`);
    });

    it("should show the details of a topic that reads no messages", async () => {
      const format = await client.icds.create({
        name: uniqueName("format"),
        messages: [],
      });
      await renderRead({
        entries: [
          mqtt.plainReadEntryZ.parse({
            type: "plain",
            icd: format.key,
            topic: "plant/empty",
            messages: [],
          }),
        ],
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /plant\/empty/ }));
      await screen.findByDisplayValue("plant/empty");
    });

    it("should preview a numbered name for the new channel of a tag whose name is taken", async () => {
      const { dev } = await renderRead({
        entries: [createTagEntry("flow")],
        beforeRender: async (dev) =>
          await client.channels.create({
            name: `${dev.name}_plant_line1_flow`,
            dataType: DataType.FLOAT64,
            virtual: true,
          }),
      });
      fireEvent.click(
        await screen.findByRole("treeitem", { name: /SpB.*plant\/line1\/flow/ }),
      );
      await screen.findByPlaceholderText(`${dev.name}_plant_line1_flow_2`);
    });

    it("should preview a numbered name for a new channel of a text field whose name is taken", async () => {
      const level = createField("level", "float");
      const entry = await createEntry({ fields: [level] });
      const { icd: key, message } = messageOf(entry);
      await client.icds.dispatch(
        key,
        icd.set({
          path: ["messages", message, "payload"],
          value: icd.textPayloadZ.parse({
            format: "text",
            fields: [
              icd.textFieldZ.parse({
                key: level.key,
                name: "level",
                encoding: "delimited",
                position: 1,
              }),
            ],
          }),
        }),
      );
      const { dev } = await renderRead({
        entries: [entry],
        beforeRender: async ({ name }) =>
          await client.channels.create({
            name: `${name}_plant_oven_level`,
            dataType: DataType.FLOAT64,
            virtual: true,
          }),
      });
      await selectField("level");
      await screen.findByDisplayValue(`${dev.name}_plant_oven_level_2`);
    });
  });

  it("should say the numbered name that a typed tag channel name saves as", async () => {
    const typed = uniqueName("flow");
    const { dev } = await renderRead({
      entries: [createTagEntry("flow")],
      beforeRender: async () =>
        await client.channels.create({
          name: typed,
          dataType: DataType.FLOAT64,
          virtual: true,
        }),
    });
    fireEvent.click(
      await screen.findByRole("treeitem", { name: /SpB.*plant\/line1\/flow/ }),
    );
    const input = await screen.findByPlaceholderText(`${dev.name}_plant_line1_flow`);
    fireEvent.change(input, { target: { value: typed } });
    await screen.findByText(`Saves as ${typed}_2`);
  });

  it("should say the numbered name that a name typed in an earlier tag saves as", async () => {
    const typed = uniqueName("flow");
    const { dev } = await renderRead({
      entries: [createTagEntry("flow", { name: typed }), createTagEntry("level")],
    });
    fireEvent.click(
      await screen.findByRole("treeitem", { name: /SpB.*plant\/line1\/level/ }),
    );
    const input = await screen.findByPlaceholderText(`${dev.name}_plant_line1_level`);
    fireEvent.change(input, { target: { value: typed } });
    await screen.findByText(`Saves as ${typed}_2`);
  });

  it("should leave a disabled tag out of the numbering of typed names", async () => {
    const typed = uniqueName("flow");
    const { dev } = await renderRead({
      entries: [
        createTagEntry("flow", { name: typed, disabled: true }),
        createTagEntry("level", { name: typed }),
        createTagEntry("pressure"),
      ],
    });
    fireEvent.click(
      await screen.findByRole("treeitem", { name: /SpB.*plant\/line1\/pressure/ }),
    );
    const input = await screen.findByPlaceholderText(
      `${dev.name}_plant_line1_pressure`,
    );
    fireEvent.change(input, { target: { value: typed } });
    await screen.findByText(`Saves as ${typed}_2`);
  });

  it("should number the planned name of a field renamed in its ICD", async () => {
    const temperature = createField("temperature", "float");
    const later = await createEntry({ fields: [temperature], topic: "plant_oven" });
    const { dev } = await renderRead({
      entries: [
        await createEntry({ fields: [createField("pressure", "float")] }),
        later,
      ],
    });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^temperature/ }));
    await screen.findByDisplayValue(`${dev.name}_plant_oven_temperature`);
    const { message } = later.messages[0];
    await client.icds.dispatch(
      later.icd,
      icd.set({
        path: ["messages", message, "payload", "fields", temperature.key, "name"],
        value: "pressure",
      }),
    );
    await screen.findByDisplayValue(`${dev.name}_plant_oven_pressure_2`);
  });

  it("should preview its own name for each of two entries that read one message", async () => {
    const entry = await createEntry({ fields: [createField("temperature", "float")] });
    const { dev } = await renderRead({
      entries: [entry, { ...entry, key: uuid.create() }],
      beforeRender: async (dev) =>
        await client.channels.create({
          name: `${dev.name}_plant_oven_temperature`,
          dataType: DataType.FLOAT64,
          virtual: true,
        }),
    });
    const items = await screen.findAllByRole("treeitem", { name: /^temperature/ });
    fireEvent.click(items[1]);
    await screen.findByDisplayValue(`${dev.name}_plant_oven_temperature_3`);
    fireEvent.click(items[0]);
    await screen.findByDisplayValue(`${dev.name}_plant_oven_temperature_2`);
  });

  it("should preview a numbered name for a field whose name an earlier topic takes", async () => {
    const fields = () => [createField("temperature", "float")];
    const { dev } = await renderRead({
      entries: [
        await createEntry({ fields: fields(), topic: "plant/oven" }),
        await createEntry({ fields: fields(), topic: "plant_oven" }),
      ],
    });
    const items = await screen.findAllByRole("treeitem", { name: /^temperature/ });
    fireEvent.click(items[1]);
    await screen.findByDisplayValue(`${dev.name}_plant_oven_temperature_2`);
  });

  it("should move only the message that borrows a channel on another's index when its entry turns on", async () => {
    const time = await createTimeChannel();
    const createOnTime = async (name: string) =>
      await client.channels.create({
        name: uniqueName(name),
        dataType: DataType.FLOAT64,
        index: time.key,
      });
    const temperature = await createOnTime("temperature");
    const flow = await createOnTime("flow");
    const temperatureField = createField("temperature", "float");
    const entry = await createEntry({
      fields: [temperatureField],
      bound: { [temperatureField.key]: temperature.key },
    });
    await addMessage(entry, "status", [createField("flow", "float")], KIND_MATCH);
    // The second message took the channel that the first stores for /flow. The Core
    // checks only enabled entries, so a disabled entry can hold this state.
    entry.messages[1].bindings[0].channel = flow.key;
    entry.disabled = true;
    const channels = { "/temperature": temperature.key, "/flow": flow.key };
    const { container, draft } = await renderRead({
      entries: [entry],
      properties: {
        read: {
          [`${TOPIC}#${entry.messages[0].message}`]: { index: time.key, channels },
        },
      },
    });
    const item = await screen.findByRole("treeitem", { name: /JSON.*plant\/oven/ });
    fireEvent.click(within(item).getByRole("checkbox", { name: "Enabled" }));
    const created = await deploy(container, draft.key);
    const [first, second] = plainOf(created.config.entries[0]).messages;
    expect(first.bindings).toEqual([
      { field: temperatureField.key, channel: temperature.key },
    ]);
    const moved = await client.channels.retrieve(second.bindings[0].channel);
    expect(moved.key).not.toBe(flow.key);
    expect(moved.index).not.toBe(time.key);
  });

  describe("Sparkplug B entries", () => {
    it("should list a tag by its full path beside a plain entry", async () => {
      await renderRead({
        fields: [createField("temperature", "float")],
        entries: [
          createTagEntry("flow", { device: "pumpA" }),
          createTagEntry("Node Control/Rebirth"),
        ],
      });
      await screen.findByRole("treeitem", { name: /JSON.*plant\/oven/ });
      expect(
        screen.getByRole("treeitem", { name: /SpB.*plant\/line1\/pumpA\/flow/ }),
      ).toBeTruthy();
      expect(
        screen.getByRole("treeitem", {
          name: /SpB.*plant\/line1\/Node Control\/Rebirth/,
        }),
      ).toBeTruthy();
    });

    it("should focus the group of a tag added by name", async () => {
      await renderRead();
      const dialog = await openAddData();
      fireEvent.click(dialog.getByRole("button", { name: "Sparkplug B" }));
      fireEvent.click(await dialog.findByRole("button", { name: "Add a tag by name" }));
      const group = await screen.findByPlaceholderText("plant");
      await waitFor(() => expect(document.activeElement).toBe(group));
    });

    it("should add a tag by name and show its fields", async () => {
      const { draft } = await renderRead();
      const dialog = await openAddData();
      fireEvent.click(dialog.getByRole("button", { name: "Sparkplug B" }));
      fireEvent.click(await dialog.findByRole("button", { name: "Add a tag by name" }));
      await screen.findByText("Edge node");
      expect(screen.getByText("Group")).toBeTruthy();
      expect(screen.getByText("Data type")).toBeTruthy();
      expect(screen.queryByText("Timestamp")).toBeNull();
      const tag = screen.getByPlaceholderText("oven/temperature");
      fireEvent.change(tag, { target: { value: "zone 1/temperature" } });
      await waitFor(async () =>
        expect(await retrieveEntries(draft.key)).toMatchObject([
          { type: "sparkplug", tag: "zone 1/temperature", dataType: "float64" },
        ]),
      );
    });

    it("should add a picked tag once", async () => {
      const NODES = [{ group: "plant", edgeNode: "line1", devices: [] }];
      const TAG = {
        device: "",
        name: "flow",
        dataType: "float",
        value: "1",
        supported: true,
      };
      const { dev, draft } = await renderRead();
      const scanner = await openScanner(client, dev.rack);
      const browseTag = async () => {
        const dialog = await openAddData();
        await scanner.answer({ data: { topics: [], truncated: false } });
        fireEvent.click(dialog.getByRole("button", { name: "Sparkplug B" }));
        await scanner.answer({ data: { nodes: NODES, tags: [] } });
        await scanner.answer({ data: { nodes: [], tags: [TAG] } });
        await dialog.findByRole("checkbox", { name: "Record flow" });
        return dialog;
      };
      let dialog = await browseTag();
      fireEvent.click(dialog.getByRole("checkbox", { name: "Record flow" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 tag" }));
      await screen.findByText("Edge node");
      await waitFor(async () =>
        expect(await retrieveEntries(draft.key)).toMatchObject([
          {
            type: "sparkplug",
            group: "plant",
            edgeNode: "line1",
            tag: "flow",
            dataType: "float32",
          },
        ]),
      );
      dialog = await browseTag();
      expect(dialog.getByText("In task")).toBeTruthy();
      fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await act(async () => {});
      expect(screen.getAllByRole("treeitem", { name: /flow/ })).toHaveLength(1);
    });

    it("should count picked fields and tags in the button and summary", async () => {
      const { dev } = await renderRead();
      const scanner = await openScanner(client, dev.rack);
      const dialog = await openAddData();
      const topic = {
        topic: TOPIC,
        payload: '{"temperature": 1}',
        shapes: [
          {
            fields: [
              {
                pointer: "/temperature",
                type: "number",
                kind: "float",
                sample: "1",
                enumLabels: [],
                optional: false,
              },
            ],
            count: 1,
          },
        ],
        retained: true,
      };
      await scanner.answer({ data: { topics: [topic], truncated: false } });
      const temperature = await dialog.findByRole("checkbox", {
        name: "Record temperature",
      });
      expect(dialog.queryByText(/selected$/)).toBeNull();
      fireEvent.click(temperature);
      dialog.getByText("1 value from 1 topic selected");
      fireEvent.click(dialog.getByRole("button", { name: "Sparkplug B" }));
      expect(dialog.getByRole("button", { name: "Add 1 field" })).toBeTruthy();
      await scanner.answer({
        data: { nodes: [{ group: "plant", edgeNode: "line1", devices: [] }], tags: [] },
      });
      const tag = { device: "", name: "flow", dataType: "float", value: "1" };
      await scanner.answer({
        data: { nodes: [], tags: [{ ...tag, supported: true }] },
      });
      fireEvent.click(await dialog.findByRole("checkbox", { name: "Record flow" }));
      dialog.getByText("Select the tags to read. Each one becomes a channel.");
      expect(
        dialog.getByRole("button", { name: "Add 1 field and 1 tag" }),
      ).toBeTruthy();
      dialog.getByText("1 value from 1 topic and 1 Sparkplug B tag selected");
    });

    it("should lock the data type of a tag to that of its channel", async () => {
      const ch = await client.channels.create({
        name: uniqueName("mqtt_tag"),
        dataType: "string",
        virtual: true,
      });
      await renderRead({
        entries: [createTagEntry("mode", { channel: ch.key, dataType: "float64" })],
      });
      await screen.findByDisplayValue(ch.name);
      expect(screen.getByText("Set on the channel")).toBeTruthy();
      await findDialogTriggerByText("String");
    });
  });

  describe("deploying against a live Core", () => {
    it("should name the ICD of each plain entry in the redeploy tooltip", async () => {
      const temperature = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const pressure = await createEntry({
        fields: [createField("pressure", "float")],
        topic: "plant/press",
      });
      const { draft } = await renderRead({
        entries: [temperature, createTagEntry("level"), pressure],
      });
      const [a, b] = await retrieveNames(client, [temperature.icd, pressure.icd]);
      await reportTaskRunning(client, draft, "stale");
      await expectRedeployTooltip(
        `This task or the ICDs ${a} and ${b} changed since deploy. Redeploy to apply.`,
      );
    });

    it("should keep a failed deploy once the Core rehashes the task for an ICD edit that the deploy saved", async () => {
      const { container, draft } = await renderRead({
        fields: [createField("temperature", "float")],
        bound: {},
      });
      await selectField("temperature");
      const name = await screen.findByDisplayValue("temperature");
      fireEvent.change(name, { target: { value: "heat" } });
      fireEvent.blur(name);
      await clickFailedDeploy(container);
      // A new client reads the Core, not the cache of the form's client.
      const core = createTestClient();
      onTestFinished(async () => await core.close());
      const stored = await core.tasks.retrieve({ key: draft.key });
      expect(stored.configHash).not.toBe(draft.configHash);
      await waitFor(async () =>
        expect((await client.tasks.retrieve({ key: draft.key })).configHash).toBe(
          stored.configHash,
        ),
      );
      await act(async () => {});
      expect(
        within(container).getByText(`The task reads no fields of ${TOPIC}`),
      ).toBeTruthy();
    });

    it("should not deploy while the message format holds an invalid edit", async () => {
      const { container, dev } = await renderRead({
        fields: [createField("temperature", "float")],
      });
      await selectField("temperature");
      const name = await screen.findByDisplayValue("temperature");
      fireEvent.change(name, { target: { value: "" } });
      fireEvent.blur(name);
      await clickFailedDeploy(container);
      expect(await retrieveRead(dev.key)).toEqual({});
    });

    it.each([
      ["", "Topic is required"],
      ["plant/+", "Topic must not hold the wildcards + or #"],
    ])("should save the topic %j and refuse it on deploy", async (value, error) => {
      const { container, draft } = await renderRead({
        fields: [createField("temperature", "float")],
      });
      const topic = await screen.findByDisplayValue(TOPIC);
      fireEvent.change(topic, { target: { value } });
      fireEvent.blur(topic);
      await waitFor(async () =>
        expect(plainOf((await retrieveEntries(draft.key))[0]).topic).toBe(value),
      );
      await clickDeploy(container);
      const help = await screen.findByText(error);
      expect(help.closest(".lyra-input-help-text")).not.toBeNull();
      expect(help.closest(".lyra-input__item")).toBe(
        topic.closest(".lyra-input__item"),
      );
    });

    it("should put the deploy errors of a tag on its fields", async () => {
      const { container } = await renderRead({
        entries: [createTagEntry("", { group: "plant/a", edgeNode: "" })],
      });
      await screen.findByText("Edge node");
      await clickDeploy(container);
      await screen.findByText("Group must not hold /, +, or #");
      expect(screen.getByText("Edge node is required")).toBeTruthy();
      expect(screen.getByText("Tag is required")).toBeTruthy();
    });

    it("should create and bind an index channel and a data channel", async () => {
      const time = createTimeField();
      const temperature = createField("temperature", "float");
      const { container, dev, draft } = await renderRead({
        fields: [time, temperature],
        index: time.key,
      });
      const created = await deploy(container, draft.key);
      const { index, channels } = await retrieveStored(dev.key, firstMessage(draft));
      const indexCh = await client.channels.retrieve(index);
      expect(indexCh.isIndex).toBe(true);
      expect(indexCh.name).toBe(`${dev.name}_plant_oven_time`);
      const dataCh = await client.channels.retrieve(channels["/temperature"]);
      expect(dataCh.index).toBe(index);
      expect(dataCh.dataType.equals(DataType.FLOAT64)).toBe(true);
      expect(dataCh.name).toBe(`${dev.name}_plant_oven_temperature`);
      expect(plainOf(created.config.entries[0]).messages).toEqual([
        {
          message: expect.any(String),
          index: time.key,
          bindings: [
            { field: time.key, channel: index },
            { field: temperature.key, channel: dataCh.key },
          ],
        },
      ]);
    });

    it("should give a channel that two messages store to the first message alone", async () => {
      const time = await createTimeChannel();
      const level = await client.channels.create({
        name: uniqueName("level"),
        dataType: DataType.FLOAT64,
        index: time.key,
      });
      const entry = await createEntry({ fields: [createField("level", "float")] });
      const status = await addMessage(
        entry,
        "status",
        [createField("level", "float")],
        KIND_MATCH,
      );
      const stored = { index: time.key, channels: { "/level": level.key } };
      const { container, draft } = await renderRead({
        entries: [entry],
        properties: {
          read: {
            [`${TOPIC}#${entry.messages[0].message}`]: stored,
            [`${TOPIC}#${status.key}`]: stored,
          },
        },
      });
      const created = await deploy(container, draft.key);
      const [first, second] = plainOf(created.config.entries[0]).messages.map(
        ({ bindings }) => bindings[0].channel,
      );
      expect(first).toBe(level.key);
      expect(second).not.toBe(level.key);
      expect(second).toBeGreaterThan(0);
    });

    it("should create channels for the fields the task reads only", async () => {
      const temperature = createField("temperature", "float");
      const { container, dev, draft } = await renderRead({
        fields: [temperature, createField("pressure", "float")],
        bound: { [temperature.key]: 0 },
      });
      await deploy(container, draft.key);
      const { channels } = await retrieveStored(dev.key, firstMessage(draft));
      expect(Object.keys(channels)).toEqual(["/temperature"]);
    });

    it("should create virtual channels with no index for string fields", async () => {
      const mode = createField("mode", "string");
      const { container, dev, draft } = await renderRead({ fields: [mode] });
      await deploy(container, draft.key);
      const { index, channels } = await retrieveStored(dev.key, firstMessage(draft));
      expect(index).toBe(0);
      const ch = await client.channels.retrieve(channels["/mode"]);
      expect(ch.virtual).toBe(true);
      expect(ch.dataType.equals(DataType.STRING)).toBe(true);
    });

    it("should store a string field on the index of a number field", async () => {
      const { container, dev, draft } = await renderRead({
        fields: [createField("mode", "string"), createField("temperature", "float")],
      });
      await deploy(container, draft.key);
      const { index, channels } = await retrieveStored(dev.key, firstMessage(draft));
      const mode = await client.channels.retrieve(channels["/mode"]);
      expect(mode.virtual).toBe(false);
      expect(mode.index).toBe(index);
      expect(mode.dataType.equals(DataType.STRING)).toBe(true);
      expect((await client.channels.retrieve(channels["/temperature"])).index).toBe(
        index,
      );
    });

    it("should store a string field on the time of the payload", async () => {
      const time = createTimeField();
      const { container, dev, draft } = await renderRead({
        fields: [time, createField("mode", "string")],
        index: time.key,
      });
      await deploy(container, draft.key);
      const { index, channels } = await retrieveStored(dev.key, firstMessage(draft));
      const mode = await client.channels.retrieve(channels["/mode"]);
      expect(mode.virtual).toBe(false);
      expect(mode.index).toBe(index);
    });

    it("should store a streamed string field once its message reads a number", async () => {
      const mode = createField("mode", "string");
      const temperature = createField("temperature", "float");
      const { container, dev, draft } = await renderRead({
        fields: [mode, temperature],
        bound: { [mode.key]: 0 },
      });
      await deploy(container, draft.key);
      const [{ channel: streamed }] = await retrieveBindings(draft.key);
      expect((await client.channels.retrieve(streamed)).virtual).toBe(true);
      fireEvent.click(
        await screen.findByRole("checkbox", { name: "Read temperature" }),
      );
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toHaveLength(2),
      );
      await deploy(container, draft.key);
      const { index, channels } = await retrieveStored(dev.key, firstMessage(draft));
      const stored = await client.channels.retrieve(channels["/mode"]);
      expect(stored.virtual).toBe(false);
      expect(stored.index).toBe(index);
      const name = `${dev.name}_plant_oven_mode`;
      expect(stored.name).toBe(name);
      expect((await client.channels.retrieve(streamed)).name).toBe(`${name}_2`);
    });

    it("should show a new channel for a streamed field while its message reads a number", async () => {
      const mode = createField("mode", "string");
      const { container, dev, draft } = await renderRead({
        fields: [
          mode,
          createField("label", "string"),
          createField("temperature", "float"),
        ],
        bound: { [mode.key]: 0 },
        beforeRender: async (dev) =>
          await client.channels.create({
            name: `${dev.name}_plant_oven_label`,
            dataType: DataType.STRING,
            virtual: true,
          }),
      });
      await deploy(container, draft.key);
      const isNew = () =>
        within(screen.getByRole("treeitem", { name: /^mode/ })).queryByRole("img", {
          name: "New channel",
        });
      // The form holds the deployed channel.
      await waitFor(() => expect(isNew()).toBeNull());
      const temperature = await screen.findByRole("checkbox", {
        name: "Read temperature",
      });
      fireEvent.click(temperature);
      await waitFor(() => expect(isNew()).not.toBeNull());
      await selectField("mode");
      const name = await screen.findByDisplayValue(`${dev.name}_plant_oven_mode`);
      await waitFor(() => expect((name as HTMLInputElement).disabled).toBe(true));
      fireEvent.click(temperature);
      fireEvent.click(await screen.findByRole("checkbox", { name: "Read label" }));
      await selectField("label");
      // Only a finished plan numbers the taken name.
      await screen.findByDisplayValue(`${dev.name}_plant_oven_label_2`);
      expect(isNew()).toBeNull();
    });

    it("should keep a streamed channel when its message stops reading a number before a deploy", async () => {
      const mode = createField("mode", "string");
      const { container, dev, draft } = await renderRead({
        fields: [mode, createField("temperature", "float")],
        bound: { [mode.key]: 0 },
      });
      await deploy(container, draft.key);
      const [{ channel: streamed }] = await retrieveBindings(draft.key);
      const temperature = await screen.findByRole("checkbox", {
        name: "Read temperature",
      });
      fireEvent.click(temperature);
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toHaveLength(2),
      );
      fireEvent.click(temperature);
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toHaveLength(1),
      );
      await deploy(container, draft.key);
      expect((await retrieveBindings(draft.key))[0].channel).toBe(streamed);
      const ch = await client.channels.retrieve(streamed);
      expect(ch.virtual).toBe(true);
      expect(ch.name).toBe(`${dev.name}_plant_oven_mode`);
    });

    it("should keep storing a message that comes to read only strings", async () => {
      const temperature = createField("temperature", "float");
      const label = createField("label", "string");
      const { container, dev, draft } = await renderRead({
        fields: [createField("mode", "string"), temperature, label],
        bound: { [temperature.key]: 0 },
      });
      fireEvent.click(await screen.findByRole("checkbox", { name: "Read mode" }));
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toHaveLength(2),
      );
      await deploy(container, draft.key);
      const { index } = await retrieveStored(dev.key, firstMessage(draft));
      fireEvent.click(
        await screen.findByRole("checkbox", { name: "Read temperature" }),
      );
      fireEvent.click(await screen.findByRole("checkbox", { name: "Read label" }));
      await waitFor(async () =>
        expect((await retrieveBindings(draft.key)).map(({ field }) => field)).toEqual([
          expect.any(String),
          label.key,
        ]),
      );
      await deploy(container, draft.key);
      const { channels } = await retrieveStored(dev.key, firstMessage(draft));
      const stored = await client.channels.retrieve(channels["/label"]);
      expect(stored.virtual).toBe(false);
      expect(stored.index).toBe(index);
    });

    it("should not fall back to a stored streamed channel once its message reads a number", async () => {
      const [boundCh, storedCh] = await client.channels.create([
        { name: uniqueName("mode"), dataType: DataType.STRING, virtual: true },
        { name: uniqueName("mode"), dataType: DataType.STRING, virtual: true },
      ]);
      const mode = createField("mode", "string");
      const temperature = createField("temperature", "float");
      const { container, dev, draft } = await renderRead({
        fields: [mode, temperature],
        bound: { [mode.key]: boundCh.key, [temperature.key]: 0 },
        properties: {
          read: { [TOPIC]: { index: 0, channels: { "/mode": storedCh.key } } },
        },
      });
      await deploy(container, draft.key);
      const { index, channels } = await retrieveStored(dev.key, firstMessage(draft));
      const stored = await client.channels.retrieve(channels["/mode"]);
      expect(stored.virtual).toBe(false);
      expect(stored.index).toBe(index);
      expect((await retrieveBindings(draft.key))[0].channel).toBe(stored.key);
    });

    it("should keep a number field bound to a virtual channel", async () => {
      const temperature = createField("temperature", "float");
      const streamed = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      const { container, draft } = await renderRead({
        fields: [temperature],
        bound: { [temperature.key]: streamed.key },
      });
      await deploy(container, draft.key);
      expect((await retrieveBindings(draft.key))[0].channel).toBe(streamed.key);
    });

    it("should store a streamed field whose kind changes to a number", async () => {
      const streamed = await client.channels.create({
        name: uniqueName("mode"),
        dataType: DataType.STRING,
        virtual: true,
      });
      const mode = createField("mode", "string");
      const entry = await createEntry({
        fields: [mode],
        bound: { [mode.key]: streamed.key },
      });
      const { container, draft } = await renderRead({
        entries: [entry],
        beforeRender: () => retype(client, messageOf(entry), mode, "float"),
        properties: {
          read: { [TOPIC]: { index: 0, channels: { "/mode": streamed.key } } },
        },
      });
      const created = await deploy(container, draft.key);
      const [{ channel }] = plainOf(created.config.entries[0]).messages[0].bindings;
      const stored = await client.channels.retrieve(channel);
      expect(stored.virtual).toBe(false);
      expect(stored.dataType.equals(DataType.FLOAT64)).toBe(true);
    });

    it("should refuse a topic whose message is gone", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const { container, dev, statuses } = await renderRead({
        entries: [entry],
        beforeRender: () => removeMessage(entry),
      });
      await screen.findByText("Message not found");
      await clickDeploy(container);
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({
            message: "Failed to start task",
            description: `The message of ${TOPIC} is missing`,
          }),
        ),
      );
      expect(await retrieveRead(dev.key)).toEqual({});
    });

    it("should refuse a topic that reads no fields", async () => {
      const { container, statuses } = await renderRead({
        fields: [createField("temperature", "float")],
        bound: {},
      });
      await clickDeploy(container);
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({
            message: "Failed to start task",
            description: `The task reads no fields of ${TOPIC}`,
          }),
        ),
      );
    });

    it("should time and deploy each message of a topic on its own, named after its topic", async () => {
      const time = createTimeField();
      const entry = await createEntry({
        fields: [createField("temperature", "float"), time],
      });
      const status = await addMessage(
        entry,
        "status",
        [createField("mode", "string")],
        KIND_MATCH,
      );
      const later = entry.messages[1];
      const { container, dev, draft } = await renderRead({ entries: [entry] });
      fireEvent.click(await screen.findByRole("treeitem", { name: TOPIC }));
      fireEvent.click(await screen.findByRole("button", { name: "Payload value" }));
      await waitFor(async () =>
        expect(plainOf((await retrieveEntries(draft.key))[0]).messages).toEqual([
          { ...entry.messages[0], index: time.key },
          later,
        ]),
      );
      const created = await deploy(container, draft.key);
      const [, deployed] = plainOf(created.config.entries[0]).messages;
      const { index, channels } = await retrieveStored(dev.key, status.key);
      expect(index).toBe(0);
      expect(deployed.index).toBeUndefined();
      expect(deployed.bindings[0].channel).toBe(channels["/mode"]);
      const ch = await client.channels.retrieve(channels["/mode"]);
      expect(ch.name).toBe(`${dev.name}_plant_oven_mode`);
    });

    it("should replace the stored channel of a field whose kind changed and keep its name", async () => {
      const time = await createTimeChannel();
      const [temperatureCh, countCh] = await client.channels.create([
        {
          name: uniqueName("temperature"),
          dataType: DataType.FLOAT64,
          index: time.key,
        },
        { name: uniqueName("count"), dataType: DataType.INT64, index: time.key },
      ]);
      const timeField = createTimeField();
      const temperature = createField("temperature", "float");
      const count = createField("count", "integer");
      const entry = await createEntry({
        fields: [timeField, temperature, count],
        index: timeField.key,
        bound: {
          [timeField.key]: time.key,
          [temperature.key]: temperatureCh.key,
          [count.key]: countCh.key,
        },
      });
      const { container, dev, draft } = await renderRead({
        entries: [entry],
        beforeRender: () =>
          retype(client, messageOf(entry), count, "float", temperature.key),
        properties: {
          read: {
            [TOPIC]: {
              index: time.key,
              channels: { "/temperature": temperatureCh.key, "/count": countCh.key },
            },
          },
        },
      });
      const name = `${dev.name}_plant_oven_count`;
      await client.channels.rename(countCh.key, name);
      const created = await deploy(container, draft.key);
      const { channels } = await retrieveStored(dev.key, firstMessage(draft));
      expect(channels["/temperature"]).toBe(temperatureCh.key);
      expect(channels["/count"]).not.toBe(countCh.key);
      const replaced = await client.channels.retrieve(channels["/count"]);
      expect(replaced.dataType.equals(DataType.FLOAT64)).toBe(true);
      expect(replaced.index).toBe(time.key);
      expect(replaced.name).toBe(name);
      expect((await client.channels.retrieve(countCh.key)).name).toBe(`${name}_2`);
      expect(plainOf(created.config.entries[0]).messages[0].bindings).toEqual([
        { field: timeField.key, channel: time.key },
        { field: temperature.key, channel: temperatureCh.key },
        { field: count.key, channel: replaced.key },
      ]);
    });

    it("should not reuse a stored channel that another field reads", async () => {
      const time = await createTimeChannel();
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        index: time.key,
      });
      const temperature = createField("temperature", "float");
      const entry = await createEntry({
        fields: [temperature],
        bound: { [temperature.key]: ch.key },
      });
      const { container, dev, draft, statuses } = await renderRead({
        entries: [entry],
        beforeRender: () => repoint(entry, temperature, "oven"),
        properties: {
          read: { [TOPIC]: { index: time.key, channels: { "/temperature": ch.key } } },
        },
      });
      await screen.findByRole("checkbox", { name: "Read oven" });
      await addFields(dev.rack, TOPIC, "temperature");
      const added = await waitFor(async () => {
        const bindings = await retrieveBindings(draft.key);
        expect(bindings).toEqual([
          { field: temperature.key, channel: ch.key },
          { field: expect.any(String), channel: 0 },
        ]);
        return bindings[1].field;
      });
      expect(statuses).toEqual([]);
      const created = await deploy(container, draft.key);
      const { channels } = await retrieveStored(dev.key, firstMessage(draft));
      expect(channels["/temperature"]).not.toBe(ch.key);
      expect(plainOf(created.config.entries[0]).messages[0].bindings).toEqual([
        { field: temperature.key, channel: ch.key },
        { field: added, channel: channels["/temperature"] },
      ]);
    });

    it("should keep the stored index of a message after the message before it is removed", async () => {
      const [before, own] = await Promise.all([
        createTimeChannel(),
        createTimeChannel(),
      ]);
      const valueCh = await client.channels.create({
        name: uniqueName("value"),
        dataType: DataType.FLOAT64,
        index: own.key,
      });
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const time = createTimeField();
      const value = createField("value", "float");
      const status = await addMessage(entry, "status", [time, value], KIND_MATCH);
      const bindings = [
        { field: time.key, channel: own.key },
        { field: value.key, channel: valueCh.key },
      ];
      entry.messages = [{ message: status.key, index: time.key, bindings }];
      const { container, draft } = await renderRead({
        entries: [entry],
        properties: {
          read: {
            [TOPIC]: { index: before.key, channels: {} },
            [`${TOPIC}#${status.key}`]: {
              index: own.key,
              channels: { "/value": valueCh.key },
            },
          },
        },
      });
      const created = await deploy(container, draft.key);
      expect(plainOf(created.config.entries[0]).messages[0].bindings).toEqual(bindings);
    });

    it("should move the channels stored under a topic to the message that binds them", async () => {
      const time = await createTimeChannel();
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        index: time.key,
      });
      const temperature = createField("temperature", "float");
      const entry = await createEntry({
        fields: [temperature],
        bound: { [temperature.key]: ch.key },
      });
      const stored = { index: time.key, channels: { "/temperature": ch.key } };
      const { container, dev, draft } = await renderRead({
        entries: [entry],
        properties: { read: { [TOPIC]: stored } },
      });
      await deploy(container, draft.key);
      expect(await retrieveRead(dev.key)).toEqual({
        [`${TOPIC}#${entry.messages[0].message}`]: stored,
      });
    });

    it("should create no channel when a later message fails to plan", async () => {
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      await addMessage(entry, "later", [createField("rejected", "float")], {
        ...KIND_MATCH,
        value: "later",
      });
      const error = vi.spyOn(console, "error").mockImplementation(() => {});
      onTestFinished(() => error.mockRestore());
      const { container, dev, statuses } = await renderRead({ entries: [entry] });
      // Only the plan of the later message names a channel after its field.
      const reject = rejectRequests(
        client,
        (target, req) =>
          target === "/channel/retrieve" && JSON.stringify(req).includes("rejected"),
        new Error("plan failed"),
      );
      try {
        await clickFailedDeploy(container);
      } finally {
        reject.mockRestore();
      }
      expect(statuses).toContainEqual(START_FAILURE);
      const made = await client.channels.retrieve({ searchTerm: dev.name });
      expect(
        made.map(({ name }) => name).filter((n) => n.startsWith(dev.name)),
      ).toEqual([]);
    });

    it("should store the channels under a topic for their message when an earlier message fails", async () => {
      const time = await createTimeChannel();
      const createFloat = async (name: string) =>
        await client.channels.create({
          name: uniqueName(name),
          dataType: DataType.FLOAT64,
          index: time.key,
        });
      const value = await createFloat("value");
      const notIndex = await createFloat("not_index");
      const entry = await createEntry({
        fields: [createField("temperature", "float")],
      });
      const match = (value: string): icd.JSONMatch => ({ ...KIND_MATCH, value });
      const failing = await addMessage(
        entry,
        "failing",
        [createField("pressure", "float")],
        match("failing"),
      );
      const valueField = createField("value", "float");
      const owner = await addMessage(entry, "owner", [valueField], match("owner"));
      entry.messages[2].bindings = [{ field: valueField.key, channel: value.key }];
      const legacy = { index: time.key, channels: { "/value": value.key } };
      const { container, dev, statuses } = await renderRead({
        entries: [entry],
        properties: {
          read: {
            [TOPIC]: legacy,
            [`${TOPIC}#${failing.key}`]: { index: notIndex.key, channels: {} },
          },
        },
      });
      await clickDeploy(container);
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({ message: "Failed to start task" }),
        ),
      );
      const read = await retrieveRead(dev.key);
      expect(read[`${TOPIC}#${owner.key}`]).toEqual(legacy);
      expect(read).not.toHaveProperty(TOPIC);
    });

    it("should give the index stored under a topic to an enabled entry before a disabled one", async () => {
      const time = await createTimeChannel();
      const [a, b] = await client.channels.create([
        { name: uniqueName("a"), dataType: DataType.FLOAT64, index: time.key },
        { name: uniqueName("b"), dataType: DataType.FLOAT64, index: time.key },
      ]);
      const aField = createField("a", "float");
      const disabled = await createEntry({
        fields: [aField],
        bound: { [aField.key]: a.key },
      });
      disabled.disabled = true;
      const bField = createField("b", "float");
      const enabled = await createEntry({
        fields: [bField],
        bound: { [bField.key]: b.key },
      });
      const legacy = { index: time.key, channels: { "/a": a.key, "/b": b.key } };
      const { container, dev, draft } = await renderRead({
        entries: [disabled, enabled],
        properties: { read: { [TOPIC]: legacy } },
      });
      const created = await deploy(container, draft.key);
      expect(plainOf(created.config.entries[1]).messages[0].bindings[0].channel).toBe(
        b.key,
      );
      const read = await retrieveRead(dev.key);
      expect(read).not.toHaveProperty(TOPIC);
      expect(read[`${TOPIC}#${disabled.messages[0].message}`]).toEqual({
        index: 0,
        channels: { "/a": a.key },
      });
      expect(read[`${TOPIC}#${enabled.messages[0].message}`]).toEqual(legacy);
    });

    it("should read a new index field into the index stored under the topic before a disabled entry", async () => {
      const time = await createTimeChannel();
      const [a, b] = await client.channels.create([
        { name: uniqueName("a"), dataType: DataType.FLOAT64, index: time.key },
        { name: uniqueName("b"), dataType: DataType.FLOAT64, index: time.key },
      ]);
      const aField = createField("a", "float");
      const disabled = await createEntry({
        fields: [aField],
        bound: { [aField.key]: a.key },
      });
      disabled.disabled = true;
      const bField = createField("b", "float");
      const stamp = createTimeField();
      const enabled = await createEntry({
        fields: [bField, stamp],
        bound: { [bField.key]: b.key },
      });
      const legacy = { index: time.key, channels: { "/a": a.key, "/b": b.key } };
      const { draft } = await renderRead({
        entries: [disabled, enabled],
        properties: { read: { [TOPIC]: legacy } },
      });
      const topics = await screen.findAllByRole("treeitem", {
        name: new RegExp(TOPIC),
      });
      fireEvent.click(topics[topics.length - 1]);
      fireEvent.click(await screen.findByRole("button", { name: "Payload value" }));
      await waitFor(async () =>
        expect(
          plainOf((await retrieveEntries(draft.key))[1]).messages[0].bindings,
        ).toContainEqual({ field: stamp.key, channel: time.key }),
      );
    });

    it("should not give a new entry the stored channel that a disabled entry binds", async () => {
      const time = await createTimeChannel();
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        index: time.key,
      });
      const temperature = createField("temperature", "float");
      const disabled = await createEntry({
        fields: [temperature],
        bound: { [temperature.key]: ch.key },
      });
      disabled.disabled = true;
      // Two enabled entries cannot read one topic.
      const kiln = "plant/kiln";
      const entry = {
        ...disabled,
        key: uuid.create(),
        topic: kiln,
        disabled: false,
        messages: disabled.messages.map((read) => ({
          ...read,
          bindings: read.bindings.map((b) => ({ ...b, channel: 0 })),
        })),
      };
      const { message } = entry.messages[0];
      const { container, draft } = await renderRead({
        entries: [disabled, entry],
        properties: {
          read: {
            [`${kiln}#${message}`]: {
              index: time.key,
              channels: { "/temperature": ch.key },
            },
          },
        },
      });
      const created = await deploy(container, draft.key);
      const bound = plainOf(created.config.entries[1]).messages[0].bindings[0].channel;
      expect(bound).not.toBe(0);
      expect(bound).not.toBe(ch.key);
      await reportTaskStopped(client, created.payload);
      fireEvent.contextMenu(
        await screen.findByRole("treeitem", { name: new RegExp(TOPIC) }),
      );
      fireEvent.click(await screen.findByText("Enable"));
      const enabled = await deploy(container, draft.key);
      const [first, second] = enabled.config.entries.map(plainOf);
      expect(first.disabled).toBe(false);
      expect(first.messages[0].bindings[0].channel).toBe(ch.key);
      expect(second.messages[0].bindings[0].channel).toBe(bound);
    });

    it("should not give an entry the stored channel that a disabled tag binds", async () => {
      const time = await createTimeChannel();
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        index: time.key,
      });
      const temperature = createField("temperature", "float");
      const entry = await createEntry({ fields: [temperature] });
      const { message } = entry.messages[0];
      const { container, draft } = await renderRead({
        entries: [createTagEntry("flow", { channel: ch.key, disabled: true }), entry],
        properties: {
          read: {
            [`${TOPIC}#${message}`]: {
              index: time.key,
              channels: { "/temperature": ch.key },
            },
          },
        },
      });
      const created = await deploy(container, draft.key);
      const bound = plainOf(created.config.entries[1]).messages[0].bindings[0].channel;
      expect(bound).not.toBe(0);
      expect(bound).not.toBe(ch.key);
      expect(sparkplugOf(created.config.entries[0]).channel).toBe(ch.key);
    });

    it("should create an index and a data channel for each tag", async () => {
      const { container, dev, draft } = await renderRead({
        entries: [
          createTagEntry("zone 1/temperature", { device: "ovenA" }),
          createTagEntry("flow", { dataType: "float32" }),
        ],
      });
      const created = await deploy(container, draft.key);
      const updated = await client.devices.retrieve({
        key: dev.key,
        schemas: MQTT.Device.SCHEMAS,
      });
      const [deviceTag, nodeTag] = created.config.entries.map(sparkplugOf);
      const dataCh = await client.channels.retrieve(deviceTag.channel);
      const flowCh = await client.channels.retrieve(nodeTag.channel);
      expect(flowCh.index).not.toBe(dataCh.index);
      expect(updated.properties.read).toEqual({
        "spBv1.0/plant/line1/ovenA/zone 1/temperature": {
          index: dataCh.index,
          channels: { "": deviceTag.channel },
        },
        "spBv1.0/plant/line1//flow": {
          index: flowCh.index,
          channels: { "": nodeTag.channel },
        },
      });
      const prefix = `${dev.name}_plant_line1_ovenA_zone_1_temperature`;
      expect(dataCh.name).toBe(prefix);
      expect((await client.channels.retrieve(dataCh.index)).name).toBe(
        `${prefix}_time`,
      );
      expect(flowCh.name).toBe(`${dev.name}_plant_line1_flow`);
      expect(flowCh.dataType.toString()).toBe("float32");
    });

    it("should number a typed name that an earlier tag takes", async () => {
      const name = uniqueName("temperature");
      const { container, draft } = await renderRead({
        entries: [createTagEntry("flow", { name }), createTagEntry("level", { name })],
      });
      const created = await deploy(container, draft.key);
      const names = await Promise.all(
        created.config.entries.map(
          async (e) => (await client.channels.retrieve(sparkplugOf(e).channel)).name,
        ),
      );
      expect(names).toEqual([name, `${name}_2`]);
    });

    it("should reuse the channel of a tag that the device stores", async () => {
      const first = await renderRead({ entries: [createTagEntry("flow")] });
      const deployed = await deploy(first.container, first.draft.key);
      const [stored] = deployed.config.entries.map(sparkplugOf);
      first.unmount();
      const config = MQTT.Task.READ_SCHEMAS.config.parse({
        device: deployed.config.device,
        entries: [createTagEntry("flow")],
      });
      const second = await client.tasks.create(
        { name: "MQTT read task", type: MQTT.Task.READ_TYPE, config },
        MQTT.Task.READ_SCHEMAS,
      );
      const rendered = await renderTaskFormTab(MQTT.Task.FORMS[MQTT.Task.READ_TYPE], {
        client,
        taskKey: second.key,
      });
      const created = await deploy(rendered.container, second.key);
      expect(sparkplugOf(created.config.entries[0]).channel).toBe(stored.channel);
    });
  });
});

describe("plotChannels", () => {
  it("should find the bound channels and fields of enabled plain entries and enabled Sparkplug tags", () => {
    const plotChannels = MQTT.Task.INTEGRATION.plotChannels?.[MQTT.Task.READ_TYPE];
    assertDefined(plotChannels, "read tasks have no channels to plot");
    const plain = (disabled: boolean, ...channels: number[][]) => ({
      type: "plain",
      disabled,
      icd: uuid.create(),
      messages: channels.map((keys) => ({
        message: uuid.create(),
        bindings: keys.map((channel) => ({ field: uuid.create(), channel })),
      })),
    });
    const read = plain(false, [1, 0], [2]);
    const config = {
      entries: [
        read,
        plain(true, [3]),
        { type: "sparkplug", channel: 4 },
        { type: "sparkplug", channel: 5, disabled: true },
      ],
    };
    const plotted = plotChannels(config);
    expect(plotted.map(({ channel }) => channel)).toEqual([1, 0, 2, 4]);
    expect(plotted[2].field).toEqual({
      icd: read.icd,
      message: read.messages[1].message,
      key: read.messages[1].bindings[0].field,
    });
    expect(plotted[3].field).toBeUndefined();
  });
});
