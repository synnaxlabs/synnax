// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd, kafka, type Synnax, task } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
  holdRequests,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { treatment } from "@synnaxlabs/lyra/styletest";
import {
  array,
  DataType,
  type json,
  payload,
  TimeSpan,
  TimeStamp,
  uuid,
} from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterAll, beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";
import { server, userEvent } from "vitest/browser";

import { Kafka } from "@/feature/kafka";
import {
  browseOf,
  createInferredField,
  createKafkaCluster,
  createScanTask,
  listTopic,
  sampleOfTopic,
} from "@/feature/kafka/testutil";
import { ICD } from "@/platform/icd";
import {
  createFirstKey,
  createICDClient,
  createICDReaderClient,
  createSecondKey,
  holdBatches,
  pickMessage as pickNamedMessage,
  pickMessageFormat,
  pickNewMessage,
  retrieveNames,
  retrieveStoredStates,
  retype,
  searchMessageFormats,
} from "@/platform/icd/testutil";
import {
  answerCommand,
  answerCommandsUntil,
  awaitCommand,
  clickDeploy,
  clickListButton,
  type CommandAnswer,
  deployAndAwaitTask,
  expectRedeployTooltip,
  findDetailsButton,
  findDetailsPane,
  findListButton,
  preloadForms,
  renderTaskFormTab,
  reportTaskRunning,
  reportTaskStopped,
} from "@/platform/task/testutil";
import { findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

const REFUSED = "unable to dial: dial tcp 127.0.0.1:9092: connect: connection refused";
const TLS_HINT =
  "Check that the TLS and SASL settings match the listener of the broker.";

await preloadForms(Kafka.Task.FORMS);

const TOPIC = "oven";

const createField = (name: string, kind: payload.Kind): icd.JSONField =>
  icd.jsonFieldZ.parse({ name, pointer: `/${name}`, type: kind });

const createTimeField = (): icd.JSONField =>
  icd.jsonFieldZ.parse({
    name: "time",
    pointer: "/time",
    type: "timestamp",
    timeFormat: "unix_ms",
  });

interface RecordParams {
  /** The fields of the record's message format. */
  fields: icd.JSONField[];
  recordKey?: string;
  time?: string;
  /** The channel of each field the task reads, by field key. All fields by default. */
  bound?: Record<string, number>;
  /** The match rule of the record's message. */
  match?: icd.JSONMatch;
}

interface RenderParams extends Partial<RecordParams> {
  /** The records of TOPIC that the task reads after the one that the fields make. */
  records?: Kafka.Task.ReadRecord[];
  /** The topics that the task reads after TOPIC. */
  topics?: Kafka.Task.ReadTopic[];
  /** The task holds no topics, as a new task does. */
  empty?: boolean;
  /**
   * Runs after the task is saved, before the form opens. The Core saves no task that an
   * ICD edit here would make invalid.
   */
  beforeRender?: (dev: kafka.cluster.Cluster) => Promise<unknown>;
  /** The client the form runs as. */
  as?: Synnax;
}

/** Creates an ICD that holds one message, and a record that reads it. */
const createRecord = async ({
  fields,
  recordKey = "",
  time,
  bound = Object.fromEntries(fields.map(({ key }) => [key, 0])),
  match,
}: RecordParams): Promise<Kafka.Task.ReadRecord> => {
  const message: icd.Message = {
    key: uuid.create(),
    name: recordKey === "" ? "Any key" : recordKey,
    payload: { format: "json", match, fields },
  };
  const format = await client.icds.create({
    name: uniqueName("format"),
    messages: [message],
  });
  const bindings = Object.entries(bound).map(([field, channel]) => ({
    field,
    channel,
  }));
  return kafka.readRecordZ.parse({
    icd: format.key,
    recordKey,
    messages: [{ message: message.key, time, bindings }],
  });
};

// The form body renders against a configured cluster only.
const renderRead = async ({
  fields,
  recordKey,
  time,
  bound,
  match,
  records = [],
  topics = [],
  empty = false,
  beforeRender,
  as,
}: RenderParams = {}) => {
  const dev = await createKafkaCluster(client);
  const first =
    fields == null
      ? []
      : [await createRecord({ fields, recordKey, time, bound, match })];
  const config = Kafka.Task.READ_SCHEMAS.config.parse({
    device: dev.key,
    topics: empty ? [] : [{ name: TOPIC, records: [...first, ...records] }, ...topics],
  });
  const draft = await client.tasks.create(
    { name: "Kafka read task", type: Kafka.Task.READ_TYPE, config },
    Kafka.Task.READ_SCHEMAS,
  );
  await beforeRender?.(dev);
  const statuses: Status.NotificationSpec[] = [];
  const result = await renderTaskFormTab(Kafka.Task.FORMS[Kafka.Task.READ_TYPE], {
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

/** @returns the records of every topic of the task, in order. */
const retrieveRecords = async (key: string) =>
  (
    await client.tasks.retrieve({ key, schemas: Kafka.Task.READ_SCHEMAS })
  ).config.topics.flatMap(({ records }) => records);

/** @returns the bindings of the first message of the first record. */
const retrieveBindings = async (key: string) =>
  (await retrieveRecords(key))[0].messages[0].bindings;

const deploy = async (container: HTMLElement, key: string) =>
  await deployAndAwaitTask(client, container, key, Kafka.Task.READ_SCHEMAS);

/** Removes the message of the record from its ICD. */
const removeMessage = async ({ icd: key, messages }: Kafka.Task.ReadRecord) =>
  await client.icds.dispatch(
    key,
    icd.remove({ path: ["messages"], key: messages[0].message }),
  );

/**
 * Adds a field to the message of a record, in a form whose client reads ICDs only.
 */
const addFieldAsICDReader = async () => {
  const temperature = createField("temperature", "float");
  const reader = await createICDReaderClient(client);
  const { draft, statuses } = await renderRead({ fields: [temperature], as: reader });
  const [{ icd: icdKey, messages }] = await retrieveRecords(draft.key);
  fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
  fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
  return { draft, statuses, temperature, icdKey, bindings: messages[0].bindings };
};

/** Expects the ICD and the read of an added field to hold what the Core holds. */
const expectFieldUndone = async ({
  draft,
  temperature,
  icdKey,
  bindings,
}: Awaited<ReturnType<typeof addFieldAsICDReader>>) => {
  await waitFor(() =>
    expect(screen.queryByRole("treeitem", { name: /^Field 2/ })).toBeNull(),
  );
  expect(jsonFieldsOf(await client.icds.retrieve(icdKey))).toEqual([temperature]);
  expect(await retrieveBindings(draft.key)).toEqual(bindings);
  // A read that still held the refused field would be refused again.
  fireEvent.click(await screen.findByRole("checkbox", { name: "Read temperature" }));
  await waitFor(async () => expect(await retrieveBindings(draft.key)).toEqual([]));
};

/** @returns the fields of the first message of an ICD. */
const jsonFieldsOf = ({ messages: [first] }: icd.ICD): icd.JSONField[] =>
  first.payload.format === "json" ? first.payload.fields : [];

// The details of a field show once its item in the tree is selected.
const selectField = async (name: string) =>
  fireEvent.click(
    await screen.findByRole("treeitem", { name: new RegExp(`^${name}`) }),
  );

/** Adds a message to the ICD of the record after its last, and reads each field. */
const addMessage = async (
  rec: Kafka.Task.ReadRecord,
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
    rec.icd,
    icd.insert({
      path: ["messages"],
      value: message,
      after: rec.messages.at(-1)?.message,
    }),
  );
  const bindings = fields.map(({ key }) => ({ field: key, channel: 0 }));
  rec.messages.push(icd.readMessageZ.parse({ message: message.key, bindings }));
  return message;
};

const KIND_MATCH: icd.JSONMatch = { type: "string", pointer: "/kind", value: "status" };

/** @returns the key under which the cluster stores the first message of rec. */
const storedKeyOf = ({ recordKey, messages }: Kafka.Task.ReadRecord) =>
  `${TOPIC}#${recordKey}#${messages[0].message}`;

/** @returns the channels that the cluster stores for the first message of rec. */
const retrieveStored = async (key: kafka.cluster.Key, rec: Kafka.Task.ReadRecord) =>
  Kafka.Task.storedOf(await client.kafka.clusters.retrieve({ key }))[storedKeyOf(rec)];

/**
 * Stores reads on the cluster for the first message of rec, as a deploy does. A read
 * needs an index and a channel, so a zero index gets a new one, and no channels get one
 * new channel at the pointer /stored.
 */
const storeChannels = async (
  key: kafka.cluster.Key,
  rec: Kafka.Task.ReadRecord,
  props: { index: number; channels: Record<string, number> },
) => {
  const index = props.index === 0 ? (await createTimeChannel()).key : props.index;
  let { channels } = props;
  if (Object.keys(channels).length === 0) {
    const ch = await client.channels.create({
      name: uniqueName("stored"),
      dataType: DataType.FLOAT64,
      index,
    });
    channels = { "/stored": ch.key };
  }
  const { message } = rec.messages[0];
  const recordKey = rec.recordKey === "" ? undefined : rec.recordKey;
  const cluster = await client.kafka.clusters.retrieve({ key });
  const kept = cluster.reads.filter(
    (r) =>
      r.topic !== TOPIC ||
      (r.recordKey ?? "") !== rec.recordKey ||
      r.message !== message,
  );
  const added = Object.entries(channels).map(([pointer, channel]) => ({
    topic: TOPIC,
    recordKey,
    message,
    pointer,
    index,
    channel,
  }));
  await client.kafka.clusters.dispatch(
    key,
    kafka.cluster.set({ path: ["reads"], value: [...kept, ...added] }),
  );
};

const createTimeChannel = async () =>
  await client.channels.create({
    name: uniqueName("time"),
    dataType: DataType.TIMESTAMP,
    isIndex: true,
  });

/** Two keys of values that hold a time, a temperature, and a state. */
const OVEN_SHAPE = {
  sources: ["oven-1", "oven-2"],
  fields: [
    createInferredField("/time", "timestamp", "number", "unix_ms"),
    createInferredField("/temperature", "float", "number"),
    createInferredField("/state", "string", "string"),
  ],
  index: "/time",
  count: 2,
};

/** The oven shape, with a pressure. */
const PRESSURE_SHAPE = {
  ...OVEN_SHAPE,
  fields: [...OVEN_SHAPE.fields, createInferredField("/pressure", "float", "number")],
};

/** @returns a sampled JSON record of the key oven-1 that holds value. */
const createSampledRecord = (offset: number, value: object) => ({
  partition: 0,
  offset,
  key: "oven-1",
  time: offset,
  headers: [],
  format: "json",
  payload: JSON.stringify(value),
});

/** Clicks Add data. @returns queries scoped to the dialog. */
const clickAddData = async () => {
  await clickListButton("Add data");
  return within(await screen.findByRole("dialog"));
};

/** @returns the select of the message that the new records of the shape of key read. */
const getMessageSelect = (key: string) =>
  screen.getByRole("button", { name: new RegExp(`^Message of ${key} `) });

/** @returns the message that the select of the shape of key shows. */
const messageOf = (key: string) => getMessageSelect(key).textContent;

/** Picks option in the select of the message of the shape of key. */
const pickMessage = async (key: string, option: string) =>
  await pickNamedMessage(new RegExp(`^Message of ${key} `), option);

/**
 * Opens the Add data dialog of the task on dev, answers its browse with browse, then
 * answers the sample of the topic that it shows first.
 * @param topic - The topic that the dialog samples first.
 * @returns queries scoped to the dialog.
 */
const openAddData = async (
  dev: kafka.cluster.Cluster,
  answer: Omit<CommandAnswer, "type"> = {},
  topic = TOPIC,
  browse = browseOf(listTopic(topic)),
) => {
  const scan = await createScanTask(client, dev);
  const { answered } = await answerCommandsUntil(client, [scan], "sample", {
    browse: { data: browse },
    sample: answer,
  });
  const dialog = await clickAddData();
  const [listed, sampled] = await answered;
  expect(listed).toMatchObject({ type: "browse", args: { cluster: dev.key } });
  expect(sampled.args).toEqual({ cluster: dev.key, topics: [topic] });
  return dialog;
};

/** @returns the data of a sample of a topic that read values of the shapes. */
const sampleOf = (...shapes: object[]) => sampleOfTopic(TOPIC, ...shapes);

/** @returns the topics of the task. */
const retrieveTopics = async (key: string) =>
  (await client.tasks.retrieve({ key, schemas: Kafka.Task.READ_SCHEMAS })).config
    .topics;

/** @returns a topic named name that reads one record of fields. */
const createTopic = async (name: string, fields: icd.JSONField[]) =>
  kafka.readTopicZ.parse({ name, records: [await createRecord({ fields })] });

describe("Kafka read form", () => {
  describe("topics", () => {
    it("should show each topic above its records", async () => {
      await renderRead({
        fields: [createField("temperature", "float")],
        topics: [await createTopic("plant", [createField("pressure", "float")])],
      });
      const level = async (name: RegExp) =>
        (await screen.findByRole("treeitem", { name })).getAttribute("aria-level");
      expect(await level(/Topic.*oven/)).toBe("1");
      expect(await level(/Topic.*plant/)).toBe("1");
      expect(await level(/^temperature/)).toBe("3");
      expect(await level(/^pressure/)).toBe("3");
      expect(screen.getAllByRole("treeitem", { name: /JSON.*Any key/ })).toHaveLength(
        2,
      );
      expect(treatment(screen.getByText("plant"))).toBe("prose");
      expect(treatment(screen.getAllByText("Any key")[0])).toBe("prose");
    });

    it("should show no topics for a new task", async () => {
      await renderRead({ empty: true });
      await screen.findByText("No topics");
      await screen.findByText("No entry selected");
    });

    it("should open Add data from the empty details pane", async () => {
      await renderRead({ empty: true });
      fireEvent.click(await findDetailsButton("Add data"));
      await screen.findByRole("dialog");
    });

    it("should offer no add in the empty details pane of a preview", async () => {
      await renderRead({
        empty: true,
        as: await createTestClientWithRole(client, "Viewer"),
      });
      const details = await findDetailsPane();
      await within(details).findByText("No entry selected");
      expect(within(details).queryByRole("button", { name: "Add data" })).toBeNull();
    });

    it("should pick fields from two topics in one dialog", async () => {
      const { draft, dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const scan = await createScanTask(client, dev);
      const first = await answerCommandsUntil(client, [scan], "sample", {
        browse: { data: browseOf(listTopic("kiln"), listTopic("plant")) },
        sample: { data: sampleOfTopic("kiln", OVEN_SHAPE) },
      });
      const dialog = await clickAddData();
      expect((await first.answered)[1].args.topics).toEqual(["kiln"]);
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      const pump = {
        sources: ["pump"],
        fields: [createInferredField("/pressure", "integer", "number")],
        count: 1,
      };
      const second = await answerCommandsUntil(client, [scan], "sample", {
        sample: { data: sampleOfTopic("plant", pump) },
      });
      fireEvent.click(dialog.getByRole("checkbox", { name: "Pick plant" }));
      expect((await second.answered)[0].args.topics).toEqual(["plant"]);
      await dialog.findByText("3 fields selected");
      fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
      const topics = await waitFor(async () => {
        const next = await retrieveTopics(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      expect(
        topics.map(({ name, records }) => [name, records.map((r) => r.recordKey)]),
      ).toEqual([
        ["kiln", ["oven-1", "oven-2"]],
        ["plant", ["pump"]],
      ]);
      const icds = new Set(topics.flatMap(({ records }) => records.map((r) => r.icd)));
      expect(icds.size).toBe(1);
      const { messages } = await client.icds.retrieve([...icds][0]);
      expect(messages.map(({ name }) => name)).toEqual(["kiln oven-1", "plant pump"]);
      await screen.findByRole("treeitem", { name: /Topic.*kiln/ });
      await screen.findByRole("treeitem", { name: /Topic.*plant/ });
    });

    it("should add the picked fields with an empty record of another topic", async () => {
      const { draft, dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const scan = await createScanTask(client, dev);
      const { answered } = await answerCommandsUntil(client, [scan], "sample", {
        browse: {
          data: browseOf(listTopic("kiln"), listTopic("plant", { records: 0 })),
        },
        sample: { data: sampleOfTopic("kiln", OVEN_SHAPE) },
      });
      const dialog = await clickAddData();
      await answered;
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByText("plant"));
      await dialog.findByText(/The topic holds no records/);
      fireEvent.click(dialog.getByRole("button", { name: "Add an empty record" }));
      const topics = await waitFor(async () => {
        const next = await retrieveTopics(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      expect(
        topics.map(({ name, records }) => [name, records.map((r) => r.recordKey)]),
      ).toEqual([
        ["kiln", ["oven-1", "oven-2"]],
        ["plant", [""]],
      ]);
      const icds = new Set(topics.flatMap(({ records }) => records.map((r) => r.icd)));
      expect(icds.size).toBe(1);
      const { messages } = await client.icds.retrieve([...icds][0]);
      expect(messages.map(({ name }) => name)).toEqual(["kiln oven-1", "plant"]);
    });

    it("should describe the topic and group its fields by record", async () => {
      const { dev } = await renderRead();
      const newest = Number(TimeStamp.now().sub(TimeSpan.seconds(4)).valueOf());
      const topic = listTopic(TOPIC, {
        partitions: 3,
        rate: 2,
        compacted: true,
        newest,
      });
      const dialog = await openAddData(
        dev,
        { data: sampleOf(OVEN_SHAPE) },
        TOPIC,
        browseOf(topic),
      );
      await dialog.findByText(
        /^3 partitions · 2\.0\/s · JSON · compacted · newest \d+s ago$/,
      );
      dialog.getByText("oven-1, oven-2 · 2 records");
    });

    it("should open a new task on the first topic that holds records", async () => {
      const { dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const browse = browseOf(listTopic("alarms", { records: 0 }), listTopic("plant"));
      const dialog = await openAddData(dev, { data: sampleOf() }, "plant", browse);
      await dialog.findByText(/holds no JSON records/);
    });

    it("should add an empty record to a topic that holds no records", async () => {
      const { draft, dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const scan = await createScanTask(client, dev);
      const { answered } = await answerCommandsUntil(client, [scan], "browse", {
        browse: { data: browseOf(listTopic("plant", { records: 0 })) },
      });
      const dialog = await clickAddData();
      await answered;
      await dialog.findByText(/The topic holds no records/);
      expect(dialog.getByRole("checkbox", { name: "Pick plant" })).toHaveProperty(
        "disabled",
        true,
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add an empty record" }));
      const topics = await waitFor(async () => {
        const next = await retrieveTopics(draft.key);
        expect(next).toHaveLength(1);
        return next;
      });
      expect(topics[0]).toMatchObject({ name: "plant", records: [{ recordKey: "" }] });
    });

    it("should not offer a topic that Synnax may not read", async () => {
      const { dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const scan = await createScanTask(client, dev);
      const { answered } = await answerCommandsUntil(client, [scan], "browse", {
        browse: { data: browseOf(listTopic("audit", { readable: false })) },
      });
      const dialog = await clickAddData();
      await answered;
      await dialog.findByText("The cluster does not let Synnax read this topic.");
      dialog.getByText("No access");
      expect(dialog.queryByRole("button", { name: "Add an empty record" })).toBeNull();
    });

    it("should show the reply of a cluster that the Core cannot reach", async () => {
      const { dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const scan = await createScanTask(client, dev);
      const { answered } = await answerCommandsUntil(client, [scan], "browse", {
        browse: {
          variant: "error",
          message: "Failed to read cluster metadata",
          description: `${REFUSED}. ${TLS_HINT}`,
        },
      });
      const dialog = await clickAddData();
      await answered;
      await dialog.findByText(
        `Failed to read cluster metadata. ${REFUSED}. ${TLS_HINT}`,
      );
      expect(dialog.getAllByText("Failed to list topics")).toHaveLength(2);
    });

    it("should focus the search to read a topic by name", async () => {
      const { dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const browse = browseOf(listTopic("plant"));
      const dialog = await openAddData(dev, { data: sampleOf() }, "plant", browse);
      const search = dialog.getByPlaceholderText("Search topics");
      fireEvent.click(dialog.getByRole("button", { name: "Read a topic by name" }));
      expect(document.activeElement).toBe(search);
      fireEvent.change(search, { target: { value: "kiln" } });
      await dialog.findByRole("button", { name: "Read “kiln”" });
      expect(dialog.queryByRole("button", { name: "Read a topic by name" })).toBeNull();
    });

    it("should list and read the topics again on Listen again", async () => {
      const { dev } = await renderRead();
      const scan = await createScanTask(client, dev);
      const first = await answerCommandsUntil(client, [scan], "sample", {
        browse: { data: browseOf(listTopic(TOPIC)) },
        sample: { data: sampleOf() },
      });
      const dialog = await clickAddData();
      await first.answered;
      await dialog.findByText(/holds no JSON records/);
      const second = await answerCommandsUntil(client, [scan], "sample", {
        browse: { data: browseOf(listTopic(TOPIC), listTopic("plant")) },
        sample: { data: sampleOf(OVEN_SHAPE) },
      });
      fireEvent.click(dialog.getByRole("button", { name: "Listen again" }));
      expect((await second.answered).map(({ type }) => type)).toEqual([
        "browse",
        "sample",
      ]);
      await dialog.findByRole("checkbox", { name: "Pick plant" });
      await dialog.findByRole("checkbox", { name: "Record /temperature" });
    });

    it("should disable Listen again while a topic reads", async () => {
      const { dev } = await renderRead();
      const scan = await createScanTask(client, dev);
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const dialog = await clickAddData();
      const browse = await awaitCommand(streamer, scan.key, "browse");
      await answerCommand(client, scan, browse, { data: browseOf(listTopic(TOPIC)) });
      const sample = await awaitCommand(streamer, scan.key, "sample");
      const listen = () => dialog.getByRole("button", { name: "Listen again" });
      await waitFor(() => expect(listen().getAttribute("aria-disabled")).toBe("true"));
      await answerCommand(client, scan, sample, { data: sampleOf(OVEN_SHAPE) });
      await dialog.findByRole("checkbox", { name: "Record /temperature" });
      expect(listen().getAttribute("aria-disabled")).toBeNull();
    });

    it("should keep the fields of a topic read by name when the browse answers", async () => {
      const { dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const scan = await createScanTask(client, dev);
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const dialog = await clickAddData();
      const browse = await awaitCommand(streamer, scan.key, "browse");
      fireEvent.change(dialog.getByPlaceholderText("Search topics"), {
        target: { value: "plant" },
      });
      fireEvent.click(await dialog.findByRole("button", { name: "Read “plant”" }));
      const sample = await awaitCommand(streamer, scan.key, "sample");
      await answerCommand(client, scan, sample, {
        data: sampleOfTopic("plant", OVEN_SHAPE),
      });
      const checkbox = await dialog.findByRole("checkbox", {
        name: "Record /temperature",
      });
      await answerCommand(client, scan, browse, { data: browseOf(listTopic("plant")) });
      await dialog.findByText("1 topic");
      fireEvent.click(checkbox);
      await dialog.findByText("1 field selected");
    });

    it("should list the type of a boolean value as boolean", async () => {
      const { dev } = await renderRead();
      const shape = {
        ...OVEN_SHAPE,
        fields: [
          OVEN_SHAPE.fields[0],
          createInferredField("/open", "boolean", "boolean"),
        ],
      };
      const dialog = await openAddData(dev, { data: sampleOf(shape) });
      const box = await dialog.findByRole("checkbox", { name: "Record /open" });
      const value = box.closest<HTMLElement>('[role="option"]');
      if (value == null) throw new Error("expected the value /open in a list option");
      expect(within(value).getByText("boolean")).toBeTruthy();
    });

    it("should count only the topics that the cluster lists", async () => {
      const { dev } = await renderRead();
      const browse = browseOf(listTopic("plant"));
      const dialog = await openAddData(dev, { data: sampleOf() }, TOPIC, browse);
      await dialog.findByText("1 topic");
    });

    it("should mark the topics that the task holds", async () => {
      const { dev } = await renderRead();
      const browse = browseOf(listTopic(TOPIC), listTopic("plant"));
      const dialog = await openAddData(dev, { data: sampleOf() }, TOPIC, browse);
      await dialog.findByRole("checkbox", { name: "Pick plant" });
      dialog.getByText("In task");
      dialog.getByText("0.0/s");
    });

    it("should read a topic past the end of a full list by name", async () => {
      const { dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const scan = await createScanTask(client, dev);
      const first = await answerCommandsUntil(client, [scan], "sample", {
        browse: { data: { topics: [listTopic("alarms")], truncated: true } },
        sample: { data: sampleOfTopic("alarms") },
      });
      const dialog = await clickAddData();
      await first.answered;
      await dialog.findByText("1 topic, list is full");
      const second = await answerCommandsUntil(client, [scan], "sample", {
        sample: { data: sampleOfTopic("plant", OVEN_SHAPE) },
      });
      const search = dialog.getByPlaceholderText("Search topics");
      fireEvent.change(search, { target: { value: "plant" } });
      fireEvent.click(await dialog.findByRole("button", { name: "Read “plant”" }));
      expect((await second.answered)[0].args.topics).toEqual(["plant"]);
      await dialog.findByText("Not listed by the cluster");
      dialog.getByRole("checkbox", { name: "Record /temperature" });
    });

    // WebKit tabs to a button only when the user turns on full keyboard access.
    it.runIf(server.browser === "chromium")(
      "should read a typed topic that no topic matches from the keyboard",
      async () => {
        const { dev } = await renderRead({ empty: true });
        await screen.findByText("No topics");
        const scan = await createScanTask(client, dev);
        const first = await answerCommandsUntil(client, [scan], "sample", {
          browse: { data: { topics: [listTopic("alarms")], truncated: true } },
          sample: { data: sampleOfTopic("alarms") },
        });
        const dialog = await clickAddData();
        await first.answered;
        await dialog.findByText("1 topic, list is full");
        const second = await answerCommandsUntil(client, [scan], "sample", {
          sample: { data: sampleOfTopic("plant", OVEN_SHAPE) },
        });
        const search = dialog.getByPlaceholderText("Search topics");
        fireEvent.change(search, { target: { value: "plant" } });
        const action = await dialog.findByRole("button", { name: "Read “plant”" });
        search.focus();
        // The topic tree takes focus before its empty content.
        await userEvent.tab();
        await userEvent.tab();
        expect(document.activeElement).toBe(action);
        await userEvent.keyboard("{Enter}");
        expect((await second.answered)[0].args.topics).toEqual(["plant"]);
      },
    );

    it("should keep the topics of the task when the browse fails", async () => {
      const { dev } = await renderRead();
      const scan = await createScanTask(client, dev);
      const first = await answerCommandsUntil(client, [scan], "browse", {
        browse: { variant: "error", message: "Failed to reach the cluster" },
      });
      const dialog = await clickAddData();
      await first.answered;
      await dialog.findByText(/Failed to reach the cluster/);
      expect(dialog.getAllByText("Failed to list topics")).toHaveLength(2);
      const second = await answerCommandsUntil(client, [scan], "sample", {
        sample: { data: sampleOf(OVEN_SHAPE) },
      });
      dialog.getByText("In task");
      fireEvent.click(dialog.getByText(TOPIC));
      expect((await second.answered)[0].args.topics).toEqual([TOPIC]);
      await dialog.findByRole("checkbox", { name: "Record /temperature" });
      expect(dialog.queryByText(/^Not listed/)).toBeNull();
    });

    it("should keep a picked topic in the list when Listen again fails", async () => {
      const { dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const dialog = await openAddData(
        dev,
        { data: sampleOfTopic("plant", OVEN_SHAPE) },
        "plant",
        browseOf(listTopic("plant")),
      );
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record /temperature" }),
      );
      const scan = await client.tasks.retrieve({
        type: Kafka.Cluster.SCAN_TYPE,
        rack: dev.rack,
        one: true,
      });
      const again = await answerCommandsUntil(client, [scan], "browse", {
        browse: { variant: "error", message: "Failed to reach the cluster" },
      });
      fireEvent.click(dialog.getByRole("button", { name: "Listen again" }));
      await again.answered;
      await dialog.findByText(/Failed to reach the cluster/);
      dialog.getByText("plant");
      dialog.getByText("1 selected");
    });

    it("should read a topic with partitions the browse did not measure", async () => {
      const { dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const error = "partition 1: NOT_LEADER_FOR_PARTITION";
      const browse = browseOf(listTopic("plant", { records: 0, error }));
      const dialog = await openAddData(
        dev,
        { data: sampleOfTopic("plant", OVEN_SHAPE) },
        "plant",
        browse,
      );
      await dialog.findByText(`Could not measure every partition. ${error}`);
      expect(dialog.queryByText("Empty")).toBeNull();
      dialog.getByRole("checkbox", { name: "Record /temperature" });
    });

    it("should move the picks onto a new sample on Listen again", async () => {
      const { draft, dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const browse = browseOf(listTopic("plant"));
      const pump = {
        sources: ["pump"],
        fields: [createInferredField("/pressure", "integer", "number")],
        count: 2,
      };
      const dialog = await openAddData(
        dev,
        { data: sampleOfTopic("plant", OVEN_SHAPE, pump) },
        "plant",
        browse,
      );
      for (const pointer of ["/temperature", "/state"])
        fireEvent.click(
          await dialog.findByRole("checkbox", { name: `Record ${pointer}` }),
        );
      const scan = await client.tasks.retrieve({
        type: Kafka.Cluster.SCAN_TYPE,
        rack: dev.rack,
        one: true,
      });
      const grown = { ...OVEN_SHAPE, sources: ["oven-1", "oven-2", "oven-3"] };
      const again = await answerCommandsUntil(client, [scan], "sample", {
        browse: { data: browse },
        sample: { data: sampleOfTopic("plant", pump, grown) },
      });
      fireEvent.click(dialog.getByRole("button", { name: "Listen again" }));
      await again.answered;
      await dialog.findByText("oven-1, oven-2, oven-3 · 2 records");
      dialog.getByText("2 fields selected");
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const topics = await waitFor(async () => {
        const next = await retrieveTopics(draft.key);
        expect(next).toHaveLength(1);
        return next;
      });
      expect(topics[0].records.map(({ recordKey }) => recordKey)).toEqual([
        "oven-1",
        "oven-2",
        "oven-3",
      ]);
    });

    it("should list only the topics that match the search", async () => {
      const { dev } = await renderRead();
      const browse = browseOf(listTopic(TOPIC), listTopic("plant"));
      const dialog = await openAddData(dev, { data: sampleOf() }, TOPIC, browse);
      await dialog.findByRole("checkbox", { name: "Pick plant" });
      const search = dialog.getByPlaceholderText("Search topics");
      fireEvent.change(search, { target: { value: "pla" } });
      await waitFor(() =>
        expect(dialog.queryByRole("checkbox", { name: `Pick ${TOPIC}` })).toBeNull(),
      );
      dialog.getByRole("checkbox", { name: "Pick plant" });
      dialog.getByRole("button", { name: "Read “pla”" });
      fireEvent.change(search, { target: { value: "boiler" } });
      await dialog.findByText("No topic matches “boiler”.");
      const empty = dialog.getByText("No topic matches “boiler”.");
      within(empty).getByRole("button", { name: "Read “boiler”" });
      expect(dialog.getAllByRole("button", { name: "Read “boiler”" })).toHaveLength(1);
    });

    it("should clear the pane while the search hides the active topic", async () => {
      const { dev } = await renderRead();
      const browse = browseOf(listTopic(TOPIC), listTopic("plant"));
      const sample = { data: sampleOf(OVEN_SHAPE) };
      const dialog = await openAddData(dev, sample, TOPIC, browse);
      await dialog.findByRole("checkbox", { name: "Record /temperature" });
      const search = dialog.getByPlaceholderText("Search topics");
      fireEvent.change(search, { target: { value: "boiler" } });
      await dialog.findByText("Select a topic to see its records.");
      expect(
        dialog.queryByRole("checkbox", { name: "Record /temperature" }),
      ).toBeNull();
      expect(dialog.queryByText("Add an empty record")).toBeNull();
      fireEvent.change(search, { target: { value: "" } });
      await dialog.findByRole("checkbox", { name: "Record /temperature" });
    });

    it("should open Add data on the topic of the selected record", async () => {
      const { dev } = await renderRead({
        fields: [createField("temperature", "float")],
        topics: [await createTopic("plant", [createField("pressure", "float")])],
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /^pressure/ }));
      const browse = browseOf(listTopic(TOPIC), listTopic("plant"));
      const dialog = await openAddData(
        dev,
        { data: sampleOfTopic("plant") },
        "plant",
        browse,
      );
      await dialog.findByText(/holds no JSON records/);
    });

    it("should rename a topic in its details", async () => {
      const { draft } = await renderRead({
        fields: [createField("temperature", "float")],
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /Topic.*oven/ }));
      // The task name comes first, so the details name is the last one.
      const input = (await screen.findAllByRole("textbox", { name: /^Name/ })).at(-1);
      if (input == null) throw new Error("no topic name");
      fireEvent.change(input, { target: { value: "kiln" } });
      fireEvent.blur(input);
      await waitFor(async () =>
        expect((await retrieveTopics(draft.key))[0].name).toBe("kiln"),
      );
      await screen.findByRole("treeitem", { name: /Topic.*kiln/ });
    });

    it("should remove a topic with its records", async () => {
      const { draft } = await renderRead({
        fields: [createField("temperature", "float")],
        topics: [await createTopic("plant", [createField("pressure", "float")])],
      });
      fireEvent.contextMenu(
        await screen.findByRole("treeitem", { name: /Topic.*oven/ }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: "Remove" }));
      await waitFor(async () =>
        expect((await retrieveTopics(draft.key)).map(({ name }) => name)).toEqual([
          "plant",
        ]),
      );
      expect(screen.queryByRole("treeitem", { name: /^temperature/ })).toBeNull();
    });

    it("should not offer to remove a topic chosen with a record", async () => {
      await renderRead({ fields: [createField("temperature", "float")] });
      fireEvent.click(await screen.findByRole("treeitem", { name: /Topic.*oven/ }));
      fireEvent.keyDown(window, { key: "Shift", shiftKey: true });
      fireEvent.click(screen.getByRole("treeitem", { name: /JSON.*Any key/ }), {
        shiftKey: true,
      });
      fireEvent.keyUp(window, { key: "Shift" });
      fireEvent.contextMenu(screen.getByRole("treeitem", { name: /JSON.*Any key/ }));
      await screen.findByText("Reload Console");
      expect(screen.queryByText("Remove")).toBeNull();
    });
  });

  describe("records", () => {
    it("should create an ICD named after the device for the first record", async () => {
      const { draft, dev } = await renderRead();
      await screen.findByRole("treeitem", { name: /Topic.*oven/ });
      const dialog = await openAddData(dev, { data: sampleOf() });
      await dialog.findByText(/holds no JSON records/);
      fireEvent.click(dialog.getByRole("button", { name: "Add an empty record" }));
      const [rec] = await waitFor(async () => {
        const records = await retrieveRecords(draft.key);
        expect(records).toHaveLength(1);
        return records;
      });
      expect(rec).toMatchObject({ recordKey: "", disabled: false });
      const format = await client.icds.retrieve(rec.icd);
      expect(format.name).toBe(dev.name);
      expect(format.messages).toMatchObject([
        {
          key: rec.messages[0].message,
          name: "oven",
          payload: { format: "json", fields: [] },
        },
      ]);
      await screen.findByPlaceholderText("Any key");
    });

    it("should add a later record to the ICD of the first", async () => {
      const { draft, dev } = await renderRead({
        fields: [createField("temperature", "float")],
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, { data: sampleOf() });
      fireEvent.click(dialog.getByRole("button", { name: "Add an empty record" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      expect(records[1].icd).toBe(records[0].icd);
      const { messages } = await client.icds.retrieve(records[0].icd);
      expect(messages.map(({ name }) => name)).toEqual(["Any key", "oven"]);
      expect(records[1].messages[0].message).toBe(messages[1].key);
    });

    it("should add a later record to the ICD that the most records read", async () => {
      const messages: icd.Message[] = ["pump", "fan"].map((name) => ({
        key: uuid.create(),
        name,
        payload: { format: "json", fields: [createField(name, "float")] },
      }));
      const home = await client.icds.create({ name: uniqueName("home"), messages });
      const { draft, dev } = await renderRead({
        fields: [createField("temperature", "float")],
        records: messages.map(({ key, name }) =>
          kafka.readRecordZ.parse({
            icd: home.key,
            recordKey: name,
            messages: [{ message: key, bindings: [] }],
          }),
        ),
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, { data: sampleOf() });
      fireEvent.click(dialog.getByRole("button", { name: "Add an empty record" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(4);
        return next;
      });
      expect(records[3].icd).toBe(home.key);
      const { messages: held } = await client.icds.retrieve(home.key);
      expect(held.map(({ key }) => key)).toContain(records[3].messages[0].message);
    });

    it("should open one Add data dialog for a double click", async () => {
      await renderRead();
      const button = await findListButton("Add data");
      fireEvent.click(button);
      fireEvent.click(button);
      await screen.findByRole("dialog");
      expect(screen.getAllByRole("dialog")).toHaveLength(1);
    });

    it("should name a record by its record key", async () => {
      const { draft } = await renderRead({
        fields: [createField("temperature", "float")],
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
      const input = await screen.findByPlaceholderText("Any key");
      fireEvent.change(input, { target: { value: "pump" } });
      fireEvent.blur(input);
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].recordKey).toBe("pump"),
      );
      await screen.findByRole("treeitem", { name: /JSON.*pump/ });
    });

    it("should disable and enable a record through the context menu", async () => {
      const { draft } = await renderRead({
        fields: [createField("temperature", "float")],
      });
      const item = () => screen.findByRole("treeitem", { name: /JSON.*Any key/ });
      fireEvent.contextMenu(await item());
      const disable = await screen.findByText("Disable");
      expect(screen.queryByText("Enable")).toBeNull();
      fireEvent.click(disable);
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].disabled).toBe(true),
      );
      fireEvent.contextMenu(await item());
      fireEvent.click(await screen.findByText("Enable"));
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].disabled).toBe(false),
      );
    });

    it("should copy a record after it in its topic, each field on a new channel", async () => {
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      const temperature = createField("temperature", "float");
      const { draft } = await renderRead({
        fields: [temperature],
        recordKey: "pump",
        bound: { [temperature.key]: ch.key },
      });
      fireEvent.contextMenu(
        await screen.findByRole("treeitem", { name: /JSON.*pump/ }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: "Duplicate" }));
      const [original, copy] = await waitFor(async () => {
        const [topic] = await retrieveTopics(draft.key);
        expect(topic.records).toHaveLength(2);
        return topic.records;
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

    it("should show the format of the message of a record in the tree and its pane", async () => {
      const rec = await createRecord({
        fields: [createField("temperature", "float")],
        bound: {},
      });
      await renderRead({
        records: [rec],
        beforeRender: async () =>
          await client.icds.dispatch(
            rec.icd,
            icd.set({
              path: ["messages", rec.messages[0].message, "payload"],
              value: { format: "binary", fields: [] },
            }),
          ),
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /BINARY.*Any key/ }));
      await waitFor(() => expect(screen.getAllByText("BINARY")).toHaveLength(2));
    });

    it("should not offer Add field for a record whose message is gone", async () => {
      const rec = await createRecord({ fields: [createField("temperature", "float")] });
      await renderRead({ records: [rec], beforeRender: () => removeMessage(rec) });
      await screen.findByText("Message not found");
      expect(screen.queryByRole("button", { name: "Add field" })).toBeNull();
      const item = await screen.findByRole("treeitem", { name: /Any key/ });
      within(item).getByRole("img", { name: "Message not found" });
      fireEvent.contextMenu(item);
      await screen.findByRole("menuitem", { name: "Add message" });
      expect(screen.queryByRole("menuitem", { name: "Add field" })).toBeNull();
    });

    it("should add a field to a record whose message is text", async () => {
      const rec = await createRecord({
        fields: [createField("temperature", "float")],
        bound: {},
      });
      await renderRead({
        records: [rec],
        beforeRender: async () =>
          await client.icds.dispatch(
            rec.icd,
            icd.set({
              path: ["messages", rec.messages[0].message, "payload"],
              value: { format: "text", delimiter: ",", prefix: "", fields: [] },
            }),
          ),
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /Any key/ }));
      fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
      await screen.findByLabelText("Position");
      await waitFor(async () => {
        const { messages } = await client.icds.retrieve({ key: rec.icd });
        expect(messages[0].payload.fields).toMatchObject([
          { encoding: "delimited", position: 0 },
        ]);
      });
    });

    describe("last payload", () => {
      const TEXT: icd.Message["payload"] = {
        format: "text",
        delimiter: ",",
        prefix: "",
        fields: [],
      };

      /** @returns a sampled record of the key, at time. */
      const sampledRecord = (
        key: string,
        time: number,
        format: string,
        value: string,
      ) => ({
        partition: 0,
        offset: time,
        key,
        time,
        headers: [],
        format,
        payload: value,
      });

      /** @returns the answer of a sample of the topic, with its overrides. */
      const sampledOf = (topic: object, truncated = false) => ({
        data: {
          topics: [
            {
              topic: TOPIC,
              records: [],
              shapes: [],
              error: "",
              missing: false,
              ...topic,
            },
          ],
          truncated,
        },
      });

      /**
       * Renders a record of the key whose message has the payload, opens it, and
       * answers the sample of its topic.
       * @param siblings - Other records of the topic.
       * @returns the sample command.
       */
      const openRecord = async (
        value: icd.Message["payload"],
        answer: Omit<CommandAnswer, "type">,
        recordKey = "",
        siblings: Kafka.Task.ReadRecord[] = [],
      ): Promise<task.Command> => {
        const rec = await createRecord({
          fields: [createField("temperature", "float")],
          bound: {},
          recordKey,
        });
        const sample: { answered?: Promise<task.Command[]> } = {};
        await renderRead({
          records: [rec, ...siblings],
          beforeRender: async (dev) => {
            await client.icds.dispatch(
              rec.icd,
              icd.set({
                path: ["messages", rec.messages[0].message, "payload"],
                value,
              }),
            );
            const scan = await createScanTask(client, dev);
            sample.answered = (
              await answerCommandsUntil(client, [scan], "sample", { sample: answer })
            ).answered;
          },
        });
        fireEvent.click(
          await screen.findByRole("treeitem", {
            name: recordKey === "" ? /Any key/ : new RegExp(recordKey),
          }),
        );
        assertDefined(sample.answered, "the scan task did not listen");
        const commands = await sample.answered;
        return commands[commands.length - 1];
      };

      it("should show the newest record with the key of the record", async () => {
        const records = [
          sampledRecord("oven-2", 3, "text", "9,9"),
          sampledRecord("oven-1", 2, "text", "3.5,4"),
          sampledRecord("oven-1", 1, "text", "1,2"),
        ];
        const cmd = await openRecord(TEXT, sampledOf({ records }), "oven-1");
        expect(cmd.args).toMatchObject({ topics: [TOPIC], newest: true, count: 1000 });
        expect((await screen.findByText("3.5")).nextSibling?.textContent).toBe("0");
        expect(screen.queryByText("9")).toBeNull();
      });

      it("should show the later of two records with the same time", async () => {
        // The Core lists the records of a newest sample newest first.
        const records = [
          { ...sampledRecord("", 5, "text", "7,8"), offset: 7 },
          { ...sampledRecord("", 5, "text", "5,6"), offset: 6 },
        ];
        await openRecord(TEXT, sampledOf({ records }));
        await screen.findByText("7");
        expect(screen.queryByText("5")).toBeNull();
      });

      it("should mark the part of a field in the payload of its record", async () => {
        const records = [sampledRecord("", 1, "text", "$LN,21.7,ok")];
        await openRecord(
          {
            ...TEXT,
            fields: [
              icd.textFieldZ.parse({
                key: uuid.create(),
                name: "temperature",
                encoding: "delimited",
                position: 1,
              }),
              icd.textFieldZ.parse({
                key: uuid.create(),
                name: "status",
                encoding: "delimited",
                position: 2,
              }),
            ],
          },
          sampledOf({ records }),
        );
        await screen.findByText("21.7");
        // The fields share the read of their record, so each shows the payload at once.
        fireEvent.click(screen.getByRole("treeitem", { name: /temperature/ }));
        await screen.findByText("Last value 21.7");
        expect(screen.getByText("21.7").parentElement?.className).toContain(
          "console--marked",
        );
        fireEvent.click(screen.getByRole("treeitem", { name: /status/ }));
        await screen.findByText("Last value ok");
        expect(screen.getByText("ok").parentElement?.className).toContain(
          "console--marked",
        );
      });

      it("should read only the whole parts of a cut record", async () => {
        // The Core cut the record value inside its last part.
        const records = [
          { ...sampledRecord("", 1, "text", "$LN,21.7,o"), truncated: true },
        ];
        await openRecord(
          {
            ...TEXT,
            fields: [
              icd.textFieldZ.parse({
                key: uuid.create(),
                name: "status",
                encoding: "delimited",
                position: 2,
              }),
            ],
          },
          sampledOf({ records }),
        );
        await screen.findByText("Shows the start of the payload.");
        fireEvent.click(screen.getByRole("treeitem", { name: /status/ }));
        await screen.findByText("This field reads part 2, past the whole parts shown.");
      });

      it("should show the bytes of a schema registry record", async () => {
        const records = [sampledRecord("", 1, "schema_registry", "000000002a0b")];
        await openRecord({ format: "binary", fields: [] }, sampledOf({ records }));
        await screen.findByText("2A");
        expect(screen.getByText("0B")).toBeTruthy();
      });

      it("should say that no record has the key of the record", async () => {
        const records = [sampledRecord("oven-2", 1, "text", "1,2")];
        await openRecord(TEXT, sampledOf({ records }), "oven-1");
        await screen.findByText(`Read no record with key oven-1 from ${TOPIC}.`);
      });

      /** @returns a record of the key on the topic of openRecord. */
      const createSibling = async (recordKey: string) =>
        await createRecord({
          fields: [createField("temperature", "float")],
          recordKey,
        });

      it.each([
        ["skip the records of a key that an enabled record reads", false, "3.5", "9"],
        ["show the records of a key that a disabled record reads", true, "9", "3.5"],
      ])("should %s for a record of no key", async (_, disabled, shown, hidden) => {
        const sibling = await createSibling("oven-1");
        const records = [
          sampledRecord("oven-1", 2, "text", "9,8"),
          sampledRecord("oven-2", 1, "text", "3.5,4"),
        ];
        await openRecord(TEXT, sampledOf({ records }), "", [{ ...sibling, disabled }]);
        expect((await screen.findByText(shown)).nextSibling?.textContent).toBe("0");
        expect(screen.queryByText(hidden)).toBeNull();
      });

      it("should say that other records read each record for a record of no key", async () => {
        const records = [sampledRecord("oven-1", 1, "text", "1,2")];
        await openRecord(TEXT, sampledOf({ records }), "", [
          await createSibling("oven-1"),
        ]);
        await screen.findByText(
          `Read no records from ${TOPIC} that no other record reads.`,
        );
      });

      it.each([
        [
          "no key",
          "",
          [] as string[],
          "",
          `The newest record of ${TOPIC} does not fit.`,
        ],
        [
          "a key",
          "oven-1",
          ["oven-2"],
          "",
          `Key oven-1 is not in the newest records of ${TOPIC} that a sample reads.`,
        ],
        [
          "no key beside a keyed record",
          "",
          ["oven-1"],
          "oven-1",
          `Other records read each of the newest records of ${TOPIC} that a sample reads.`,
        ],
      ])(
        "should say that the answer left out records for a record of %s",
        async (_, recordKey, keys, sibling, description) => {
          const records = keys.map((key, i) =>
            sampledRecord(key, i + 1, "text", "1,2"),
          );
          const siblings = sibling === "" ? [] : [await createSibling(sibling)];
          await openRecord(TEXT, sampledOf({ records }, true), recordKey, siblings);
          await screen.findByText("Failed to read the last payload");
          screen.getByText(description);
        },
      );

      it.each([
        ["does not exist", { missing: true }, `Topic ${TOPIC} does not exist.`],
        [
          "cannot be read",
          { error: "Broker is not reachable" },
          "Broker is not reachable",
        ],
      ])(
        "should show why it read nothing from a topic that %s",
        async (_, topic, description) => {
          await openRecord(TEXT, sampledOf(topic));
          await screen.findByText("Failed to read the last payload");
          screen.getByText(description);
        },
      );
    });
  });

  describe("adding data", () => {
    it("should focus the tree on the first record that an add makes", async () => {
      const { dev } = await renderRead();
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_SHAPE) });
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record /temperature" }),
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const item = await screen.findByRole("treeitem", { name: /JSON.*oven-1/ });
      await waitFor(() =>
        expect(document.activeElement).toBe(screen.getByRole("tree")),
      );
      expect(item.getAttribute("aria-selected")).toBe("true");
    });

    it("should add a message of the picked fields and a record for each key", async () => {
      const { draft, dev } = await renderRead();
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_SHAPE) });
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record /temperature" }),
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      expect(records.map(({ recordKey }) => recordKey)).toEqual(["oven-1", "oven-2"]);
      const format = await client.icds.retrieve(records[0].icd);
      expect(format.name).toBe(dev.name);
      expect(format.messages).toHaveLength(1);
      const [message] = format.messages;
      expect(message).toMatchObject({
        name: "oven oven-1",
        payload: {
          format: "json",
          fields: [
            {
              name: "time",
              pointer: "/time",
              type: "timestamp",
              timeFormat: "unix_ms",
            },
            { name: "temperature", pointer: "/temperature", type: "float" },
          ],
        },
      });
      const fields = message.payload.format === "json" ? message.payload.fields : [];
      for (const rec of records)
        expect(rec).toMatchObject({
          icd: format.key,
          messages: [
            {
              message: message.key,
              time: fields[0].key,
              bindings: fields.map(({ key }) => ({ field: key, channel: 0 })),
            },
          ],
        });
    });

    /** @returns a kind of the documents of the pump key, told apart by pointers[0]. */
    const createKind = (...pointers: string[]) => ({
      sources: ["pump"],
      fields: [
        createInferredField("/time", "timestamp", "number", "unix_ms"),
        ...pointers.map((p) => createInferredField(p, "float", "number")),
      ],
      index: "/time",
      count: 2,
      present: pointers[0],
    });

    /** @returns the kind with a string field at /state that holds labels. */
    const withState = (kind: ReturnType<typeof createKind>, labels: string[]) => ({
      ...kind,
      fields: [
        ...kind.fields,
        { ...createInferredField("/state", "string", "string"), enumLabels: labels },
      ],
    });

    it("should read each record kind of a key in its own message of one record", async () => {
      const { draft, dev } = await renderRead();
      const dialog = await openAddData(dev, {
        data: sampleOf(createKind("/rpm"), createKind("/fault")),
      });
      await dialog.findByText("pump · 2 records with /rpm");
      dialog.getByText("pump · 2 records with /fault");
      fireEvent.click(dialog.getByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(1);
        return next;
      });
      const { messages } = await client.icds.retrieve(records[0].icd);
      expect(messages).toMatchObject([
        {
          name: "oven pump rpm",
          payload: { match: { type: "present", pointer: "/rpm" } },
        },
        {
          name: "oven pump fault",
          payload: { match: { type: "present", pointer: "/fault" } },
        },
      ]);
      expect(records[0]).toMatchObject({
        recordKey: "pump",
        messages: messages.map(({ key }) => ({ message: key })),
      });
    });

    it("should add the picks of a kind to its message, and a message for a new kind", async () => {
      const time = createTimeField();
      const rec = await createRecord({
        fields: [time, createField("rpm", "float")],
        recordKey: "pump",
        time: time.key,
        match: { type: "present", pointer: "/rpm" },
      });
      const { draft, dev } = await renderRead({ records: [rec] });
      const dialog = await openAddData(dev, {
        data: sampleOf(createKind("/rpm", "/temp"), createKind("/fault")),
      });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const [record] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next[0].messages).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(record.icd);
      const pointers = (m: icd.Message) => ICD.jsonFields(m).map((f) => f.pointer);
      expect(messages.map(({ name }) => name)).toEqual(["pump", "oven pump fault"]);
      expect(messages.map(pointers)).toEqual([
        ["/time", "/rpm", "/temp"],
        ["/time", "/fault"],
      ]);
      expect(messages[1].payload).toMatchObject({
        match: { type: "present", pointer: "/fault" },
      });
      const [faultTime] = ICD.jsonFields(messages[1]);
      expect(record.messages[1]).toMatchObject({
        message: messages[1].key,
        time: faultTime.key,
      });
      expect(record.messages.map(({ bindings }) => bindings.length)).toEqual([3, 2]);
    });

    it("should link a new enumeration from a field with labels in the message of a new kind", async () => {
      const time = createTimeField();
      const rec = await createRecord({
        fields: [time, createField("rpm", "float")],
        recordKey: "pump",
        time: time.key,
        match: { type: "present", pointer: "/rpm" },
      });
      const { draft, dev } = await renderRead({ records: [rec] });
      const dialog = await openAddData(dev, {
        data: sampleOf(
          createKind("/rpm"),
          withState(createKind("/fault"), ["OK", "TRIP"]),
        ),
      });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].messages).toHaveLength(2),
      );
      const { name } = await client.icds.retrieve(rec.icd);
      expect(await retrieveStoredStates(rec.icd, "/state", 1)).toEqual({
        name: `${name}: state`,
        entries: [
          { name: "OK", value: 0, words: ["OK"] },
          { name: "TRIP", value: 1, words: ["TRIP"] },
        ],
      });
    });

    /** Creates a record of recordKey that reads the kind of /rpm. */
    const createRpmRecord = async (recordKey = "pump") => {
      const time = createTimeField();
      return await createRecord({
        fields: [time, createField("rpm", "float")],
        recordKey,
        time: time.key,
        match: { type: "present", pointer: "/rpm" },
      });
    };

    /** @returns a message for the kind of /fault, and an action that puts it after. */
    const createFault = (after: icd.MessageKey, name = "fault") => {
      const time = createTimeField();
      const fault = createField("fault", "float");
      const message: icd.Message = {
        key: uuid.create(),
        name,
        payload: {
          format: "json",
          match: { type: "present", pointer: "/fault" },
          fields: [time, fault],
        },
      };
      return {
        message,
        time,
        fault,
        insert: icd.insert({ path: ["messages"], value: message, after }),
      };
    };

    it("should start no read of a held message that is removed while the add saves", async () => {
      const rec = await createRpmRecord();
      const fault = createFault(rec.messages[0].message);
      const { draft, dev } = await renderRead({
        records: [rec],
        beforeRender: async () => await client.icds.dispatch(rec.icd, fault.insert),
      });
      const { held, release } = holdBatches(client);
      const dialog = await openAddData(dev, {
        data: sampleOf(
          createKind("/rpm", "/flow"),
          withState(createKind("/fault"), ["OK", "TRIP"]),
        ),
      });
      await waitFor(() => expect(messageOf("pump")).toMatch(/^fault of format/));
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
      await waitFor(() => expect(held).toHaveBeenCalled());
      // One change, so the form holds the removal once the marker shows.
      const marker = createField("marker", "float");
      await client.icds.dispatch(rec.icd, [
        icd.remove({ path: ["messages"], key: fault.message.key }),
        icd.insert({
          path: ["messages", rec.messages[0].message, "payload", "fields"],
          value: marker,
        }),
      ]);
      await screen.findByRole("treeitem", { name: /^marker/ });
      release();
      const [record] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next[0].messages[0].bindings).toHaveLength(3);
        return next;
      });
      expect(record.messages).toHaveLength(1);
    });

    it("should bind no field of a pointer that a held message gains while the add saves", async () => {
      const rec = await createRpmRecord();
      const { draft, dev } = await renderRead({ records: [rec] });
      const { held, release } = holdBatches(client);
      const dialog = await openAddData(dev, {
        data: sampleOf(
          createKind("/rpm", "/temp"),
          withState(createKind("/fault"), ["OK", "TRIP"]),
        ),
      });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
      await waitFor(() => expect(held).toHaveBeenCalled());
      const temp = createField("temp", "float");
      await client.icds.dispatch(
        rec.icd,
        icd.insert({
          path: ["messages", rec.messages[0].message, "payload", "fields"],
          value: temp,
        }),
      );
      await screen.findByRole("treeitem", { name: /^temp/ });
      release();
      const [record] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next[0].messages).toHaveLength(2);
        return next;
      });
      expect(record.messages[0].bindings).toEqual(rec.messages[0].bindings);
      const { messages } = await client.icds.retrieve(rec.icd);
      expect(
        ICD.jsonFields(messages[0]).filter(({ pointer }) => pointer === "/temp"),
      ).toEqual([temp]);
    });

    it("should index a new read of a held message by the time field that the message gains while the add saves", async () => {
      const rec = await createRpmRecord();
      const untimed: icd.Message = {
        key: uuid.create(),
        name: "fault",
        payload: {
          format: "json",
          match: { type: "present", pointer: "/fault" },
          fields: [createField("fault", "float")],
        },
      };
      const { draft, dev } = await renderRead({
        records: [rec],
        beforeRender: async () =>
          await client.icds.dispatch(
            rec.icd,
            icd.insert({
              path: ["messages"],
              value: untimed,
              after: rec.messages[0].message,
            }),
          ),
      });
      const { held, release } = holdBatches(client);
      const dialog = await openAddData(dev, {
        data: sampleOf(
          createKind("/rpm"),
          withState(createKind("/fault"), ["OK", "TRIP"]),
        ),
      });
      await waitFor(() => expect(messageOf("pump")).toMatch(/^fault of format/));
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: /^Add \d+ fields?$/ }));
      await waitFor(() => expect(held).toHaveBeenCalled());
      // One change, so the form holds the time field once the marker shows.
      const time = createTimeField();
      await client.icds.dispatch(rec.icd, [
        icd.insert({
          path: ["messages", untimed.key, "payload", "fields"],
          value: time,
        }),
        icd.insert({
          path: ["messages", rec.messages[0].message, "payload", "fields"],
          value: createField("marker", "float"),
        }),
      ]);
      await screen.findByRole("treeitem", { name: /^marker/ });
      release();
      const [record] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next[0].messages).toHaveLength(2);
        return next;
      });
      const [, read] = record.messages;
      expect(read.time).toBe(time.key);
      expect(read.bindings.map(({ field }) => field)).toContain(time.key);
      const { messages } = await client.icds.retrieve(rec.icd);
      const message = messages.find(({ key }) => key === untimed.key);
      if (message == null) throw new Error("The fault message is gone");
      expect(
        ICD.jsonFields(message).filter(({ pointer }) => pointer === "/time"),
      ).toEqual([time]);
    });

    it("should read a message of the ICD of a record that fits a new kind", async () => {
      const rec = await createRpmRecord();
      const fault = createFault(rec.messages[0].message);
      const { draft, dev } = await renderRead({
        records: [rec],
        beforeRender: async () => await client.icds.dispatch(rec.icd, fault.insert),
      });
      const dialog = await openAddData(dev, {
        data: sampleOf(createKind("/rpm"), createKind("/fault")),
      });
      await waitFor(() => expect(messageOf("pump")).toMatch(/^fault of format/));
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      await dialog.findByText("1 field selected");
      expect(messageOf("pump")).toMatch(/^fault of format/);
      expect(dialog.queryByText("fault no longer fits")).toBeNull();
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const [record] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next[0].messages).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(record.icd);
      expect(messages.map(({ name }) => name)).toEqual(["pump", "fault"]);
      expect(ICD.jsonFields(messages[1]).map(({ key }) => key)).toEqual([
        fault.time.key,
        fault.fault.key,
      ]);
      expect(record.messages[1]).toMatchObject({
        message: fault.message.key,
        time: fault.time.key,
        bindings: [{ field: fault.time.key }, { field: fault.fault.key }],
      });
    });

    it("should add the picked fields that a held message lacks for a new kind", async () => {
      const rec = await createRpmRecord();
      const fault = createFault(rec.messages[0].message);
      const { draft, dev } = await renderRead({
        records: [rec],
        beforeRender: async () => await client.icds.dispatch(rec.icd, fault.insert),
      });
      const dialog = await openAddData(dev, {
        data: sampleOf(createKind("/rpm"), createKind("/fault", "/code")),
      });
      await dialog.findByText("Adds to fault");
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const [record] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next[0].messages).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(record.icd);
      expect(messages).toHaveLength(2);
      const fields = ICD.jsonFields(messages[1]);
      expect(fields.map(({ pointer }) => pointer)).toEqual([
        "/time",
        "/fault",
        "/code",
      ]);
      expect(record.messages[1].message).toBe(fault.message.key);
      expect(record.messages[1].bindings.map(({ field }) => field)).toEqual(
        fields.map(({ key }) => key),
      );
    });

    it("should make a new message for a new kind when the user picks New message", async () => {
      const rec = await createRpmRecord();
      const fault = createFault(rec.messages[0].message);
      const { draft, dev } = await renderRead({
        records: [rec],
        beforeRender: async () => await client.icds.dispatch(rec.icd, fault.insert),
      });
      const dialog = await openAddData(dev, {
        data: sampleOf(createKind("/rpm"), createKind("/fault")),
      });
      await pickMessage("pump", "New message");
      await waitFor(() => expect(messageOf("pump")).toBe("New message"));
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const [record] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next[0].messages).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(record.icd);
      expect(messages.map(({ name }) => name)).toEqual([
        "pump",
        "fault",
        "oven pump fault",
      ]);
      expect(record.messages[1].message).toBe(messages[2].key);
    });

    it("should make a new message for a new kind that two messages fit equally", async () => {
      const rec = await createRpmRecord();
      const fault = createFault(rec.messages[0].message);
      const twin = createFault(fault.message.key, "twin");
      const { draft, dev } = await renderRead({
        records: [rec],
        beforeRender: async () => {
          await client.icds.dispatch(rec.icd, fault.insert);
          await client.icds.dispatch(rec.icd, twin.insert);
        },
      });
      const dialog = await openAddData(dev, {
        data: sampleOf(createKind("/rpm"), createKind("/fault")),
      });
      await dialog.findByText("Fits 2 messages");
      expect(messageOf("pump")).toBe("New message");
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const [record] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next[0].messages).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(record.icd);
      expect(messages.map(({ name }) => name)).toEqual([
        "pump",
        "fault",
        "twin",
        "oven pump fault",
      ]);
      expect(record.messages[1].message).toBe(messages[3].key);
    });

    it("should read the message that fits a new kind in each ICD of its keys", async () => {
      const pump = await createRpmRecord();
      const valve = await createRpmRecord("valve");
      const pumpFault = createFault(pump.messages[0].message);
      const valveFault = createFault(valve.messages[0].message);
      const { draft, dev } = await renderRead({
        records: [pump, valve],
        beforeRender: async () => {
          await client.icds.dispatch(pump.icd, pumpFault.insert);
          await client.icds.dispatch(valve.icd, valveFault.insert);
        },
      });
      const dialog = await openAddData(dev, {
        data: sampleOf({ ...createKind("/fault"), sources: ["pump", "valve"] }),
      });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      expect(dialog.queryByRole("button", { name: /^Message of / })).toBeNull();
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next.map(({ messages }) => messages.length)).toEqual([2, 2]);
        return next;
      });
      expect(records.map(({ messages }) => messages[1].message)).toEqual([
        pumpFault.message.key,
        valveFault.message.key,
      ]);
      for (const { icd: key } of records)
        expect((await client.icds.retrieve(key)).messages).toHaveLength(2);
    });

    it("should read the message that fits a new kind for a key whose sibling reads it", async () => {
      const pump = await createRpmRecord();
      const fault = createFault(pump.messages[0].message);
      await client.icds.dispatch(pump.icd, fault.insert);
      const reading = kafka.readRecordZ.parse({
        ...pump,
        messages: [...pump.messages, { message: fault.message.key }],
      });
      const valve = kafka.readRecordZ.parse({
        ...pump,
        key: uuid.create(),
        recordKey: "valve",
      });
      const { draft, dev } = await renderRead({ records: [reading, valve] });
      const dialog = await openAddData(dev, {
        data: sampleOf({ ...createKind("/fault"), sources: ["pump", "valve"] }),
      });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: /^Add \d+ field/ }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next[1].messages).toHaveLength(2);
        return next;
      });
      expect(records[1].messages[1].message).toBe(fault.message.key);
      expect((await client.icds.retrieve(pump.icd)).messages).toHaveLength(2);
    });

    it("should not read a held message for a new kind that would take another kind of the record", async () => {
      const rec = await createRpmRecord();
      const time = createTimeField();
      const status: icd.Message = {
        key: uuid.create(),
        name: "status",
        payload: {
          format: "json",
          match: { type: "present", pointer: "/status" },
          fields: [time, createField("status", "float")],
        },
      };
      const { draft, dev } = await renderRead({
        records: [rec],
        beforeRender: async () =>
          await client.icds.dispatch(
            rec.icd,
            icd.insert({
              path: ["messages"],
              value: status,
              after: rec.messages[0].message,
            }),
          ),
      });
      const dialog = await openAddData(dev, {
        data: sampleOf(createKind("/rpm", "/status"), createKind("/fault", "/status")),
      });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      await dialog.findByText("3 fields selected");
      expect(dialog.queryByRole("button", { name: /^Message of / })).toBeNull();
      fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
      const [record] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next[0].messages).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(record.icd);
      expect(messages.map(({ name }) => name)).toEqual([
        "pump",
        "status",
        "oven pump fault",
      ]);
      expect(record.messages[1].message).toBe(messages[2].key);
    });

    it("should give a new message to each of two new kinds that one held message fits", async () => {
      const rec = await createRpmRecord();
      const fault = createFault(rec.messages[0].message);
      const { draft, dev } = await renderRead({
        records: [rec],
        beforeRender: async () => await client.icds.dispatch(rec.icd, fault.insert),
      });
      const dialog = await openAddData(dev, {
        data: sampleOf(createKind("/a", "/fault"), createKind("/b", "/fault")),
      });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      await dialog.findByText("4 fields selected");
      expect(dialog.queryByRole("button", { name: /^Message of / })).toBeNull();
      fireEvent.click(dialog.getByRole("button", { name: "Add 4 fields" }));
      const [record] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next[0].messages).toHaveLength(3);
        return next;
      });
      const { messages } = await client.icds.retrieve(record.icd);
      expect(messages.map(({ name }) => name)).toEqual([
        "pump",
        "fault",
        "oven pump a",
        "oven pump b",
      ]);
      expect(record.messages.slice(1).map(({ message }) => message)).toEqual([
        messages[2].key,
        messages[3].key,
      ]);
    });

    it("should give a new message to the kind of a shape that also has a key of no record", async () => {
      const rec = await createRpmRecord();
      const fault = createFault(rec.messages[0].message);
      const { draft, dev } = await renderRead({
        records: [rec],
        beforeRender: async () => await client.icds.dispatch(rec.icd, fault.insert),
      });
      const dialog = await openAddData(dev, {
        data: sampleOf({ ...createKind("/fault"), sources: ["pump", "valve"] }),
      });
      await waitFor(() => expect(messageOf("pump,")).toMatch(/^fault of format/));
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        expect(next[0].messages).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(rec.icd);
      expect(messages.map(({ name }) => name)).toEqual([
        "pump",
        "fault",
        "oven pump fault",
      ]);
      const [pump, valve] = records;
      expect(pump.messages[1].message).toBe(messages[2].key);
      expect(valve).toMatchObject({ recordKey: "valve", icd: rec.icd });
      expect(valve.messages.map(({ message }) => message)).toEqual([fault.message.key]);
    });

    it("should link a field that two kinds of one held message share to one new enumeration of the labels of both", async () => {
      const time = createTimeField();
      const rec = await createRecord({
        fields: [time, createField("rpm", "float")],
        recordKey: "pump",
        time: time.key,
      });
      const { draft, dev } = await renderRead({ records: [rec] });
      const dialog = await openAddData(dev, {
        data: sampleOf(
          withState(createKind("/rpm"), ["OFF", "ON"]),
          withState(createKind("/fault"), ["FAULT", "OFF"]),
        ),
      });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
      await waitFor(async () => {
        const [record] = await retrieveRecords(draft.key);
        const { messages } = await client.icds.retrieve(record.icd);
        expect(ICD.jsonFields(messages[0])).toMatchObject([
          { pointer: "/time" },
          { pointer: "/rpm" },
          { pointer: "/state", type: "integer" },
          { pointer: "/fault" },
        ]);
      });
      const { name: icdName } = await client.icds.retrieve(rec.icd);
      const name = `${icdName}: state`;
      // The form saves the field only after the batch creates its enumeration.
      await waitFor(async () =>
        expect(await retrieveStoredStates(rec.icd, "/state")).toEqual({
          name,
          entries: [
            { name: "FAULT", value: 0, words: ["FAULT"] },
            { name: "OFF", value: 1, words: ["OFF"] },
            { name: "ON", value: 2, words: ["ON"] },
          ],
        }),
      );
    });

    it("should offer a field of a kind that only the message of another kind reads", async () => {
      const time = createTimeField();
      const rec = await createRecord({
        fields: [time, createField("rpm", "float"), createField("status", "float")],
        recordKey: "pump",
        time: time.key,
        match: { type: "present", pointer: "/rpm" },
      });
      const { draft, dev } = await renderRead({ records: [rec] });
      const dialog = await openAddData(dev, {
        data: sampleOf(createKind("/rpm", "/status"), createKind("/fault", "/status")),
      });
      await dialog.findByText("pump · 2 records with /fault");
      const [read, unread] = dialog.getAllByRole("checkbox", {
        name: "Record /status",
      });
      expect(read).toHaveProperty("disabled", true);
      expect(unread).toHaveProperty("disabled", false);
      fireEvent.click(dialog.getByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const [record] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next[0].messages).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(record.icd);
      expect(ICD.jsonFields(messages[1]).map(({ pointer }) => pointer)).toEqual([
        "/time",
        "/fault",
        "/status",
      ]);
    });

    it("should carry only the fields that the empty key reads for the kind of a key", async () => {
      const time = createTimeField();
      const rec = await createRecord({
        fields: [time, createField("rpm", "float"), createField("status", "string")],
        time: time.key,
        match: { type: "present", pointer: "/rpm" },
      });
      const { draft, dev } = await renderRead({ records: [rec] });
      const { present: _, ...fault } = createKind("/fault", "/status");
      const dialog = await openAddData(dev, { data: sampleOf(fault) });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const pump = await waitFor(async () => {
        const records = await retrieveRecords(draft.key);
        const found = records.find(({ recordKey }) => recordKey === "pump");
        if (found == null) throw new Error("Add data made no record of pump");
        return found;
      });
      const { messages } = await client.icds.retrieve(pump.icd);
      const message = messages.find(({ key }) => key === pump.messages[0].message);
      expect(
        ICD.jsonFields(message).find(({ pointer }) => pointer === "/status"),
      ).toMatchObject({ type: payload.kindOf("float64") });
    });

    it("should show the hint with the fields and count the picks", async () => {
      const { dev } = await renderRead();
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_SHAPE) });
      const temperature = await dialog.findByRole("checkbox", {
        name: "Record /temperature",
      });
      dialog.getByText(
        "Select the fields to read. Records that hold the same fields share a message.",
      );
      expect(dialog.queryByText(/selected$/)).toBeNull();
      fireEvent.click(temperature);
      await dialog.findByText("1 field selected");
    });

    it("should pick a string field with the numbers of its record", async () => {
      const { dev } = await renderRead();
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_SHAPE) });
      const state = await dialog.findByRole("checkbox", { name: "Record /state" });
      expect(state).toHaveProperty("disabled", false);
      fireEvent.click(dialog.getByRole("button", { name: "Select all" }));
      expect(state).toHaveProperty("checked", true);
      dialog.getByRole("button", { name: "Add 2 fields" });
    });

    it("should give each number field the type of its inferred data type", async () => {
      const { draft, dev } = await renderRead();
      const pump = {
        sources: ["pump"],
        fields: [
          createInferredField("/count", "integer", "number"),
          createInferredField("/id", "unsigned", "number"),
          createInferredField("/level", "float", "number"),
        ],
        count: 2,
      };
      const dialog = await openAddData(dev, { data: sampleOf(pump) });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
      const [rec] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(1);
        return next;
      });
      const { messages } = await client.icds.retrieve(rec.icd);
      expect(messages[0].payload).toMatchObject({
        fields: [
          { pointer: "/count", type: "integer" },
          { pointer: "/id", type: "unsigned" },
          { pointer: "/level", type: "float" },
        ],
      });
    });

    it("should add a string field with enum labels as an integer that links a new enumeration of them", async () => {
      const { draft, dev } = await renderRead();
      const pump = {
        sources: ["pump"],
        fields: [
          {
            ...createInferredField("/state", "string", "string"),
            enumLabels: ["OFF", "ON"],
          },
        ],
        count: 3,
      };
      const dialog = await openAddData(dev, { data: sampleOf(pump) });
      const state = await dialog.findByRole("checkbox", { name: "Record /state" });
      const option = state.closest<HTMLElement>('[role="option"]');
      assertDefined(option);
      within(option).getByText("int64");
      fireEvent.click(state);
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const [rec] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(1);
        return next;
      });
      const { messages } = await client.icds.retrieve(rec.icd);
      expect(messages[0].payload).toMatchObject({
        fields: [{ pointer: "/state", type: "integer" }],
      });
      expect(await retrieveStoredStates(rec.icd, "/state")).toEqual({
        name: `${dev.name}: state`,
        entries: [
          { name: "OFF", value: 0, words: ["OFF"] },
          { name: "ON", value: 1, words: ["ON"] },
        ],
      });
    });

    it("should name fields apart when their pointers give one name", async () => {
      const { draft, dev } = await renderRead();
      const pump = {
        sources: ["pump"],
        fields: [
          createInferredField("/a/b", "float", "number"),
          createInferredField("/a_b", "float", "number"),
        ],
        count: 2,
      };
      const dialog = await openAddData(dev, { data: sampleOf(pump) });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const [rec] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(1);
        return next;
      });
      const { messages } = await client.icds.retrieve(rec.icd);
      expect(messages[0].payload).toMatchObject({
        fields: [{ name: "a_b" }, { name: "a_b_2" }],
      });
    });

    it("should show each field's value from the newest record that holds it", async () => {
      const { dev } = await renderRead();
      const records = [
        createSampledRecord(1, { state: "idle" }),
        createSampledRecord(2, { temperature: 61.5 }),
      ];
      const dialog = await openAddData(dev, {
        data: {
          topics: [
            { topic: TOPIC, records, shapes: [OVEN_SHAPE], error: "", missing: false },
          ],
          truncated: false,
        },
      });
      await dialog.findByText("61.5");
      dialog.getByText("idle");
    });

    it("should add later messages to the ICD of the first record", async () => {
      const { draft, dev } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const pump = {
        sources: ["pump"],
        fields: [createInferredField("/pressure", "integer", "number")],
        count: 1,
      };
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_SHAPE, pump) });
      expect(
        await dialog.findByRole("checkbox", { name: "Record /temperature" }),
      ).toHaveProperty("disabled", false);
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record /pressure" }),
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      expect(records[1]).toMatchObject({ icd: records[0].icd, recordKey: "pump" });
      expect(records[1].messages[0].time).toBeUndefined();
      const { messages } = await client.icds.retrieve(records[0].icd);
      expect(messages.map(({ name }) => name)).toEqual(["oven-1", "oven pump"]);
      expect(messages[1].payload).toMatchObject({
        fields: [{ name: "pressure", pointer: "/pressure", type: "integer" }],
      });
    });

    it("should read the message of the task that holds every field of a new key", async () => {
      const time = createTimeField();
      const fields = [
        time,
        createField("temperature", "float"),
        createField("state", "string"),
      ];
      const { draft, dev } = await renderRead({
        fields,
        recordKey: "oven-1",
        time: time.key,
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_SHAPE) });
      await dialog.findByText(/^oven-1 of format/);
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      const [read] = records[0].messages;
      expect(records[1]).toMatchObject({ icd: records[0].icd, recordKey: "oven-2" });
      expect(records[1].messages).toHaveLength(1);
      expect(records[1].messages[0]).toMatchObject({
        message: read.message,
        time: time.key,
      });
      expect(records[1].messages[0].bindings.map(({ field }) => field)).toEqual(
        fields.map(({ key }) => key),
      );
      const { messages } = await client.icds.retrieve(records[0].icd);
      expect(messages.map(({ name }) => name)).toEqual(["oven-1"]);
    });

    describe("while the add saves", () => {
      /**
       * Renders oven-1 reading /time and /temperature, and starts an add of oven-2 that
       * reuses its message and gains /pressure and /state. The batch of the add waits
       * for release.
       */
      const startReuse = async () => {
        const time = createTimeField();
        const temperature = createField("temperature", "float");
        const rendered = await renderRead({
          fields: [time, temperature],
          recordKey: "oven-1",
          time: time.key,
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const [oven] = await retrieveRecords(rendered.draft.key);
        const { held, release } = holdBatches(client);
        const state = createInferredField("/state", "string", "string");
        const shape = {
          ...OVEN_SHAPE,
          sources: ["oven-2"],
          fields: [
            ...OVEN_SHAPE.fields.slice(0, 2),
            createInferredField("/pressure", "float", "number"),
            { ...state, enumLabels: ["OFF", "ON"] },
          ],
        };
        const dialog = await openAddData(rendered.dev, { data: sampleOf(shape) });
        await dialog.findByText(/^oven-1 of format/);
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
        await waitFor(() => expect(held).toHaveBeenCalled());
        return { ...rendered, oven, time, temperature, held, release };
      };

      it("should bind no field of a pointer that the reused message gains", async () => {
        const { draft, oven, time, temperature, release } = await startReuse();
        const pressure = createField("pressure", "float");
        await client.icds.dispatch(
          oven.icd,
          icd.insert({
            path: ["messages", oven.messages[0].message, "payload", "fields"],
            value: pressure,
            after: temperature.key,
          }),
        );
        await screen.findByRole("treeitem", { name: /^pressure/ });
        release();
        const records = await waitFor(async () => {
          const next = await retrieveRecords(draft.key);
          expect(next).toHaveLength(2);
          return next;
        });
        const { messages } = await client.icds.retrieve(oven.icd);
        const fields = ICD.jsonFields(messages[0]);
        expect(fields.map(({ key }) => key).slice(0, 3)).toEqual([
          time.key,
          temperature.key,
          pressure.key,
        ]);
        expect(fields.map(({ pointer }) => pointer)).toEqual([
          "/time",
          "/temperature",
          "/pressure",
          "/state",
        ]);
        expect(records[1].messages[0].bindings.map(({ field }) => field)).toEqual([
          time.key,
          temperature.key,
          fields[3].key,
        ]);
      });

      it("should index a new key by the time field that the reused message gains", async () => {
        const temperature = createField("temperature", "float");
        const { draft, dev } = await renderRead({
          fields: [temperature],
          recordKey: "oven-1",
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const [oven] = await retrieveRecords(draft.key);
        const { held, release } = holdBatches(client);
        const state = createInferredField("/state", "string", "string");
        const shape = {
          ...OVEN_SHAPE,
          sources: ["oven-2"],
          fields: [
            ...OVEN_SHAPE.fields.slice(0, 2),
            { ...state, enumLabels: ["OFF", "ON"] },
          ],
        };
        const dialog = await openAddData(dev, { data: sampleOf(shape) });
        await dialog.findByText(/^oven-1 of format/);
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        fireEvent.click(dialog.getByRole("button", { name: /^Add \d+ fields?$/ }));
        await waitFor(() => expect(held).toHaveBeenCalled());
        const time = createTimeField();
        await client.icds.dispatch(
          oven.icd,
          icd.insert({
            path: ["messages", oven.messages[0].message, "payload", "fields"],
            value: time,
          }),
        );
        await screen.findByRole("treeitem", { name: /^time/ });
        release();
        const records = await waitFor(async () => {
          const next = await retrieveRecords(draft.key);
          expect(next).toHaveLength(2);
          return next;
        });
        const [read] = records[1].messages;
        expect(read.time).toBe(time.key);
        expect(read.bindings.map(({ field }) => field)).toContain(time.key);
      });

      it("should add no record for a new key whose reused message is removed", async () => {
        const { oven, held, release, statuses } = await startReuse();
        await removeMessage(oven);
        await screen.findByText("Message not found");
        release();
        await act(async () => {
          await Promise.allSettled(held.mock.results.map(({ value }) => value));
        });
        expect(statuses).not.toContainEqual(
          expect.objectContaining({ message: "Failed to add data" }),
        );
        expect(screen.queryByRole("treeitem", { name: /oven-2/ })).toBeNull();
      });
    });

    it("should add a field that a held message lacks for a new key", async () => {
      const time = createTimeField();
      const temperature = createField("temperature", "float");
      const { draft, dev } = await renderRead({
        fields: [time, temperature],
        recordKey: "oven-1",
        time: time.key,
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const shape = {
        ...OVEN_SHAPE,
        sources: ["oven-2"],
        fields: [
          ...OVEN_SHAPE.fields.slice(0, 2),
          createInferredField("/pressure", "float", "number"),
        ],
      };
      const dialog = await openAddData(dev, { data: sampleOf(shape) });
      await dialog.findByText(/^oven-1 of format/);
      await dialog.findByText("Adds to oven-1");
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(records[0].icd);
      expect(messages).toHaveLength(1);
      const fields = ICD.jsonFields(messages[0]);
      expect(fields.map(({ pointer }) => pointer)).toEqual([
        "/time",
        "/temperature",
        "/pressure",
      ]);
      expect(records[0].messages[0].bindings).toHaveLength(2);
      expect(records[1].messages[0]).toMatchObject({
        message: messages[0].key,
        time: time.key,
      });
      expect(records[1].messages[0].bindings.map(({ field }) => field)).toEqual(
        fields.map(({ key }) => key),
      );
    });

    /** Expects button to be off, with a tooltip that gives reason. */
    const expectRefused = async (button: HTMLElement, reason: string) => {
      expect(button.getAttribute("aria-disabled")).toBe("true");
      fireEvent.pointerOver(button, { pointerType: "mouse" });
      expect((await screen.findByRole("tooltip")).textContent).toBe(reason);
    };

    describe("for a user who cannot update the ICD", () => {
      /** @returns the name of the ICD of the first record of the task. */
      const icdNameOf = async (key: task.Key) =>
        (await client.icds.retrieve((await retrieveRecords(key))[0].icd)).name;

      /** Renders a task whose message oven-1 lacks /pressure of a sampled new key. */
      const renderPressure = async () => {
        const time = createTimeField();
        const { draft, dev } = await renderRead({
          fields: [time, createField("temperature", "float")],
          recordKey: "oven-1",
          time: time.key,
          as: await createICDReaderClient(client),
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const dialog = await openAddData(dev, {
          data: sampleOf({
            ...OVEN_SHAPE,
            sources: ["oven-2"],
            fields: [
              ...OVEN_SHAPE.fields.slice(0, 2),
              createInferredField("/pressure", "float", "number"),
            ],
          }),
        });
        await dialog.findByText("Adds to oven-1");
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        return { dialog, name: await icdNameOf(draft.key) };
      };

      /** Renders a task whose ICD holds the message fault for the kind of /fault. */
      const renderFault = async (...pointers: string[]) => {
        const rec = await createRpmRecord();
        const fault = createFault(rec.messages[0].message);
        const { dev } = await renderRead({
          records: [rec],
          beforeRender: async () => await client.icds.dispatch(rec.icd, fault.insert),
          as: await createICDReaderClient(client),
        });
        const dialog = await openAddData(dev, {
          data: sampleOf(createKind("/rpm"), createKind("/fault", ...pointers)),
        });
        return { dialog, name: (await client.icds.retrieve(rec.icd)).name };
      };

      it("should refuse fields that a held message lacks, until the user unpicks them", async () => {
        const { dialog, name } = await renderPressure();
        await expectRefused(
          dialog.getByRole("button", { name: "Add 2 fields" }),
          `Adds to oven-1 of ${name}, which you cannot edit`,
        );
        fireEvent.click(dialog.getByRole("checkbox", { name: "Record /pressure" }));
        await waitFor(() =>
          expect(
            dialog
              .getByRole("button", { name: "Add 1 field" })
              .getAttribute("aria-disabled"),
          ).toBeNull(),
        );
      });

      it("should refuse a new message for a new key", async () => {
        const { dialog, name } = await renderPressure();
        await pickMessage("oven-2", "New message");
        await waitFor(() => expect(messageOf("oven-2")).toBe("New message"));
        await expectRefused(
          dialog.getByRole("button", { name: "Add 2 fields" }),
          `New messages go to ${name}, which you cannot edit`,
        );
      });

      it("should refuse fields that a held message lacks for a new kind", async () => {
        const { dialog, name } = await renderFault("/code");
        await dialog.findByText("Adds to fault");
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        await expectRefused(
          dialog.getByRole("button", { name: "Add 2 fields" }),
          `Adds to fault of ${name}, which you cannot edit`,
        );
      });

      it("should refuse a new message for a new kind", async () => {
        const { dialog, name } = await renderFault();
        await pickMessage("pump", "New message");
        await waitFor(() => expect(messageOf("pump")).toBe("New message"));
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        await expectRefused(
          dialog.getByRole("button", { name: "Add 1 field" }),
          `New messages go to ${name}, which you cannot edit`,
        );
      });

      it("should refuse an empty record, which adds a message", async () => {
        const { draft, dev } = await renderRead({
          fields: [createField("temperature", "float")],
          as: await createICDReaderClient(client),
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const dialog = await openAddData(dev, { data: sampleOf() });
        await expectRefused(
          await dialog.findByRole("button", { name: "Add an empty record" }),
          `New messages go to ${await icdNameOf(draft.key)}, which you cannot edit`,
        );
      });
    });

    describe("defaults", () => {
      const optional = (pointer: string) => ({
        ...createInferredField(pointer, "float", "number"),
        optional: true,
      });

      /** A boolean field at pointer that some records lack. */
      const flag = (pointer: string) => ({
        ...createInferredField(pointer, "boolean", "boolean"),
        optional: true,
      });

      type Dialog = Awaited<ReturnType<typeof clickAddData>>;

      /** Types text in the Default input of the field at pointer. */
      const typeDefault = async (dialog: Dialog, pointer: string, text: string) =>
        fireEvent.change(
          await dialog.findByRole("textbox", { name: `Default of ${pointer}` }),
          { target: { value: text } },
        );

      /** @returns the default of the field at pointer of each message of an ICD. */
      const defaultsOf = async (key: string, pointer: string) =>
        (await client.icds.retrieve(key)).messages.map(
          (m) => ICD.jsonFields(m).find((f) => f.pointer === pointer)?.default,
        );

      /** Waits until the Default input of the field at pointer has focus. */
      const expectFocused = async (dialog: Dialog, pointer: string) =>
        await waitFor(() =>
          expect(document.activeElement).toBe(
            dialog.getByRole("textbox", { name: `Default of ${pointer}` }),
          ),
        );

      /** A shape of the keys of sources whose records sometimes hold a flow. */
      const flowOf = (sources: string[]) => ({
        sources,
        fields: [optional("/flow")],
        count: 1,
      });

      /** A shape of a pump that every record of sends a pressure. */
      const PUMP = {
        sources: ["pump"],
        fields: [createInferredField("/pressure", "integer", "number")],
        count: 1,
      };

      /**
       * Renders a task whose records of oven-1 and oven-2 read one message of a
       * temperature. Opens Add data on a sample of a shape of each key.
       */
      const openTwins = async (one: object[], two: object[]) => {
        const rec = await createRecord({
          fields: [createField("temperature", "float")],
          recordKey: "oven-1",
        });
        const twin = kafka.readRecordZ.parse({
          icd: rec.icd,
          recordKey: "oven-2",
          messages: rec.messages,
        });
        const rendered = await renderRead({ records: [rec, twin] });
        await screen.findAllByRole("treeitem", { name: /^temperature/ });
        const temperature = createInferredField("/temperature", "float", "number");
        const shapeOf = (key: string, fields: object[]) => ({
          sources: [key],
          fields: [temperature, ...fields],
          count: 1,
        });
        const dialog = await openAddData(rendered.dev, {
          data: sampleOf(shapeOf("oven-1", one), shapeOf("oven-2", two)),
        });
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        await dialog.findByRole("button", { name: "Add 3 fields" });
        return { ...rendered, dialog };
      };

      it("should append a field with the default that its Default input gives", async () => {
        const time = createTimeField();
        const { draft, dev } = await renderRead({
          fields: [time, createField("temperature", "float")],
          recordKey: "oven-1",
          time: time.key,
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const shape = {
          ...OVEN_SHAPE,
          sources: ["oven-2"],
          fields: [...OVEN_SHAPE.fields.slice(0, 2), optional("/pressure")],
        };
        const dialog = await openAddData(dev, { data: sampleOf(shape) });
        await dialog.findByText("Adds to oven-1 · Missing from some records");
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        await typeDefault(dialog, "/pressure", "0.5");
        fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
        const [rec] = await waitFor(async () => {
          const next = await retrieveRecords(draft.key);
          expect(next).toHaveLength(2);
          return next;
        });
        expect(await defaultsOf(rec.icd, "/pressure")).toEqual([0.5]);
      });

      it("should give a field of a new message the default of its Default input", async () => {
        const { draft, dev } = await renderRead({
          fields: [createField("temperature", "float")],
          recordKey: "oven-1",
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const shape = {
          sources: ["oven-2"],
          fields: [optional("/flow")],
          count: 1,
        };
        const dialog = await openAddData(dev, { data: sampleOf(shape) });
        await dialog.findByText("Missing from some records");
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        await typeDefault(dialog, "/flow", "2");
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        const [rec] = await waitFor(async () => {
          const next = await retrieveRecords(draft.key);
          expect(next).toHaveLength(2);
          return next;
        });
        expect(await defaultsOf(rec.icd, "/flow")).toEqual([undefined, 2]);
      });

      it("should give a field with words the value of the entry whose word its Default input holds", async () => {
        const { draft, dev } = await renderRead({
          fields: [createField("temperature", "float")],
          recordKey: "oven-1",
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const state = {
          ...createInferredField("/state", "string", "string"),
          optional: true,
          enumLabels: ["OFF", "ON"],
        };
        const shape = { sources: ["oven-2"], fields: [state], count: 1 };
        const dialog = await openAddData(dev, { data: sampleOf(shape) });
        await dialog.findByText("Missing from some records");
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        // A number that is no word is refused, though it spells the value of ON.
        await typeDefault(dialog, "/state", "1");
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        await expectFocused(dialog, "/state");
        await typeDefault(dialog, "/state", "ON");
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        const [rec] = await waitFor(async () => {
          const next = await retrieveRecords(draft.key);
          expect(next).toHaveLength(2);
          return next;
        });
        expect(await defaultsOf(rec.icd, "/state")).toEqual([undefined, "1"]);
      });

      it("should give a field that a held record adds the default of its Default input", async () => {
        const temperature = createField("temperature", "float");
        const { draft, dev } = await renderRead({
          fields: [temperature],
          recordKey: "oven-1",
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const shape = {
          sources: ["oven-1"],
          fields: [
            createInferredField("/temperature", "float", "number"),
            optional("/flow"),
          ],
          count: 1,
        };
        const dialog = await openAddData(dev, { data: sampleOf(shape) });
        fireEvent.click(await dialog.findByRole("checkbox", { name: "Record /flow" }));
        await typeDefault(dialog, "/flow", "3");
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        const [rec] = await retrieveRecords(draft.key);
        await waitFor(async () =>
          expect(await defaultsOf(rec.icd, "/flow")).toEqual([3]),
        );
      });

      it("should refuse an add while a Default input spells no value, and focus it", async () => {
        const { draft, dev } = await renderRead({
          fields: [createField("temperature", "float")],
          recordKey: "oven-1",
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const scan = await createScanTask(client, dev);
        const first = await answerCommandsUntil(client, [scan], "sample", {
          browse: { data: browseOf(listTopic(TOPIC), listTopic("plant")) },
          sample: { data: sampleOf(flowOf(["oven-2"])) },
        });
        const dialog = await clickAddData();
        await first.answered;
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        await typeDefault(dialog, "/flow", "fast");
        const second = await answerCommandsUntil(client, [scan], "sample", {
          sample: { data: sampleOfTopic("plant", PUMP) },
        });
        fireEvent.click(dialog.getByRole("checkbox", { name: "Pick plant" }));
        await second.answered;
        const add = await dialog.findByRole("button", { name: "Add 2 fields" });
        expect(add.getAttribute("aria-disabled")).toBeNull();
        fireEvent.click(add);
        await expectFocused(dialog, "/flow");
        expect(await retrieveRecords(draft.key)).toHaveLength(1);
        await typeDefault(dialog, "/flow", "2");
        fireEvent.click(add);
        const records = await waitFor(async () => {
          const next = await retrieveRecords(draft.key);
          expect(next).toHaveLength(3);
          return next;
        });
        expect(await defaultsOf(records[1].icd, "/flow")).toContain(2);
      });

      it("should refuse an empty record while a Default input spells no value", async () => {
        const { draft, dev } = await renderRead({
          fields: [createField("temperature", "float")],
          recordKey: "oven-1",
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const dialog = await openAddData(dev, { data: sampleOf(flowOf(["oven-2"])) });
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        await typeDefault(dialog, "/flow", "fast");
        fireEvent.click(dialog.getByRole("button", { name: "Add an empty record" }));
        await expectFocused(dialog, "/flow");
        expect(await retrieveRecords(draft.key)).toHaveLength(1);
      });

      it("should keep the text of a Default input of a topic that has no sample", async () => {
        const { draft, dev } = await renderRead({ empty: true });
        await screen.findByText("No topics");
        const scan = await createScanTask(client, dev);
        const browse = browseOf(listTopic(TOPIC), listTopic("plant"));
        const first = await answerCommandsUntil(client, [scan], "sample", {
          browse: { data: browse },
          sample: { data: sampleOf(flowOf(["oven-2"])) },
        });
        const dialog = await clickAddData();
        await first.answered;
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        await typeDefault(dialog, "/flow", "2");
        const second = await answerCommandsUntil(client, [scan], "sample", {
          sample: { data: sampleOfTopic("plant", PUMP) },
        });
        fireEvent.click(dialog.getByRole("checkbox", { name: "Pick plant" }));
        await second.answered;
        // The listen drops each sample before it reads plant again, the topic it shows.
        const third = await answerCommandsUntil(client, [scan], "sample", {
          browse: { data: browse },
          sample: { data: sampleOfTopic("plant", PUMP) },
        });
        fireEvent.click(dialog.getByRole("button", { name: "Listen again" }));
        expect((await third.answered)[1].args.topics).toEqual(["plant"]);
        fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
        const topics = await waitFor(async () => {
          const next = await retrieveTopics(draft.key);
          expect(next).toHaveLength(2);
          return next;
        });
        expect(await defaultsOf(topics[0].records[0].icd, "/flow")).toContain(2);
      });

      it("should show no Default input for a field that the reused message holds", async () => {
        const time = createTimeField();
        // A field with a default takes records that lack it.
        const pressure = icd.jsonFieldZ.parse({
          name: "pressure",
          pointer: "/pressure",
          type: "float",
          default: 1,
        });
        const { dev } = await renderRead({
          fields: [time, createField("temperature", "float"), pressure],
          recordKey: "oven-1",
          time: time.key,
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const shape = {
          ...OVEN_SHAPE,
          sources: ["oven-2"],
          fields: [...OVEN_SHAPE.fields.slice(0, 2), optional("/pressure")],
        };
        const dialog = await openAddData(dev, { data: sampleOf(shape) });
        await dialog.findByText(/^oven-1 of format/);
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        await dialog.findByRole("button", { name: "Add 2 fields" });
        dialog.getByText("Missing from some records");
        expect(
          dialog.queryByRole("textbox", { name: "Default of /pressure" }),
        ).toBeNull();
      });

      it("should show no Default input for a field that a read message holds", async () => {
        const temperature = createField("temperature", "float");
        const { dev } = await renderRead({
          fields: [temperature, createField("flow", "float")],
          recordKey: "oven-1",
          bound: { [temperature.key]: 0 },
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const shape = {
          ...flowOf(["oven-1"]),
          fields: [
            createInferredField("/temperature", "float", "number"),
            optional("/flow"),
          ],
        };
        const dialog = await openAddData(dev, { data: sampleOf(shape) });
        fireEvent.click(await dialog.findByRole("checkbox", { name: "Record /flow" }));
        await dialog.findByRole("button", { name: "Add 1 field" });
        expect(dialog.queryByRole("textbox", { name: "Default of /flow" })).toBeNull();
      });

      it("should show one Default input for a field that two shapes add to a message", async () => {
        const mode = (kind: payload.Kind, type: "number" | "string") => ({
          ...createInferredField("/mode", kind, type),
          optional: true,
        });
        const { draft, dialog } = await openTwins(
          [mode("float", "number")],
          [mode("integer", "number"), createInferredField("/door", "string", "string")],
        );
        expect(
          dialog.getAllByRole("textbox", { name: "Default of /mode" }),
        ).toHaveLength(1);
        await typeDefault(dialog, "/mode", "idle");
        fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
        await expectFocused(dialog, "/mode");
        const [rec] = await retrieveRecords(draft.key);
        expect(
          ICD.jsonFields((await client.icds.retrieve(rec.icd)).messages[0]),
        ).toHaveLength(1);
      });

      it("should check a Default input against the field that the add builds", async () => {
        const { draft, dialog } = await openTwins(
          [createInferredField("/level", "integer", "number")],
          [flag("/level"), createInferredField("/door", "string", "string")],
        );
        await typeDefault(dialog, "/level", "true");
        fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
        await expectFocused(dialog, "/level");
        const [rec] = await retrieveRecords(draft.key);
        expect(
          ICD.jsonFields((await client.icds.retrieve(rec.icd)).messages[0]),
        ).toHaveLength(1);
      });

      it("should keep a problem that the extension of a Default input finds", async () => {
        const { draft, dev } = await renderRead({
          fields: [createField("temperature", "float")],
          recordKey: "oven-1",
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const temperature = createInferredField("/temperature", "float", "number");
        // The record of oven-1 reads both shapes, and the extension takes an integer.
        const door = {
          sources: ["oven-1"],
          fields: [
            temperature,
            createInferredField("/level", "integer", "number"),
            createInferredField("/door", "string", "string"),
          ],
          count: 1,
        };
        // oven-2 has no record, so the add also makes it one with its own boolean.
        const tank = {
          sources: ["oven-1", "oven-2"],
          fields: [temperature, flag("/level")],
          count: 2,
        };
        const dialog = await openAddData(dev, { data: sampleOf(door, tank) });
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        await typeDefault(dialog, "/level", "true");
        fireEvent.click(await dialog.findByRole("button", { name: "Add 4 fields" }));
        await expectFocused(dialog, "/level");
        expect(await retrieveRecords(draft.key)).toHaveLength(1);
      });

      it("should show no Default input for a field that every record holds", async () => {
        const { dev } = await renderRead({
          fields: [createField("temperature", "float")],
          recordKey: "oven-1",
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const shape = {
          sources: ["oven-2"],
          fields: [createInferredField("/flow", "float", "number")],
          count: 1,
        };
        const dialog = await openAddData(dev, { data: sampleOf(shape) });
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        await dialog.findByRole("button", { name: "Add 1 field" });
        expect(dialog.queryByRole("textbox", { name: /^Default of/ })).toBeNull();
        expect(dialog.queryByText("Default")).toBeNull();
      });
    });

    it("should add a field once when a held record and a new key both pick it", async () => {
      const time = createTimeField();
      const { draft, dev } = await renderRead({
        fields: [time, createField("temperature", "float")],
        recordKey: "oven-1",
        time: time.key,
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_SHAPE) });
      await dialog.findByText("Adds to oven-1");
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(records[0].icd);
      const fields = ICD.jsonFields(messages[0]);
      expect(fields.map(({ pointer }) => pointer)).toEqual([
        "/time",
        "/temperature",
        "/state",
      ]);
      const state = fields[2].key;
      expect(records[0].messages[0].bindings.map(({ field }) => field)).toContain(
        state,
      );
      expect(records[1].messages[0].bindings.map(({ field }) => field)).toContain(
        state,
      );
    });

    it("should add a field once when a new key and a held record of another topic pick it", async () => {
      const time = createTimeField();
      const held = await createRecord({
        fields: [time, createField("temperature", "float")],
        recordKey: "oven-1",
        time: time.key,
      });
      const pump = kafka.readRecordZ.parse({
        ...held,
        key: uuid.create(),
        recordKey: "pump-1",
      });
      const { draft, dev } = await renderRead({
        records: [held],
        topics: [kafka.readTopicZ.parse({ name: "plant", records: [pump] })],
      });
      await waitFor(() =>
        expect(screen.getAllByRole("treeitem", { name: /^temperature/ })).toHaveLength(
          2,
        ),
      );
      const shapeOf = (key: string) => ({ ...PRESSURE_SHAPE, sources: [key] });
      const scan = await createScanTask(client, dev);
      const first = await answerCommandsUntil(client, [scan], "sample", {
        browse: { data: browseOf(listTopic(TOPIC), listTopic("plant")) },
        sample: { data: sampleOfTopic(TOPIC, shapeOf("oven-2")) },
      });
      const dialog = await clickAddData();
      await first.answered;
      await dialog.findAllByText("Adds to oven-1");
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      const second = await answerCommandsUntil(client, [scan], "sample", {
        sample: { data: sampleOfTopic("plant", shapeOf("pump-1")) },
      });
      fireEvent.click(dialog.getByText("plant"));
      await second.answered;
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 5 fields" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(3);
        return next;
      });
      const { messages } = await client.icds.retrieve(held.icd);
      const fields = ICD.jsonFields(messages[0]);
      expect(fields.map(({ pointer }) => pointer)).toEqual([
        "/time",
        "/temperature",
        "/state",
        "/pressure",
      ]);
      const pressure = fields[3].key;
      const bindsPressure = (key: string) =>
        records
          .find(({ recordKey }) => recordKey === key)
          ?.messages[0].bindings.some(({ field }) => field === pressure);
      expect(bindsPressure("oven-2")).toBe(true);
      expect(bindsPressure("pump-1")).toBe(true);
    });

    it("should add a new message when a held record of a later topic adds a field that a new key cannot read", async () => {
      const time = createTimeField();
      const held = await createRecord({
        fields: [time, createField("temperature", "float")],
        recordKey: "oven-1",
        time: time.key,
      });
      const pump = kafka.readRecordZ.parse({
        ...held,
        key: uuid.create(),
        recordKey: "pump-1",
      });
      const { draft, dev } = await renderRead({
        records: [held],
        topics: [kafka.readTopicZ.parse({ name: "plant", records: [pump] })],
      });
      await waitFor(() =>
        expect(screen.getAllByRole("treeitem", { name: /^temperature/ })).toHaveLength(
          2,
        ),
      );
      const shapeOf = (key: string, pressure: object) => ({
        ...OVEN_SHAPE,
        sources: [key],
        fields: [OVEN_SHAPE.fields[0], OVEN_SHAPE.fields[1], pressure],
      });
      const scan = await createScanTask(client, dev);
      const first = await answerCommandsUntil(client, [scan], "sample", {
        browse: { data: browseOf(listTopic(TOPIC), listTopic("plant")) },
        sample: {
          data: sampleOfTopic(
            TOPIC,
            shapeOf("oven-2", createInferredField("/pressure", "float", "number")),
          ),
        },
      });
      const dialog = await clickAddData();
      await first.answered;
      await dialog.findByText("Adds to oven-1");
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      const second = await answerCommandsUntil(client, [scan], "sample", {
        sample: {
          data: sampleOfTopic(
            "plant",
            shapeOf("pump-1", createInferredField("/pressure", "string", "string")),
          ),
        },
      });
      fireEvent.click(dialog.getByText("plant"));
      await second.answered;
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(3);
        return next;
      });
      const { messages } = await client.icds.retrieve(held.icd);
      expect(messages).toHaveLength(2);
      const fields = ICD.jsonFields(messages[0]);
      expect(fields.map(({ pointer, type }) => [pointer, type])).toEqual([
        ["/time", "timestamp"],
        ["/temperature", "float"],
        ["/pressure", "string"],
      ]);
      const byKey = (key: string) => records.find(({ recordKey }) => recordKey === key);
      expect(byKey("oven-2")?.messages[0].message).toBe(messages[1].key);
      expect(byKey("pump-1")?.messages[0].bindings.map(({ field }) => field)).toContain(
        fields[2].key,
      );
    });

    it("should add a new message when a held record adds a field that a new key cannot read", async () => {
      const time = createTimeField();
      const { draft, dev } = await renderRead({
        fields: [time, createField("temperature", "float")],
        recordKey: "oven-1",
        time: time.key,
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const shapeOf = (key: string, pressure: object) => ({
        ...OVEN_SHAPE,
        sources: [key],
        fields: [OVEN_SHAPE.fields[0], OVEN_SHAPE.fields[1], pressure],
      });
      const dialog = await openAddData(dev, {
        data: sampleOf(
          shapeOf("oven-1", createInferredField("/pressure", "string", "string")),
          shapeOf("oven-2", createInferredField("/pressure", "float", "number")),
        ),
      });
      await dialog.findByText("Adds to oven-1");
      await dialog.findByText(/^oven-1 of format/);
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      await waitFor(() => {
        expect(dialog.queryByText("Adds to oven-1")).toBeNull();
        expect(messageOf("oven-2")).toBe("New message");
      });
      dialog.getByText("oven-1 no longer fits");
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(records[0].icd);
      expect(messages).toHaveLength(2);
      expect(
        ICD.jsonFields(messages[0]).map(({ pointer, type }) => [pointer, type]),
      ).toEqual([
        ["/time", "timestamp"],
        ["/temperature", "float"],
        ["/pressure", "string"],
      ]);
      expect(records[1].messages[0].message).toBe(messages[1].key);
    });

    it("should put the new messages of a topic in the ICD that it reads", async () => {
      const held = await createRecord({
        fields: [createField("pressure", "float")],
        recordKey: "oven-4",
      });
      const { draft, dev, rec } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
        records: [held],
      }).then(async (r) => ({ ...r, rec: (await retrieveRecords(r.draft.key))[0] }));
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const shapeOf = (key: string, name: string) => ({
        sources: [key],
        fields: [createInferredField(`/${name}`, "float", "number")],
        count: 1,
      });
      const dialog = await openAddData(dev, {
        data: sampleOf(shapeOf("oven-2", "pressure"), shapeOf("oven-5", "flow")),
      });
      await dialog.findByText(/^oven-4 of format/);
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(4);
        return next;
      });
      const byKey = (key: string) => records.find(({ recordKey }) => recordKey === key);
      expect(byKey("oven-2")).toMatchObject({
        icd: held.icd,
        messages: [{ message: held.messages[0].message }],
      });
      expect(byKey("oven-5")?.icd).toBe(held.icd);
      const names = async (key: string) =>
        (await client.icds.retrieve(key)).messages.map(({ name }) => name);
      expect(await names(held.icd)).toEqual(["oven-4", "oven oven-5"]);
      expect(await names(rec.icd)).toEqual(["oven-1"]);
    });

    it("should fit a new key against the ICD as it is when the data is added", async () => {
      const { draft, dev } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const [rec] = await retrieveRecords(draft.key);
      const shape = {
        sources: ["oven-2"],
        fields: [createInferredField("/temperature", "float", "number")],
        count: 1,
      };
      const dialog = await openAddData(dev, { data: sampleOf(shape) });
      await dialog.findByText(/^oven-1 of format/);
      const message = rec.messages[0].message;
      const [field] = ICD.jsonFields((await client.icds.retrieve(rec.icd)).messages[0]);
      const payload = ["messages", message, "payload"];
      await client.icds.dispatch(
        rec.icd,
        icd.set({
          path: [...payload, "match"],
          value: { type: "present", pointer: "/fault" },
        }),
      );
      await client.icds.dispatch(
        rec.icd,
        icd.set({ path: [...payload, "fields", field.key, "name"], value: "heat" }),
      );
      await screen.findByRole("treeitem", { name: /^heat/ });
      await waitFor(() =>
        expect(dialog.queryByRole("button", { name: /^Message of / })).toBeNull(),
      );
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      await waitFor(async () =>
        expect(await retrieveRecords(draft.key)).toHaveLength(2),
      );
      const { messages } = await client.icds.retrieve(rec.icd);
      expect(messages.map(({ name }) => name)).toEqual(["oven-1", "oven oven-2"]);
    });

    it("should put a new message in the home ICD when two messages of another ICD tie", async () => {
      const pressure = createField("pressure", "float");
      const held = await createRecord({ fields: [pressure], recordKey: "oven-4" });
      const { draft, dev } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
        records: [held],
        beforeRender: async () =>
          await client.icds.dispatch(
            held.icd,
            icd.insert({
              path: ["messages"],
              value: {
                key: uuid.create(),
                name: "twin",
                payload: {
                  format: "json",
                  fields: [{ ...pressure, key: uuid.create() }],
                },
              },
              after: held.messages[0].message,
            }),
          ),
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const shape = {
        sources: ["oven-2"],
        fields: [createInferredField("/pressure", "float", "number")],
        count: 1,
      };
      const dialog = await openAddData(dev, { data: sampleOf(shape) });
      await dialog.findByText("Fits 2 messages");
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(3);
        return next;
      });
      const added = records.find(({ recordKey }) => recordKey === "oven-2");
      expect(added?.icd).toBe(records[0].icd);
      const names = async (key: string) =>
        (await client.icds.retrieve(key)).messages.map(({ name }) => name);
      expect(await names(records[0].icd)).toEqual(["oven-1", "oven oven-2"]);
      expect(await names(held.icd)).toEqual(["oven-4", "twin"]);
    });

    it("should put a new message in the home ICD when the shape that fits another ICD is not picked", async () => {
      const held = await createRecord({
        fields: [createField("pressure", "float")],
        recordKey: "oven-4",
      });
      const { draft, dev } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
        records: [held],
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const shapeOf = (key: string, name: string) => ({
        sources: [key],
        fields: [createInferredField(`/${name}`, "float", "number")],
        count: 1,
      });
      const dialog = await openAddData(dev, {
        data: sampleOf(shapeOf("oven-2", "pressure"), shapeOf("oven-5", "flow")),
      });
      await dialog.findByText(/^oven-4 of format/);
      fireEvent.click(await dialog.findByRole("checkbox", { name: "Record /flow" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(3);
        return next;
      });
      const added = records.find(({ recordKey }) => recordKey === "oven-5");
      expect(added?.icd).toBe(records[0].icd);
      const names = async (key: string) =>
        (await client.icds.retrieve(key)).messages.map(({ name }) => name);
      expect(await names(records[0].icd)).toEqual(["oven-1", "oven oven-5"]);
      expect(await names(held.icd)).toEqual(["oven-4"]);
    });

    it("should count the messages that hold some fields of a shape", async () => {
      const heldOf = async (key: string) =>
        await createRecord({
          fields: [createField("pressure", "float")],
          recordKey: key,
        });
      const { dev } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
        records: [await heldOf("oven-4"), await heldOf("oven-6")],
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const shape = {
        sources: ["oven-2"],
        fields: [
          createInferredField("/pressure", "float", "number"),
          createInferredField("/flow", "float", "number"),
        ],
        count: 1,
      };
      const dialog = await openAddData(dev, { data: sampleOf(shape) });
      await dialog.findByText("Fits 2 messages");
    });

    describe("picking across ICDs", () => {
      interface Held {
        rec: Kafka.Task.ReadRecord;
        /** The name of the ICD of rec. */
        name: string;
        /** The key of the flow message of the ICD of rec, if any. */
        flow?: icd.MessageKey;
      }

      /**
       * Renders a task whose record of the key oven-1 reads a temperature, while the
       * records of oven-4 and oven-6 read a pressure, each in an ICD of its own. With
       * flow, each of those ICDs also holds a message of a flow.
       */
      const renderTie = async ({ flow = false }: { flow?: boolean } = {}) => {
        const heldOf = async (key: string): Promise<Held> => {
          const rec = await createRecord({
            fields: [createField("pressure", "float")],
            recordKey: key,
          });
          const { name } = await client.icds.retrieve(rec.icd);
          if (!flow) return { rec, name };
          const message: icd.Message = {
            key: uuid.create(),
            name: "flow",
            payload: { format: "json", fields: [createField("flow", "float")] },
          };
          await client.icds.dispatch(
            rec.icd,
            icd.insert({
              path: ["messages"],
              value: message,
              after: rec.messages[0].message,
            }),
          );
          return { rec, name, flow: message.key };
        };
        const x = await heldOf("oven-4");
        const y = await heldOf("oven-6");
        const rendered = await renderRead({
          fields: [createField("temperature", "float")],
          recordKey: "oven-1",
          records: [x.rec, y.rec],
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        return { ...rendered, x, y };
      };

      /** @returns a shape of key with a float at /name for each of names. */
      const floatsOf = (key: string, count: number, ...names: string[]) => ({
        sources: [key],
        fields: names.map((name) => createInferredField(`/${name}`, "float", "number")),
        count,
      });

      /** @returns the records of the task once it holds count of them. */
      const recordsOf = async (key: string, count: number) =>
        await waitFor(async () => {
          const next = await retrieveRecords(key);
          expect(next).toHaveLength(count);
          return next;
        });

      it("should read a message of another ICD that the user picks on a tie", async () => {
        const { draft, dev, y } = await renderTie();
        const dialog = await openAddData(dev, {
          data: sampleOf(floatsOf("oven-2", 1, "pressure")),
        });
        await dialog.findByText("Fits 2 messages");
        expect(messageOf("oven-2")).toBe("New message");
        await pickMessage("oven-2", `oven-6 of ${y.name}`);
        await waitFor(() => expect(messageOf("oven-2")).toBe(`oven-6 of ${y.name}`));
        expect(dialog.queryByText("Fits 2 messages")).toBeNull();
        fireEvent.click(dialog.getByRole("button", { name: "Select all" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        const records = await recordsOf(draft.key, 4);
        const added = records.find(({ recordKey }) => recordKey === "oven-2");
        expect(added?.icd).toBe(y.rec.icd);
        expect(added?.messages.map(({ message }) => message)).toEqual([
          y.rec.messages[0].message,
        ]);
      });

      it("should move the shapes of a key to the ICD of the latest pick", async () => {
        const { draft, dev, x, y } = await renderTie({ flow: true });
        const dialog = await openAddData(dev, {
          data: sampleOf(
            floatsOf("oven-2", 1, "pressure"),
            floatsOf("oven-2", 2, "flow"),
          ),
        });
        await pickMessage("oven-2 · 1", `oven-4 of ${x.name}`);
        await waitFor(() =>
          expect(messageOf("oven-2 · 1")).toBe(`oven-4 of ${x.name}`),
        );
        expect(messageOf("oven-2 · 2")).toBe(`flow of ${x.name}`);
        await pickMessage("oven-2 · 2", `flow of ${y.name}`);
        await waitFor(() =>
          expect(messageOf("oven-2 · 1")).toBe(`oven-6 of ${y.name}`),
        );
        await dialog.findByText("Moved with oven-2 · 2 records");
        fireEvent.click(dialog.getByRole("button", { name: "Select all" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
        const records = await recordsOf(draft.key, 4);
        const added = records.find(({ recordKey }) => recordKey === "oven-2");
        expect(added?.icd).toBe(y.rec.icd);
        expect(added?.messages.map(({ message }) => message).sort()).toEqual(
          [y.rec.messages[0].message, y.flow].sort(),
        );
      });

      it("should give the other keys their best fit in the ICD that a pick chose", async () => {
        const { draft, dev, y } = await renderTie({ flow: true });
        const dialog = await openAddData(dev, {
          data: sampleOf(
            floatsOf("oven-2", 1, "pressure"),
            floatsOf("oven-5", 1, "flow"),
            floatsOf("oven-7", 1, "level"),
          ),
        });
        expect(await dialog.findAllByText("Fits 2 messages")).toHaveLength(2);
        await pickMessage("oven-2", `oven-6 of ${y.name}`);
        await waitFor(() => expect(messageOf("oven-5")).toBe(`flow of ${y.name}`));
        expect(dialog.queryByText("Fits 2 messages")).toBeNull();
        fireEvent.click(dialog.getByRole("button", { name: "Select all" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 3 fields" }));
        const records = await recordsOf(draft.key, 6);
        for (const key of ["oven-2", "oven-5", "oven-7"])
          expect(records.find(({ recordKey }) => recordKey === key)?.icd).toBe(
            y.rec.icd,
          );
        const { messages } = await client.icds.retrieve(y.rec.icd);
        expect(messages.map(({ name }) => name)).toEqual([
          "oven-6",
          "flow",
          "oven oven-7",
        ]);
      });

      it("should keep a pick in one ICD when a later pick of another key chose another", async () => {
        const { draft, dev, x, y } = await renderTie({ flow: true });
        const dialog = await openAddData(dev, {
          data: sampleOf(
            floatsOf("oven-2", 1, "pressure"),
            floatsOf("oven-5", 1, "flow"),
          ),
        });
        await pickMessage("oven-5", `flow of ${x.name}`);
        await waitFor(() => expect(messageOf("oven-5")).toBe(`flow of ${x.name}`));
        await pickMessage("oven-2", `oven-6 of ${y.name}`);
        await waitFor(() => expect(messageOf("oven-2")).toBe(`oven-6 of ${y.name}`));
        expect(messageOf("oven-5")).toBe(`flow of ${x.name}`);
        expect(dialog.queryByText(/^Moved with/)).toBeNull();
        fireEvent.click(dialog.getByRole("button", { name: "Select all" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
        const records = await recordsOf(draft.key, 5);
        const icdOf = (key: string) =>
          records.find(({ recordKey }) => recordKey === key)?.icd;
        expect(icdOf("oven-5")).toBe(x.rec.icd);
        expect(icdOf("oven-2")).toBe(y.rec.icd);
      });
    });

    it("should add a new message when a held message has no timestamp field for the index", async () => {
      const time = icd.jsonFieldZ.parse({
        name: "time",
        pointer: "/time",
        type: "json",
      });
      const { draft, dev } = await renderRead({
        fields: [time, createField("temperature", "float")],
        recordKey: "oven-1",
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const shape = {
        ...OVEN_SHAPE,
        sources: ["oven-2"],
        fields: OVEN_SHAPE.fields.slice(0, 2),
      };
      const dialog = await openAddData(dev, { data: sampleOf(shape) });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      expect(dialog.queryByRole("button", { name: /^Message of / })).toBeNull();
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(records[0].icd);
      expect(messages.map(({ name }) => name)).toEqual(["oven-1", "oven oven-2"]);
    });

    it("should fit a message to the records of its kind at a key that holds several kinds", async () => {
      const { dev } = await renderRead({
        fields: [createField("kind", "string"), createField("temperature", "float")],
        recordKey: "oven-1",
        match: { type: "string", pointer: "/kind", value: "reading" },
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      // Each shape holds one record, so its /kind holds one value.
      const shapeOf = (kind: string, field: json.InferredField) => ({
        sources: ["oven-2"],
        fields: [
          {
            ...createInferredField("/kind", "string", "string"),
            sample: JSON.stringify(kind),
            constant: true,
          },
          field,
        ],
        count: 1,
        present: field.pointer,
      });
      const recordOf = (offset: number, value: object) => ({
        ...createSampledRecord(offset, value),
        key: "oven-2",
      });
      const shapes = [
        shapeOf("reading", createInferredField("/temperature", "float", "number")),
        shapeOf("status", createInferredField("/code", "string", "string")),
      ];
      const records = [
        recordOf(1, { kind: "reading", temperature: 21 }),
        recordOf(2, { kind: "status", code: "ok" }),
      ];
      const data = {
        topics: [{ topic: TOPIC, records, shapes, error: "", missing: false }],
        truncated: false,
      };
      const dialog = await openAddData(dev, { data });
      await dialog.findByText(/^oven-1 of format/);
    });

    /** A shape of the key oven-2 that holds a temperature. */
    const OVEN_2_SHAPE = {
      sources: ["oven-2"],
      fields: [createInferredField("/temperature", "float", "number")],
      count: 1,
    };

    interface TwinsParams {
      /** The fields of twin. */
      fields?: icd.JSONField[];
      beforeRender?: (
        dev: kafka.cluster.Cluster,
        rec: Kafka.Task.ReadRecord,
        twin: icd.Message,
      ) => Promise<unknown>;
    }

    /**
     * Renders a task whose record of the key oven-1 reads a message of a temperature,
     * while its ICD holds twin, a second message.
     */
    const renderTwins = async ({
      fields = [createField("temperature", "float")],
      beforeRender,
    }: TwinsParams = {}) => {
      const twin: icd.Message = {
        key: uuid.create(),
        name: "twin",
        payload: { format: "json", fields },
      };
      const rec = await createRecord({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
      });
      await client.icds.dispatch(
        rec.icd,
        icd.insert({
          path: ["messages"],
          value: twin,
          after: rec.messages[0].message,
        }),
      );
      const rendered = await renderRead({
        records: [rec],
        beforeRender: async (dev) => await beforeRender?.(dev, rec, twin),
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      return { ...rendered, rec, twin };
    };

    /** Stores a read on dev at the key oven-2 for twin, a message of rec's ICD. */
    const storeTwin = async (
      dev: kafka.cluster.Cluster,
      rec: Kafka.Task.ReadRecord,
      twin: icd.Message,
    ) => {
      const stored = kafka.readRecordZ.parse({
        icd: rec.icd,
        recordKey: "oven-2",
        messages: [{ message: twin.key }],
      });
      await storeChannels(dev.key, stored, { index: 0, channels: {} });
    };

    it("should add a new message for a new key that two messages fit equally", async () => {
      const { draft, dev, rec } = await renderTwins();
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_2_SHAPE) });
      await dialog.findByText("Fits 2 messages");
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      await waitFor(async () =>
        expect(await retrieveRecords(draft.key)).toHaveLength(2),
      );
      const { messages } = await client.icds.retrieve(rec.icd);
      expect(messages.map(({ name }) => name)).toEqual([
        "oven-1",
        "twin",
        "oven oven-2",
      ]);
    });

    it("should read the message that the device stores channels for at a new key", async () => {
      const { draft, dev, rec, twin } = await renderTwins({ beforeRender: storeTwin });
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_2_SHAPE) });
      await dialog.findByText(/^twin of format/);
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      expect(records[1].messages.map(({ message }) => message)).toEqual([twin.key]);
      const { messages } = await client.icds.retrieve(rec.icd);
      expect(messages).toHaveLength(2);
    });

    describe("picking the message", () => {
      it("should read a message that the user picks over the best one", async () => {
        const { draft, dev, rec } = await renderTwins({ beforeRender: storeTwin });
        const { name, messages } = await client.icds.retrieve(rec.icd);
        const dialog = await openAddData(dev, { data: sampleOf(OVEN_2_SHAPE) });
        await waitFor(() => expect(messageOf("oven-2")).toBe(`twin of ${name}`));
        await pickMessage("oven-2", `oven-1 of ${name}`);
        await waitFor(() => expect(messageOf("oven-2")).toBe(`oven-1 of ${name}`));
        fireEvent.click(dialog.getByRole("button", { name: "Select all" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        const records = await waitFor(async () => {
          const next = await retrieveRecords(draft.key);
          expect(next).toHaveLength(2);
          return next;
        });
        expect(records[1].messages.map(({ message }) => message)).toEqual([
          messages[0].key,
        ]);
        expect((await client.icds.retrieve(rec.icd)).messages).toHaveLength(2);
      });

      it("should add a new message when the user picks it over a fit", async () => {
        const { draft, dev, rec } = await renderTwins({ beforeRender: storeTwin });
        const { name } = await client.icds.retrieve(rec.icd);
        const dialog = await openAddData(dev, { data: sampleOf(OVEN_2_SHAPE) });
        await pickMessage("oven-2", "New message");
        await waitFor(() => expect(messageOf("oven-2")).toBe("New message"));
        expect(dialog.queryByText(`twin of ${name}`)).toBeNull();
        fireEvent.click(dialog.getByRole("button", { name: "Select all" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        await waitFor(async () =>
          expect(await retrieveRecords(draft.key)).toHaveLength(2),
        );
        const { messages } = await client.icds.retrieve(rec.icd);
        expect(messages.map(({ name }) => name)).toEqual([
          "oven-1",
          "twin",
          "oven oven-2",
        ]);
      });

      it("should read the message that the user picks of two that tie", async () => {
        const { draft, dev, rec, twin } = await renderTwins();
        const { name } = await client.icds.retrieve(rec.icd);
        const dialog = await openAddData(dev, { data: sampleOf(OVEN_2_SHAPE) });
        await dialog.findByText("Fits 2 messages");
        expect(messageOf("oven-2")).toBe("New message");
        await pickMessage("oven-2", `twin of ${name}`);
        await waitFor(() => expect(messageOf("oven-2")).toBe(`twin of ${name}`));
        expect(dialog.queryByText("Fits 2 messages")).toBeNull();
        fireEvent.click(dialog.getByRole("button", { name: "Select all" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        const records = await waitFor(async () => {
          const next = await retrieveRecords(draft.key);
          expect(next).toHaveLength(2);
          return next;
        });
        expect(records[1].messages.map(({ message }) => message)).toEqual([twin.key]);
      });

      it("should show no message select for a key that a record reads", async () => {
        const { dev } = await renderTwins();
        const held = {
          ...OVEN_2_SHAPE,
          sources: ["oven-1"],
          fields: [
            ...OVEN_2_SHAPE.fields,
            createInferredField("/pressure", "float", "number"),
          ],
        };
        await openAddData(dev, { data: sampleOf(held, OVEN_2_SHAPE) });
        await waitFor(() => getMessageSelect("oven-2"));
        expect(
          screen.queryByRole("button", { name: /^Message of oven-1 / }),
        ).toBeNull();
      });

      it("should read a new message when an append makes the pick unfit", async () => {
        const { dev, rec } = await renderTwins();
        const { name } = await client.icds.retrieve(rec.icd);
        const held = {
          ...OVEN_2_SHAPE,
          sources: ["oven-1"],
          fields: [
            ...OVEN_2_SHAPE.fields,
            createInferredField("/pressure", "string", "string"),
          ],
        };
        const free = {
          ...OVEN_2_SHAPE,
          fields: [
            ...OVEN_2_SHAPE.fields,
            createInferredField("/pressure", "float", "number"),
            createInferredField("/flow", "float", "number"),
          ],
        };
        const dialog = await openAddData(dev, { data: sampleOf(held, free) });
        await pickMessage("oven-2", `oven-1 of ${name}`);
        await waitFor(() => expect(messageOf("oven-2")).toBe(`oven-1 of ${name}`));
        fireEvent.click(dialog.getByRole("button", { name: "Select all" }));
        await waitFor(() => expect(messageOf("oven-2")).toBe("New message"));
        dialog.getByText("oven-1 no longer fits");
      });

      it("should keep New message when the user picks it while the pick does not fit", async () => {
        const { dev, rec } = await renderTwins();
        const { name } = await client.icds.retrieve(rec.icd);
        const held = {
          ...OVEN_2_SHAPE,
          sources: ["oven-1"],
          fields: [
            ...OVEN_2_SHAPE.fields,
            createInferredField("/pressure", "string", "string"),
          ],
        };
        const free = {
          ...OVEN_2_SHAPE,
          fields: [
            ...OVEN_2_SHAPE.fields,
            createInferredField("/pressure", "float", "number"),
            createInferredField("/flow", "float", "number"),
          ],
        };
        const dialog = await openAddData(dev, { data: sampleOf(held, free) });
        await pickMessage("oven-2", `oven-1 of ${name}`);
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        await dialog.findByText("oven-1 no longer fits");
        expect(messageOf("oven-2")).toBe("New message");
        await pickMessage("oven-2", "New message");
        // The held key of oven-1 no longer appends its text pressure to oven-1.
        const [heldPressure] = dialog.getAllByRole("checkbox", {
          name: "Record /pressure",
        });
        fireEvent.click(heldPressure);
        await waitFor(() =>
          expect(dialog.queryByText("oven-1 no longer fits")).toBeNull(),
        );
        expect(messageOf("oven-2")).toBe("New message");
      });

      it("should read the best message again when a new sample does not fit the pick", async () => {
        const { dev, rec } = await renderTwins({
          fields: [
            icd.jsonFieldZ.parse({
              name: "temperature",
              pointer: "/temperature",
              type: "json",
            }),
          ],
        });
        const { name } = await client.icds.retrieve(rec.icd);
        const scan = await createScanTask(client, dev);
        const first = await answerCommandsUntil(client, [scan], "sample", {
          browse: { data: browseOf(listTopic(TOPIC)) },
          sample: { data: sampleOf(OVEN_2_SHAPE) },
        });
        const dialog = await clickAddData();
        await first.answered;
        await pickMessage("oven-2", `oven-1 of ${name}`);
        await waitFor(() => expect(messageOf("oven-2")).toBe(`oven-1 of ${name}`));
        const text = {
          ...OVEN_2_SHAPE,
          fields: [createInferredField("/temperature", "string", "string")],
        };
        const second = await answerCommandsUntil(client, [scan], "sample", {
          browse: { data: browseOf(listTopic(TOPIC)) },
          sample: { data: sampleOf(text) },
        });
        fireEvent.click(dialog.getByRole("button", { name: "Listen again" }));
        await second.answered;
        await waitFor(() => expect(messageOf("oven-2")).toBe(`twin of ${name}`));
      });
    });

    interface StoredElsewhereParams {
      /** The fields of twin. */
      fields?: icd.JSONField[];
      /** The client that renders the task. */
      as?: Synnax;
    }

    /**
     * Renders a task with records, while the device stores channels at the key oven-2
     * for twin, a message of fields of another ICD. Deletes both after the test.
     */
    const renderStored = async (
      records: Kafka.Task.ReadRecord[],
      fields: icd.JSONField[],
      as?: Synnax,
    ) => {
      const twin: icd.Message = {
        key: uuid.create(),
        name: "twin",
        payload: { format: "json", fields },
      };
      const elsewhere = await client.icds.create({
        key: createSecondKey(),
        name: uniqueName("elsewhere"),
        messages: [twin],
      });
      const stored = kafka.readRecordZ.parse({
        icd: elsewhere.key,
        recordKey: "oven-2",
        messages: [{ message: twin.key }],
      });
      const rendered = await renderRead({
        records,
        as,
        beforeRender: async (d) =>
          await storeChannels(d.key, stored, { index: 0, channels: {} }),
      });
      // The Core deletes no ICD that a task uses.
      onTestFinished(async () => {
        await client.tasks.delete(rendered.draft.key);
        await client.icds.delete(elsewhere.key);
      });
      return { ...rendered, twin, elsewhere };
    };

    /**
     * Renders a task whose record reads an ICD that holds a temperature, while the
     * device stores channels at the key oven-2 for twin, a message of another ICD.
     */
    const renderStoredElsewhere = async ({
      fields = [createField("temperature", "float")],
      as,
    }: StoredElsewhereParams = {}) => {
      const rec = await createRecord({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
      });
      const rendered = await renderStored([rec], fields, as);
      await screen.findByRole("treeitem", { name: /^temperature/ });
      return { ...rendered, rec };
    };

    /** A shape of the key oven-2 that holds a temperature and a pressure. */
    const OVEN_2_PRESSURE_SHAPE = {
      ...OVEN_2_SHAPE,
      fields: [
        ...OVEN_2_SHAPE.fields,
        createInferredField("/pressure", "float", "number"),
      ],
    };

    it("should read a stored message of an ICD that no record reads", async () => {
      const { draft, dev, rec, twin, elsewhere } = await renderStoredElsewhere();
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_2_SHAPE) });
      await dialog.findByText(`twin of ${elsewhere.name}`);
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      expect(records[1].icd).toBe(elsewhere.key);
      expect(records[1].messages.map(({ message }) => message)).toEqual([twin.key]);
      expect((await client.icds.retrieve(elsewhere.key)).messages).toHaveLength(1);
      expect((await client.icds.retrieve(rec.icd)).messages).toHaveLength(1);
    });

    it("should add a field to a stored message of an ICD that no record reads", async () => {
      const { draft, dev, elsewhere } = await renderStoredElsewhere();
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_2_PRESSURE_SHAPE) });
      await dialog.findByText(`twin of ${elsewhere.name}`);
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      const [message] = (await client.icds.retrieve(elsewhere.key)).messages;
      const fields = ICD.jsonFields(message);
      expect(fields.map(({ pointer }) => pointer)).toEqual([
        "/temperature",
        "/pressure",
      ]);
      expect(records[1].messages[0].bindings.map(({ field }) => field)).toEqual(
        fields.map(({ key }) => key),
      );
    });

    it("should rank an ICD for only the topic that stores its message", async () => {
      const { dev, rec, elsewhere } = await renderStoredElsewhere({
        fields: [createField("temperature", "float"), createField("pressure", "float")],
      });
      const home = await client.icds.retrieve(rec.icd);
      const scan = await createScanTask(client, dev);
      const first = await answerCommandsUntil(client, [scan], "sample", {
        browse: { data: browseOf(listTopic(TOPIC), listTopic("plant")) },
        sample: { data: sampleOf(OVEN_2_PRESSURE_SHAPE) },
      });
      const dialog = await clickAddData();
      await first.answered;
      await dialog.findByText(`twin of ${elsewhere.name}`);
      const second = await answerCommandsUntil(client, [scan], "sample", {
        sample: { data: sampleOfTopic("plant", OVEN_2_PRESSURE_SHAPE) },
      });
      fireEvent.click(dialog.getByText("plant"));
      await second.answered;
      await dialog.findByText(`${home.messages[0].name} of ${home.name}`);
      expect(dialog.queryByText(`twin of ${elsewhere.name}`)).toBeNull();
    });

    it("should add to a found ICD with no new ICD when the task holds no records", async () => {
      // The Core refuses this client a new ICD, so the add works only if it makes none.
      const fresh = await createICDClient(client, ["retrieve", "update"]);
      const { draft, dev, twin, elsewhere } = await renderStored(
        [],
        [createField("temperature", "float")],
        fresh,
      );
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_2_PRESSURE_SHAPE) });
      await dialog.findByText(`twin of ${elsewhere.name}`);
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: /^Add \d+ field/ }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(1);
        return next;
      });
      expect(records[0].icd).toBe(elsewhere.key);
      expect(records[0].messages.map(({ message }) => message)).toEqual([twin.key]);
    });

    it("should link a new enumeration, named after a found ICD, from a field with labels that the ICD gains", async () => {
      const { draft, dev, elsewhere } = await renderStored(
        [],
        [createField("temperature", "float")],
      );
      const state = {
        ...createInferredField("/state", "string", "string"),
        enumLabels: ["OFF", "ON"],
      };
      const shape = { ...OVEN_2_SHAPE, fields: [...OVEN_2_SHAPE.fields, state] };
      const dialog = await openAddData(dev, { data: sampleOf(shape) });
      await dialog.findByText(`twin of ${elsewhere.name}`);
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      fireEvent.click(dialog.getByRole("button", { name: /^Add \d+ field/ }));
      await waitFor(async () =>
        expect(await retrieveRecords(draft.key)).toHaveLength(1),
      );
      expect(await retrieveStoredStates(elsewhere.key, "/state")).toEqual({
        name: `${elsewhere.name}: state`,
        entries: [
          { name: "OFF", value: 0, words: ["OFF"] },
          { name: "ON", value: 1, words: ["ON"] },
        ],
      });
    });

    it("should leave a found ICD as it was when the Core refuses the add", async () => {
      // The Core refuses this client a new ICD, which the new message of plant needs
      // with no records, so it refuses the whole add.
      const fresh = await createICDClient(client, ["retrieve", "update"]);
      const { dev, statuses, elsewhere } = await renderStored(
        [],
        [createField("temperature", "float")],
        fresh,
      );
      const scan = await createScanTask(client, dev);
      const first = await answerCommandsUntil(client, [scan], "sample", {
        browse: { data: browseOf(listTopic(TOPIC), listTopic("plant")) },
        sample: { data: sampleOf(OVEN_2_PRESSURE_SHAPE) },
      });
      const dialog = await clickAddData();
      await first.answered;
      await dialog.findByText(`twin of ${elsewhere.name}`);
      fireEvent.click(dialog.getByRole("button", { name: "Select all" }));
      const second = await answerCommandsUntil(client, [scan], "sample", {
        sample: { data: sampleOfTopic("plant", OVEN_2_PRESSURE_SHAPE) },
      });
      fireEvent.click(dialog.getByRole("checkbox", { name: "Pick plant" }));
      await second.answered;
      fireEvent.click(await dialog.findByRole("button", { name: "Add 4 fields" }));
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({ message: "Failed to add data" }),
        ),
      );
      const [twin] = (await client.icds.retrieve(elsewhere.key)).messages;
      expect(ICD.jsonFields(twin).map(({ pointer }) => pointer)).toEqual([
        "/temperature",
      ]);
    });

    describe("searching the ICDs", () => {
      // The query of the list that the dialog searches.
      const LIST = { limit: 50 };
      // A full first page of ICDs that the Core lists before random ones.
      let firstPage: icd.ICD[] = [];
      beforeAll(async () => {
        firstPage = await client.icds.create(
          Array.from({ length: LIST.limit }, () => ({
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

      it("should search the ICDs only while Add data is open", async () => {
        const { fresh, list } = createFresh();
        const retrieve = vi.spyOn(list, "retrieve");
        const more = vi.spyOn(list, "more");
        const { dev, elsewhere } = await renderStoredElsewhere({ as: fresh });
        expect(retrieve).not.toHaveBeenCalled();
        const dialog = await openAddData(dev, { data: sampleOf(OVEN_2_SHAPE) });
        await dialog.findByText(`twin of ${elsewhere.name}`);
        expect(more).toHaveBeenCalled();
      });

      it("should not search for a stored message that an open ICD holds", async () => {
        const { fresh, list } = createFresh();
        const more = vi.spyOn(list, "more");
        const rec = await createRecord({
          fields: [createField("temperature", "float")],
          recordKey: "oven-1",
        });
        const stored = kafka.readRecordZ.parse({
          ...rec,
          key: uuid.create(),
          recordKey: "oven-2",
        });
        const { dev } = await renderRead({
          records: [rec],
          as: fresh,
          beforeRender: async (d) =>
            await storeChannels(d.key, stored, { index: 0, channels: {} }),
        });
        await screen.findByRole("treeitem", { name: /^temperature/ });
        const { name, messages } = await client.icds.retrieve(rec.icd);
        const dialog = await openAddData(dev, { data: sampleOf(OVEN_2_SHAPE) });
        await dialog.findByText(`${messages[0].name} of ${name}`);
        expect(more).not.toHaveBeenCalled();
      });

      it("should wait for a search to finish before it adds", async () => {
        const { fresh, list } = createFresh();
        const read = list.more.bind(list);
        let release = () => {};
        const gate = new Promise<void>((resolve) => {
          release = resolve;
        });
        vi.spyOn(list, "more").mockImplementation(async (size) => {
          await gate;
          return await read(size);
        });
        const { draft, dev, twin, elsewhere } = await renderStoredElsewhere({
          as: fresh,
        });
        const dialog = await openAddData(dev, { data: sampleOf(OVEN_2_SHAPE) });
        await dialog.findByText("Finding messages");
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        expect(screen.getByRole("button", { name: "Add 1 field" })).toBeDefined();
        expect(await retrieveRecords(draft.key)).toHaveLength(1);
        release();
        const records = await waitFor(async () => {
          const next = await retrieveRecords(draft.key);
          expect(next).toHaveLength(2);
          return next;
        });
        expect(records[1].icd).toBe(elsewhere.key);
        expect(records[1].messages.map(({ message }) => message)).toEqual([twin.key]);
      });

      /**
       * Opens Add data as a user who can only read ICDs, on a task with no records,
       * while a search holds twin, which lacks the sampled /pressure.
       * @returns release, which lets the search finish.
       */
      const openHeld = async () => {
        const reader = await createICDReaderClient(client);
        const list = reader.icds.watch(LIST);
        const read = list.more.bind(list);
        let release = () => {};
        const gate = new Promise<void>((resolve) => {
          release = resolve;
        });
        vi.spyOn(list, "more").mockImplementation(async (size) => {
          await gate;
          return await read(size);
        });
        const { draft, dev, elsewhere } = await renderStored(
          [],
          [createField("temperature", "float")],
          reader,
        );
        const dialog = await openAddData(dev, {
          data: sampleOf(OVEN_2_PRESSURE_SHAPE),
        });
        await dialog.findByText("Finding messages");
        return { draft, dialog, elsewhere, release };
      };

      /** Lets the search finish, then runs the add that it held. */
      const finishSearch = async (
        dialog: ReturnType<typeof within>,
        release: () => void,
      ) => {
        release();
        await waitFor(() => expect(dialog.queryByText("Finding messages")).toBeNull());
        await act(async () => {});
      };

      it("should refuse a held add once the search finds an ICD that the user cannot update", async () => {
        const { draft, dialog, elsewhere, release } = await openHeld();
        fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
        fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
        await finishSearch(dialog, release);
        await expectRefused(
          dialog.getByRole("button", { name: "Add 2 fields" }),
          `Adds to twin of ${elsewhere.name}, which you cannot edit`,
        );
        expect(await retrieveRecords(draft.key)).toHaveLength(0);
        const [twin] = (await client.icds.retrieve(elsewhere.key)).messages;
        expect(ICD.jsonFields(twin).map(({ pointer }) => pointer)).toEqual([
          "/temperature",
        ]);
      });

      it("should refuse a held empty record once the search finds an ICD that the user cannot update", async () => {
        const { draft, dialog, elsewhere, release } = await openHeld();
        // twin holds /temperature, so only the empty record edits its ICD.
        fireEvent.click(
          await dialog.findByRole("checkbox", { name: "Record /temperature" }),
        );
        fireEvent.click(dialog.getByRole("button", { name: "Add an empty record" }));
        await finishSearch(dialog, release);
        await expectRefused(
          dialog.getByRole("button", { name: "Add an empty record" }),
          `New messages go to ${elsewhere.name}, which you cannot edit`,
        );
        expect(await retrieveRecords(draft.key)).toHaveLength(0);
        expect((await client.icds.retrieve(elsewhere.key)).messages).toHaveLength(1);
      });

      it("should not wait for the search of a topic that the add does not use", async () => {
        const { fresh, list } = createFresh();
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
        const { draft, dev } = await renderStoredElsewhere({ as: fresh });
        const scan = await createScanTask(client, dev);
        const first = await answerCommandsUntil(client, [scan], "sample", {
          browse: { data: browseOf(listTopic(TOPIC), listTopic("plant")) },
          sample: { data: sampleOf(OVEN_2_SHAPE) },
        });
        const dialog = await clickAddData();
        await first.answered;
        await dialog.findByText("Finding messages");
        const second = await answerCommandsUntil(client, [scan], "sample", {
          sample: { data: sampleOfTopic("plant", OVEN_2_SHAPE) },
        });
        fireEvent.click(dialog.getByRole("checkbox", { name: "Pick plant" }));
        await second.answered;
        await dialog.findByText("1 field selected");
        fireEvent.click(dialog.getByText(TOPIC));
        await dialog.findByText("Finding messages");
        fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
        const topics = await waitFor(async () => {
          const next = await retrieveTopics(draft.key);
          expect(next).toHaveLength(2);
          return next;
        });
        expect(topics.map(({ name }) => name)).toEqual([TOPIC, "plant"]);
      });
    });

    it("should not edit an ICD whose message the dialog only ranks", async () => {
      const begin = vi.spyOn(client.icds, "beginTransaction");
      onTestFinished(() => begin.mockRestore());
      const { container, draft, dev, elsewhere } = await renderStoredElsewhere();
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_2_SHAPE) });
      await dialog.findByText(`twin of ${elsewhere.name}`);
      fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
      const { configHash } = await client.tasks.retrieve({ key: draft.key });
      expect(configHash).toBe(draft.configHash);
      await deploy(container, draft.key);
      expect(begin.mock.calls.filter(([key]) => key === elsewhere.key)).toEqual([]);
    });

    it("should not count the picks of a shape that a new sample lacks", async () => {
      const { dev } = await renderRead();
      const pump = {
        sources: ["pump"],
        fields: [createInferredField("/pressure", "integer", "number")],
        count: 2,
      };
      const dialog = await openAddData(dev, { data: sampleOf(pump) });
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      await dialog.findByText("1 field selected");
      const scan = await client.tasks.retrieve({
        type: Kafka.Cluster.SCAN_TYPE,
        rack: dev.rack,
        one: true,
      });
      const grown = {
        ...pump,
        fields: [...pump.fields, createInferredField("/flow", "float", "number")],
      };
      const again = await answerCommandsUntil(client, [scan], "sample", {
        browse: { data: browseOf(listTopic(TOPIC)) },
        sample: { data: sampleOf(grown) },
      });
      fireEvent.click(dialog.getByRole("button", { name: "Listen again" }));
      await again.answered;
      await dialog.findByRole("checkbox", { name: "Record /flow" });
      expect(dialog.queryByText("1 field selected")).toBeNull();
    });

    it("should say why a sample read no records", async () => {
      const { dev } = await renderRead();
      const data = {
        topics: [
          {
            topic: TOPIC,
            records: [],
            shapes: [],
            error: "The topic does not exist.",
            missing: true,
          },
        ],
        truncated: false,
      };
      const dialog = await openAddData(dev, { data });
      await dialog.findByText("Read no records");
      dialog.getByText("The topic does not exist.");
      expect(dialog.queryByText(/Could not read every record/)).toBeNull();
    });

    it("should warn when a sample could not read every record", async () => {
      const { dev } = await renderRead();
      const error = "partition 2: OFFSET_OUT_OF_RANGE";
      const data = {
        topics: [
          { topic: TOPIC, records: [], shapes: [OVEN_SHAPE], error, missing: false },
        ],
        truncated: false,
      };
      const dialog = await openAddData(dev, { data });
      await dialog.findByText(`Could not read every record. ${error}`);
      dialog.getByRole("checkbox", { name: "Record /temperature" });
    });

    it("should show why the sample failed", async () => {
      const { dev } = await renderRead();
      const dialog = await openAddData(dev, {
        variant: "error",
        message: "Failed to reach the cluster",
      });
      await dialog.findByText("Failed to read records");
      dialog.getByText(/Failed to reach the cluster/);
    });

    it("should lock a shape whose keys the task reads, marked as in the task", async () => {
      const { dev } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const oven = {
        ...OVEN_SHAPE,
        sources: ["oven-1"],
        fields: OVEN_SHAPE.fields.slice(0, 2),
      };
      const dialog = await openAddData(dev, { data: sampleOf(oven) });
      await dialog.findByText("oven-1 · 2 records");
      const field = dialog.getByRole("checkbox", { name: "Record /temperature" });
      expect(field).toHaveProperty("disabled", true);
      expect(field).toHaveProperty("checked", true);
      expect(dialog.getAllByText("In task")).toHaveLength(2);
    });

    it("should keep the fields that the task does not read of a key pickable", async () => {
      const { dev } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const oven = { ...PRESSURE_SHAPE, sources: ["oven-1"] };
      const dialog = await openAddData(dev, { data: sampleOf(oven) });
      await dialog.findByText("oven-1 · 2 records");
      const pick = dialog.getByRole("checkbox", { name: "Pick oven" });
      expect(pick).toHaveProperty("disabled", false);
      const temperature = dialog.getByRole("checkbox", { name: "Record /temperature" });
      expect(temperature).toHaveProperty("disabled", true);
      const pressure = dialog.getByRole("checkbox", { name: "Record /pressure" });
      expect(pressure).toHaveProperty("disabled", false);
      expect(pressure).toHaveProperty("checked", false);
      const state = dialog.getByRole("checkbox", { name: "Record /state" });
      expect(state).toHaveProperty("disabled", false);
    });

    it("should carry the fields that Any key reads into the new record of a key", async () => {
      const { draft, dev } = await renderRead({
        fields: [createField("temperature", "float")],
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, { data: sampleOf(PRESSURE_SHAPE) });
      const temperature = await dialog.findByRole("checkbox", {
        name: "Record /temperature",
      });
      expect(temperature).toHaveProperty("disabled", true);
      expect(temperature).toHaveProperty("checked", true);
      dialog.getByText("Any key");
      fireEvent.click(dialog.getByRole("checkbox", { name: "Record /pressure" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(3);
        return next;
      });
      expect(records.map(({ recordKey }) => recordKey)).toEqual([
        "",
        "oven-1",
        "oven-2",
      ]);
      const { messages } = await client.icds.retrieve(records[1].icd);
      const read = records[1].messages[0];
      expect(read.message).toBe(records[0].messages[0].message);
      const message = messages.find(({ key }) => key === read.message);
      const fields = message?.payload.format === "json" ? message.payload.fields : [];
      expect(fields.map(({ pointer }) => pointer)).toEqual([
        "/temperature",
        "/time",
        "/pressure",
      ]);
      expect(read.bindings).toHaveLength(3);
    });

    it("should keep a field that Any key reads pickable for a key with its own record", async () => {
      const oven = await createRecord({
        fields: [createField("pressure", "float")],
        recordKey: "oven-1",
      });
      const { dev } = await renderRead({
        fields: [createField("temperature", "float")],
        records: [oven],
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, { data: sampleOf(PRESSURE_SHAPE) });
      const temperature = await dialog.findByRole("checkbox", {
        name: "Record /temperature",
      });
      expect(temperature).toHaveProperty("disabled", false);
      expect(dialog.queryByText("Any key")).toBeNull();
    });

    it("should let a number join a string that Any key reads in the new record of a key", async () => {
      const { draft, dev } = await renderRead({
        fields: [createField("state", "string")],
      });
      await screen.findByRole("treeitem", { name: /^state/ });
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_SHAPE) });
      const state = await dialog.findByRole("checkbox", { name: "Record /state" });
      expect(state).toHaveProperty("disabled", true);
      expect(state).toHaveProperty("checked", true);
      const temperature = dialog.getByRole("checkbox", { name: "Record /temperature" });
      expect(temperature).toHaveProperty("disabled", false);
      fireEvent.click(temperature);
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(3);
        return next;
      });
      const { messages } = await client.icds.retrieve(records[1].icd);
      const message = messages.find(
        ({ key }) => key === records[1].messages[0].message,
      );
      const fields = message?.payload.format === "json" ? message.payload.fields : [];
      expect(fields.map(({ pointer }) => pointer)).toEqual([
        "/state",
        "/time",
        "/temperature",
      ]);
    });

    it("should lock a shape with a key whose record reads no JSON message", async () => {
      const format = await client.icds.create({
        name: uniqueName("format"),
        messages: [],
      });
      const { dev } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "oven-2",
        records: [kafka.readRecordZ.parse({ icd: format.key, recordKey: "oven-1" })],
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, { data: sampleOf(PRESSURE_SHAPE) });
      await dialog.findByText("oven-1, oven-2 · 2 records");
      const pick = dialog.getByRole("checkbox", { name: "Pick oven" });
      expect(pick).toHaveProperty("disabled", true);
      const pressure = dialog.getByRole("checkbox", { name: "Record /pressure" });
      expect(pressure).toHaveProperty("disabled", true);
      expect(dialog.getAllByText("No JSON message")).toHaveLength(3);
    });

    it("should lock a shape that meets the present rules of two messages of its key", async () => {
      const rec = await createRecord({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
        match: { type: "present", pointer: "/temperature" },
      });
      await addMessage(rec, "pressure", [createField("pressure", "float")], {
        type: "present",
        pointer: "/pressure",
      });
      const { dev } = await renderRead({ records: [rec] });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, {
        data: sampleOf({ ...PRESSURE_SHAPE, sources: ["oven-1"] }),
      });
      await dialog.findByText(
        "Matches messages oven-1 and pressure. The Core refuses these documents. Change a match rule in the ICD editor.",
      );
      expect(dialog.getAllByText("Matches 2 messages")).toHaveLength(4);
      const pressure = dialog.getByRole("checkbox", { name: "Record /pressure" });
      expect(pressure).toHaveProperty("disabled", true);
      expect(pressure).toHaveProperty("checked", false);
    });

    it("should route a shape past a disabled record that reads the message of its key too", async () => {
      const rec = await createRecord({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
        match: { type: "present", pointer: "/pressure" },
      });
      const disabled = kafka.readRecordZ.parse({
        ...rec,
        key: undefined,
        disabled: true,
      });
      const { dev } = await renderRead({ records: [rec, disabled] });
      await screen.findAllByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, {
        data: sampleOf({ ...PRESSURE_SHAPE, sources: ["oven-1"] }),
      });
      const pressure = await dialog.findByRole("checkbox", {
        name: "Record /pressure",
      });
      expect(pressure).toHaveProperty("disabled", false);
      expect(dialog.queryByText("Matches 2 messages")).toBeNull();
    });

    it("should add a field to only the enabled record of a key, past a disabled record with no one message for the shape", async () => {
      const temperature = createField("temperature", "float");
      const rec = await createRecord({
        fields: [temperature],
        recordKey: "oven-1",
        match: { type: "present", pointer: "/pressure" },
      });
      const disabled = kafka.readRecordZ.parse({
        ...rec,
        key: undefined,
        disabled: true,
        messages: [...rec.messages],
      });
      await addMessage(disabled, "alarm", [], {
        type: "present",
        pointer: "/temperature",
      });
      const { draft, dev } = await renderRead({ records: [rec, disabled] });
      await screen.findAllByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, {
        data: sampleOf({ ...PRESSURE_SHAPE, sources: ["oven-1"] }),
      });
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record /pressure" }),
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const fields = await waitFor(async () => {
        const next = jsonFieldsOf(await client.icds.retrieve(rec.icd));
        expect(next.map(({ pointer }) => pointer)).toEqual([
          "/temperature",
          "/pressure",
        ]);
        return next;
      });
      await waitFor(async () => {
        const [enabled, skipped] = await retrieveRecords(draft.key);
        expect(enabled.messages[0].bindings.map(({ field }) => field)).toEqual(
          fields.map(({ key }) => key),
        );
        expect(skipped.messages[0].bindings.map(({ field }) => field)).toEqual([
          temperature.key,
        ]);
      });
    });

    it("should lock a shape whose fields tie two value rules of its key, and pick none of it", async () => {
      const rec = await createRecord({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
        match: KIND_MATCH,
      });
      await addMessage(rec, "alarm", [createField("pressure", "float")], {
        ...KIND_MATCH,
        value: "alarm",
      });
      const { dev } = await renderRead({ records: [rec] });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const oven = {
        ...PRESSURE_SHAPE,
        sources: ["oven-1"],
        fields: [
          ...PRESSURE_SHAPE.fields,
          createInferredField("/kind", "string", "string"),
        ],
      };
      const dialog = await openAddData(dev, { data: sampleOf(oven) });
      await dialog.findByText(
        "Split by the value at /kind. Add fields in the ICD editor.",
      );
      expect(dialog.getAllByText("Split by value")).toHaveLength(5);
      const pressure = dialog.getByRole("checkbox", { name: "Record /pressure" });
      expect(pressure).toHaveProperty("disabled", true);
      expect(pressure).toHaveProperty("checked", false);
      const pick = dialog.getByRole("checkbox", { name: "Pick oven" });
      expect(pick).toHaveProperty("disabled", true);
      const selectAll = dialog.getByRole("button", { name: "Select all" });
      expect(selectAll.getAttribute("aria-disabled")).toBe("true");
    });

    it("should add a field to the message that the records of the keys read", async () => {
      const temperature = createField("temperature", "float");
      const message: icd.Message = {
        key: uuid.create(),
        name: "oven",
        payload: { format: "json", fields: [temperature] },
      };
      const format = await client.icds.create({
        name: uniqueName("format"),
        messages: [message],
      });
      const records = ["oven-1", "oven-2"].map((recordKey) =>
        kafka.readRecordZ.parse({
          icd: format.key,
          recordKey,
          messages: [{ message: message.key, bindings: [{ field: temperature.key }] }],
        }),
      );
      const { draft, dev } = await renderRead({ records });
      await screen.findAllByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, { data: sampleOf(PRESSURE_SHAPE) });
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record /pressure" }),
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const fields = await waitFor(async () => {
        const saved = await client.icds.retrieve(format.key);
        expect(saved.messages).toHaveLength(1);
        const next = jsonFieldsOf(saved);
        expect(next.map(({ pointer }) => pointer)).toEqual([
          "/temperature",
          "/pressure",
        ]);
        return next;
      });
      await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next.map(({ recordKey }) => recordKey)).toEqual(["oven-1", "oven-2"]);
        for (const { messages } of next)
          expect(messages[0].bindings.map(({ field }) => field)).toEqual(
            fields.map(({ key }) => key),
          );
      });
    });

    it("should mark only the fields that the topic of the dialog reads as in the task", async () => {
      const { dev } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
        topics: [await createTopic("plant", [createField("pressure", "float")])],
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /^pressure/ }));
      const oven = { ...OVEN_SHAPE, sources: ["oven-1"], count: 1 };
      const dialog = await openAddData(
        dev,
        { data: sampleOfTopic("plant", oven) },
        "plant",
      );
      const temperature = await dialog.findByRole("checkbox", {
        name: "Record /temperature",
      });
      expect(temperature).toHaveProperty("disabled", false);
      expect(temperature).toHaveProperty("checked", false);
    });

    it("should add a field to the records of only the topic that the dialog reads", async () => {
      const temperature = createField("temperature", "float");
      const message: icd.Message = {
        key: uuid.create(),
        name: "oven",
        payload: { format: "json", fields: [temperature] },
      };
      const format = await client.icds.create({
        name: uniqueName("format"),
        messages: [message],
      });
      const createOven = () =>
        kafka.readRecordZ.parse({
          icd: format.key,
          recordKey: "oven-1",
          messages: [{ message: message.key, bindings: [{ field: temperature.key }] }],
        });
      const { draft, dev } = await renderRead({
        records: [createOven()],
        topics: [kafka.readTopicZ.parse({ name: "plant", records: [createOven()] })],
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /Topic.*oven/ }));
      const oven = { ...PRESSURE_SHAPE, sources: ["oven-1"], count: 1 };
      const dialog = await openAddData(dev, { data: sampleOf(oven) });
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record /pressure" }),
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const fields = await waitFor(async () => {
        const next = jsonFieldsOf(await client.icds.retrieve(format.key));
        expect(next.map(({ pointer }) => pointer)).toEqual([
          "/temperature",
          "/pressure",
        ]);
        return next;
      });
      await waitFor(async () => {
        const bindings = (await retrieveTopics(draft.key)).map(({ records }) =>
          records[0].messages[0].bindings.map(({ field }) => field),
        );
        expect(bindings).toEqual([fields.map(({ key }) => key), [temperature.key]]);
      });
    });

    it("should add a field once to a message that two picked topics read", async () => {
      const temperature = createField("temperature", "float");
      const message: icd.Message = {
        key: uuid.create(),
        name: "oven",
        payload: { format: "json", fields: [temperature] },
      };
      const format = await client.icds.create({
        name: uniqueName("format"),
        messages: [message],
      });
      const createOven = () =>
        kafka.readRecordZ.parse({
          icd: format.key,
          recordKey: "oven-1",
          messages: [{ message: message.key, bindings: [{ field: temperature.key }] }],
        });
      const { draft, dev } = await renderRead({
        records: [createOven()],
        topics: [kafka.readTopicZ.parse({ name: "plant", records: [createOven()] })],
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /Topic.*oven/ }));
      const shape = {
        sources: ["oven-1"],
        fields: [
          ...OVEN_SHAPE.fields.slice(0, 2),
          createInferredField("/pressure", "float", "number"),
        ],
        index: "/time",
        count: 1,
      };
      const scan = await createScanTask(client, dev);
      const first = await answerCommandsUntil(client, [scan], "sample", {
        browse: { data: browseOf(listTopic(TOPIC), listTopic("plant")) },
        sample: { data: sampleOfTopic(TOPIC, shape) },
      });
      const dialog = await clickAddData();
      expect((await first.answered)[1].args.topics).toEqual([TOPIC]);
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      const second = await answerCommandsUntil(client, [scan], "sample", {
        sample: { data: sampleOfTopic("plant", shape) },
      });
      fireEvent.click(dialog.getByRole("checkbox", { name: "Pick plant" }));
      expect((await second.answered)[0].args.topics).toEqual(["plant"]);
      await dialog.findByText("2 fields selected");
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
      const fields = await waitFor(async () => {
        const next = jsonFieldsOf(await client.icds.retrieve(format.key));
        expect(next.map(({ pointer }) => pointer)).toEqual([
          "/temperature",
          "/pressure",
        ]);
        return next;
      });
      const keys = fields.map(({ key }) => key);
      await waitFor(async () => {
        const bindings = (await retrieveTopics(draft.key)).map(({ records }) =>
          records[0].messages[0].bindings.map(({ field }) => field),
        );
        expect(bindings).toEqual([keys, keys]);
      });
    });

    it("should add nothing for a picked record that loses its message before the add", async () => {
      const createMessage = (name: string) => {
        const field = createField("temperature", "float");
        const message: icd.Message = {
          key: uuid.create(),
          name,
          payload: { format: "json", fields: [field] },
        };
        return { field, message };
      };
      const kiln = createMessage("kiln");
      const oven = createMessage("oven");
      const format = await client.icds.create({
        name: uniqueName("format"),
        messages: [kiln.message, oven.message],
      });
      const createRecordOf = (recordKey: string, { field, message }: typeof oven) =>
        kafka.readRecordZ.parse({
          icd: format.key,
          recordKey,
          messages: [{ message: message.key, bindings: [{ field: field.key }] }],
        });
      const ovenRecord = createRecordOf("oven-1", oven);
      const { dev, statuses } = await renderRead({
        records: [ovenRecord],
        topics: [
          kafka.readTopicZ.parse({
            name: "alpha",
            records: [createRecordOf("kiln-1", kiln)],
          }),
        ],
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*oven-1/ }));
      const shapeOf = (source: string) => ({
        sources: [source],
        fields: [
          ...OVEN_SHAPE.fields.slice(0, 2),
          createInferredField("/pressure", "float", "number"),
        ],
        index: "/time",
        count: 1,
      });
      const scan = await createScanTask(client, dev);
      const first = await answerCommandsUntil(client, [scan], "sample", {
        browse: { data: browseOf(listTopic("alpha"), listTopic(TOPIC)) },
        sample: { data: sampleOfTopic(TOPIC, shapeOf("oven-1")) },
      });
      const dialog = await clickAddData();
      expect((await first.answered)[1].args.topics).toEqual([TOPIC]);
      fireEvent.click(await dialog.findByRole("button", { name: "Select all" }));
      const second = await answerCommandsUntil(client, [scan], "sample", {
        sample: { data: sampleOfTopic("alpha", shapeOf("kiln-1")) },
      });
      fireEvent.click(dialog.getByRole("checkbox", { name: "Pick alpha" }));
      await second.answered;
      await dialog.findByRole("button", { name: "Add 2 fields" });
      await removeMessage(ovenRecord);
      await screen.findByText("Message not found");
      fireEvent.click(await dialog.findByRole("button", { name: "Add 1 field" }));
      await waitFor(async () => {
        const { messages } = await client.icds.retrieve(format.key);
        expect(messages.map(({ name }) => name)).toEqual(["kiln"]);
        expect(ICD.jsonFields(messages[0]).map(({ pointer }) => pointer)).toEqual([
          "/temperature",
          "/pressure",
        ]);
      });
      expect(statuses).not.toContainEqual(
        expect.objectContaining({ message: "Failed to add data" }),
      );
    });

    it("should add a field to a read key's message and a record for a free key", async () => {
      const { draft, dev } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, { data: sampleOf(PRESSURE_SHAPE) });
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record /pressure" }),
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next.map(({ recordKey }) => recordKey)).toEqual(["oven-1", "oven-2"]);
        expect(next[0].messages[0].bindings).toHaveLength(2);
        return next;
      });
      const { messages } = await client.icds.retrieve(records[0].icd);
      const pointers = messages.map(({ payload }) =>
        payload.format === "json" ? payload.fields.map(({ pointer }) => pointer) : [],
      );
      expect(pointers).toEqual([["/temperature", "/pressure", "/time"]]);
      expect(records[1].messages[0].message).toBe(messages[0].key);
    });

    it("should read a field that the message holds but the record does not read", async () => {
      const temperature = createField("temperature", "float");
      const pressure = createField("pressure", "float");
      const { draft, dev } = await renderRead({
        fields: [temperature, pressure],
        recordKey: "oven-1",
        bound: { [temperature.key]: 0 },
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const oven = { ...PRESSURE_SHAPE, sources: ["oven-1"] };
      const dialog = await openAddData(dev, { data: sampleOf(oven) });
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record /pressure" }),
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      await waitFor(async () =>
        expect((await retrieveBindings(draft.key)).map(({ field }) => field)).toEqual([
          temperature.key,
          pressure.key,
        ]),
      );
      const [record] = await retrieveRecords(draft.key);
      expect(jsonFieldsOf(await client.icds.retrieve(record.icd))).toEqual([
        temperature,
        pressure,
      ]);
    });

    it("should add records for only the keys of a shape that the task does not read", async () => {
      const { draft, dev } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "oven-1",
      });
      await screen.findByRole("treeitem", { name: /^temperature/ });
      const dialog = await openAddData(dev, { data: sampleOf(OVEN_SHAPE) });
      fireEvent.click(
        await dialog.findByRole("checkbox", { name: "Record /temperature" }),
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const records = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(2);
        return next;
      });
      expect(records.map(({ recordKey }) => recordKey)).toEqual(["oven-1", "oven-2"]);
      const { messages } = await client.icds.retrieve(records[1].icd);
      expect(messages.map(({ name }) => name)).toEqual(["oven-1"]);
    });

    it("should say that some records are unread when a sample has shapes and an error", async () => {
      const { dev } = await renderRead();
      const topic = {
        topic: TOPIC,
        records: [createSampledRecord(1, { temperature: 61.5 })],
        shapes: [OVEN_SHAPE],
        error: "A record is not JSON.",
        missing: false,
      };
      const dialog = await openAddData(dev, {
        data: { topics: [topic], truncated: false },
      });
      await dialog.findByText("Could not read every record. A record is not JSON.");
      dialog.getByRole("checkbox", { name: "Record /temperature" });
    });

    it("should read keyless records into a message named after the topic", async () => {
      const { draft, dev } = await renderRead();
      const keyless = { ...OVEN_SHAPE, sources: [""] };
      const dialog = await openAddData(dev, { data: sampleOf(keyless) });
      await dialog.findByText("Any key · 2 records");
      fireEvent.click(dialog.getByRole("checkbox", { name: "Record /temperature" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
      const [rec] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(1);
        return next;
      });
      expect(rec.recordKey).toBe("");
      const { messages } = await client.icds.retrieve(rec.icd);
      expect(messages.map(({ name }) => name)).toEqual(["oven"]);
    });
  });

  describe("fields", () => {
    it("should add a field to the message of a record, read it, and select it", async () => {
      const temperature = createField("temperature", "float");
      const { draft } = await renderRead({ fields: [temperature] });
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
      fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
      await screen.findByDisplayValue("Field 2");
      const { icd: icdKey, messages } = (await retrieveRecords(draft.key))[0];
      await waitFor(async () =>
        expect(jsonFieldsOf(await client.icds.retrieve(icdKey))).toMatchObject([
          { key: temperature.key },
          { name: "Field 2", pointer: "/field_2" },
        ]),
      );
      const [, added] = jsonFieldsOf(await client.icds.retrieve(icdKey));
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toEqual([
          messages[0].bindings[0],
          { field: added.key, channel: 0 },
        ]),
      );
    });

    it("should drop the read of a field whose ICD edit fails", async () => {
      const added = await addFieldAsICDReader();
      await waitFor(() =>
        expect(added.statuses).toContainEqual(
          expect.objectContaining({ message: "Failed to save change" }),
        ),
      );
      await expectFieldUndone(added);
    });

    it("should drop the read of a field whose slow ICD edit fails after the read saves", async () => {
      const temperature = createField("temperature", "float");
      const reader = await createICDReaderClient(client);
      const held = Promise.withResolvers<void>();
      const begin = reader.icds.beginTransaction.bind(reader.icds);
      vi.spyOn(reader.icds, "beginTransaction").mockImplementation((key) => {
        const tx = begin(key);
        return {
          add: (actions) => tx.add(actions),
          abort: () => tx.abort(),
          commit: async () => {
            await held.promise;
            return await tx.commit();
          },
          settled: async () => await tx.settled(),
        };
      });
      const { draft, statuses } = await renderRead({
        fields: [temperature],
        as: reader,
      });
      const [{ icd: icdKey, messages }] = await retrieveRecords(draft.key);
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
      const add = await screen.findByRole("button", { name: "Add field" });
      // The ICD edit fails only after the read's edit leaves the window that holds it.
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      onTestFinished(() => {
        vi.useRealTimers();
      });
      fireEvent.click(add);
      await vi.runOnlyPendingTimersAsync();
      vi.useRealTimers();
      held.resolve();
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({ message: "Failed to save change" }),
        ),
      );
      await expectFieldUndone({
        draft,
        statuses,
        temperature,
        icdKey,
        bindings: messages[0].bindings,
      });
    });

    it("should delete a field from the ICD through the context menu", async () => {
      const temperature = createField("temperature", "float");
      const pressure = createField("pressure", "float");
      const { draft } = await renderRead({ fields: [temperature, pressure] });
      fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /^pressure/ }));
      fireEvent.click(await screen.findByRole("menuitem", { name: "Delete from ICD" }));
      fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
      const { icd: icdKey } = (await retrieveRecords(draft.key))[0];
      await waitFor(async () =>
        expect(
          jsonFieldsOf(await client.icds.retrieve(icdKey)).map(({ key }) => key),
        ).toEqual([temperature.key]),
      );
    });

    it("should stop and start reading a field", async () => {
      const temperature = createField("temperature", "float");
      const { draft } = await renderRead({
        fields: [temperature, createField("pressure", "float")],
        bound: { [temperature.key]: 0 },
      });
      const box = await screen.findByRole("checkbox", { name: "Read temperature" });
      fireEvent.click(box);
      await waitFor(async () => expect(await retrieveBindings(draft.key)).toEqual([]));
      fireEvent.click(box);
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toEqual([
          { field: temperature.key, channel: 0 },
        ]),
      );
    });

    it("should name the channel of a new field after the cluster, topic, record key, and field", async () => {
      const { dev } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "pump",
      });
      await selectField("temperature");
      const name = await screen.findByDisplayValue(`${dev.name}_oven_pump_temperature`);
      expect((name as HTMLInputElement).disabled).toBe(true);
      const item = screen.getByRole("treeitem", { name: /^temperature/ });
      expect(within(item).getByRole("img", { name: "New channel" })).toBeTruthy();
    });

    it("should offer only the data types that the kind of a field converts to", async () => {
      const count = createField("count", "integer");
      const { draft } = await renderRead({ fields: [count] });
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
    });

    it("should keep a channel that the kind of its field no longer converts to, and replace it on deploy", async () => {
      const ch = await client.channels.create({
        name: uniqueName("count"),
        dataType: DataType.INT64,
        virtual: true,
      });
      const count = createField("count", "integer");
      const rec = await createRecord({
        fields: [count],
        bound: { [count.key]: ch.key },
      });
      const { container, dev, draft } = await renderRead({
        records: [rec],
        beforeRender: () =>
          retype(
            client,
            { icd: rec.icd, message: rec.messages[0].message },
            count,
            "float",
          ),
      });
      await selectField("count");
      await screen.findByDisplayValue(ch.name);
      expect(await retrieveBindings(draft.key)).toEqual([
        { field: count.key, channel: ch.key },
      ]);
      await deploy(container, draft.key);
      const replaced = await client.channels.retrieve(
        (await retrieveStored(dev.key, rec)).channels["/count"],
      );
      expect(replaced.key).not.toBe(ch.key);
      expect(replaced.dataType.toString()).toBe("float64");
    });
  });

  describe("timestamp", () => {
    it("should read the time from the first timestamp field on payload timing", async () => {
      const time = createTimeField();
      const temperature = createField("temperature", "float");
      const { dev, draft } = await renderRead({
        fields: [temperature, time],
        bound: { [temperature.key]: 0 },
      });
      fireEvent.click(await screen.findByRole("button", { name: "Payload value" }));
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].messages[0]).toEqual({
          message: expect.any(String),
          time: time.key,
          bindings: [
            { field: temperature.key, channel: 0 },
            { field: time.key, channel: 0 },
          ],
        }),
      );
      await screen.findByDisplayValue(`${dev.name}_oven_time`);
      expect(screen.queryByRole("treeitem", { name: /^time/ })).toBeNull();
      fireEvent.click(screen.getByRole("button", { name: "Kafka timestamp" }));
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].messages[0]).toEqual({
          message: expect.any(String),
          bindings: [{ field: temperature.key, channel: 0 }],
        }),
      );
    });

    it.each([
      ["", false],
      [" of a record that is off", true],
    ])(
      "should keep the index channel when the time moves to another field%s",
      async (_, disabled) => {
        const timeCh = await createTimeChannel();
        const time = createTimeField();
        const sent = { ...createTimeField(), name: "sent", pointer: "/sent" };
        const rec = await createRecord({
          fields: [time, sent],
          time: time.key,
          bound: { [time.key]: timeCh.key },
        });
        const { draft } = await renderRead({ records: [{ ...rec, disabled }] });
        fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
        await screen.findByDisplayValue(timeCh.name);
        fireEvent.click(await findDialogTriggerByText("time"));
        const dialogs = await screen.findAllByRole("dialog");
        fireEvent.click(within(dialogs[dialogs.length - 1]).getByText("sent"));
        await waitFor(async () =>
          expect((await retrieveRecords(draft.key))[0].messages[0]).toEqual({
            message: expect.any(String),
            time: sent.key,
            bindings: [{ field: sent.key, channel: timeCh.key }],
          }),
        );
      },
    );
    /**
     * Moves the time of the first record from its time field to sent, a timestamp field
     * that writes no channel, and returns the stored read.
     */
    const moveTime = async (disabled: boolean) => {
      const index = await createTimeChannel();
      const stamp = await client.channels.create({
        name: uniqueName("stamp"),
        dataType: DataType.TIMESTAMP,
        index: index.key,
      });
      const time = createTimeField();
      const sent = { ...createTimeField(), name: "sent", pointer: "/sent" };
      const rec = await createRecord({
        fields: [time, sent],
        time: time.key,
        bound: { [time.key]: stamp.key },
      });
      const { draft } = await renderRead({ records: [{ ...rec, disabled }] });
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
      await screen.findByDisplayValue(stamp.name);
      fireEvent.click(await findDialogTriggerByText("time"));
      const dialogs = await screen.findAllByRole("dialog");
      fireEvent.click(within(dialogs[dialogs.length - 1]).getByText("sent"));
      return { draft, stamp, time, sent };
    };

    it("should keep the data channel on the old time field when the time moves to another field", async () => {
      const { draft, stamp, time, sent } = await moveTime(false);
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].messages[0]).toEqual({
          message: expect.any(String),
          time: sent.key,
          bindings: [
            { field: time.key, channel: stamp.key },
            { field: sent.key, channel: 0 },
          ],
        }),
      );
    });

    it("should keep the data channel on the old time field of a record that is off", async () => {
      const { draft, stamp, time, sent } = await moveTime(true);
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].messages[0]).toEqual({
          message: expect.any(String),
          time: sent.key,
          bindings: [
            { field: time.key, channel: stamp.key },
            { field: sent.key, channel: 0 },
          ],
        }),
      );
    });

    it("should not give the index to the old time field when it reads again", async () => {
      const sent = { ...createTimeField(), name: "sent_at", pointer: "/sent_at" };
      const logged = { ...createTimeField(), name: "logged_at", pointer: "/logged_at" };
      const { container, dev, draft } = await renderRead({
        fields: [createField("temperature", "float"), sent, logged],
      });
      const retrieveChannel = async (field: string) => {
        const bindings = await retrieveBindings(draft.key);
        const key = bindings.find((b) => b.field === field)?.channel ?? 0;
        return await client.channels.retrieve(key);
      };
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
      fireEvent.click(await screen.findByRole("button", { name: "Payload value" }));
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].messages[0].time).toBe(sent.key),
      );
      await deploy(container, draft.key);
      const index = await retrieveChannel(sent.key);
      expect(index.isIndex).toBe(true);
      fireEvent.click(await findDialogTriggerByText("sent_at"));
      const dialogs = await screen.findAllByRole("dialog");
      fireEvent.click(within(dialogs[dialogs.length - 1]).getByText("logged_at"));
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].messages[0].time).toBe(logged.key),
      );
      await deploy(container, draft.key);
      // The device still stores the index for /sent_at.
      fireEvent.click(await screen.findByRole("checkbox", { name: "Read sent_at" }));
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toContainEqual(
          expect.objectContaining({ field: sent.key }),
        ),
      );
      await deploy(container, draft.key);
      expect((await retrieveChannel(sent.key)).isIndex).toBe(false);
      const [rec] = await retrieveRecords(draft.key);
      expect((await retrieveStored(dev.key, rec)).index).toBe(index.key);
      expect((await retrieveChannel(logged.key)).index).toBe(index.key);
      fireEvent.click(await screen.findByRole("button", { name: "Kafka timestamp" }));
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].messages[0].time).toBeUndefined(),
      );
      await deploy(container, draft.key);
      expect((await retrieveChannel(sent.key)).isIndex).toBe(false);
    });
  });

  describe("messages", () => {
    it("should list each message of a record that reads several, with its fields", async () => {
      const rec = await createRecord({ fields: [createField("temperature", "float")] });
      await addMessage(rec, "status", [createField("mode", "string")], KIND_MATCH);
      await renderRead({ records: [rec] });
      await screen.findByRole("treeitem", { name: "Any key" });
      expect(screen.getByRole("treeitem", { name: "status" })).toBeTruthy();
      expect(screen.getByRole("checkbox", { name: "Read temperature" })).toBeTruthy();
      expect(screen.getByRole("checkbox", { name: "Read mode" })).toBeTruthy();
    });

    it("should add a message that matches at the pointer of the others", async () => {
      const rec = await createRecord({ fields: [createField("temperature", "float")] });
      await addMessage(rec, "status", [createField("mode", "string")], KIND_MATCH);
      const { draft } = await renderRead({ records: [rec] });
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
      fireEvent.click(await screen.findByRole("button", { name: "Add message" }));
      await screen.findByDisplayValue("oven 3");
      expect(screen.getByDisplayValue("/kind")).toBeTruthy();
      await waitFor(async () => {
        const { messages } = await client.icds.retrieve({ key: rec.icd });
        expect(messages).toHaveLength(3);
        expect(messages[2]).toMatchObject({
          name: "oven 3",
          payload: { format: "json", match: { ...KIND_MATCH, value: "" }, fields: [] },
        });
        const reads = (await retrieveRecords(draft.key))[0].messages;
        expect(reads.map(({ message }) => message)).toEqual([
          rec.messages[0].message,
          rec.messages[1].message,
          messages[2].key,
        ]);
      });
    });

    it("should add a message from the context menu of a record", async () => {
      const rec = await createRecord({ fields: [createField("temperature", "float")] });
      const { draft } = await renderRead({ records: [rec] });
      fireEvent.contextMenu(
        await screen.findByRole("treeitem", { name: /JSON.*Any key/ }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: "Add message" }));
      await screen.findByRole("treeitem", { name: /^oven 2/ });
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].messages).toHaveLength(2),
      );
    });

    it("should name a message of a topic with no name after its record", async () => {
      await renderRead({
        topics: [await createTopic("", [createField("pressure", "float")])],
      });
      fireEvent.contextMenu(
        await screen.findByRole("treeitem", { name: /JSON.*Any key/ }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: "Add message" }));
      await screen.findByRole("treeitem", { name: /^Any key 2/ });
    });

    it("should name the match of a message that takes every value Any value", async () => {
      const rec = await createRecord({ fields: [createField("temperature", "float")] });
      await addMessage(rec, "status", [createField("mode", "string")]);
      await renderRead({ records: [rec] });
      fireEvent.click(await screen.findByRole("treeitem", { name: "status" }));
      expect(await screen.findByText("Any value")).toBeTruthy();
      expect(screen.queryByText("Any document")).toBeNull();
    });

    it("should stop reading a message of a record, keeping it in the ICD", async () => {
      const rec = await createRecord({ fields: [createField("temperature", "float")] });
      const status = await addMessage(
        rec,
        "status",
        [createField("mode", "string")],
        KIND_MATCH,
      );
      const { draft } = await renderRead({ records: [rec] });
      fireEvent.contextMenu(await screen.findByRole("treeitem", { name: "status" }));
      fireEvent.click(await screen.findByText("Remove"));
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0].messages).toEqual([
          rec.messages[0],
        ]),
      );
      const { messages } = await client.icds.retrieve({ key: rec.icd });
      expect(messages.map(({ key }) => key)).toContain(status.key);
    });

    it("should read a new message in the ICD of the record", async () => {
      const { draft } = await renderRead({
        fields: [createField("temperature", "float")],
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
      await pickNewMessage("Any key", "New JSON message");
      await waitFor(async () => {
        const [rec] = await retrieveRecords(draft.key);
        const { messages } = await client.icds.retrieve({ key: rec.icd });
        expect(messages).toHaveLength(2);
        expect(messages[1].payload).toEqual({ format: "json", fields: [] });
        expect(rec.messages).toMatchObject([
          { message: messages[1].key, bindings: [] },
        ]);
      });
    });

    it("should offer no new message to a user who cannot update the ICD", async () => {
      const reader = await createICDReaderClient(client);
      const { draft } = await renderRead({
        fields: [createField("temperature", "float")],
        as: reader,
      });
      const [rec] = await retrieveRecords(draft.key);
      const { name } = await client.icds.retrieve({ key: rec.icd });
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
      const dialog = await searchMessageFormats("Any key", name);
      await dialog.findByRole("option", { name: new RegExp(name) });
      expect(dialog.queryByRole("option", { name: "New JSON message" })).toBeNull();
    });

    it("should read a message of another ICD with each of its fields", async () => {
      const pressure = createField("pressure", "float");
      const mode = createField("mode", "string");
      const message: icd.Message = {
        key: uuid.create(),
        name: uniqueName("status"),
        payload: { format: "json", fields: [pressure, mode] },
      };
      const shared = await client.icds.create({
        name: uniqueName("pump"),
        messages: [message],
      });
      const { draft } = await renderRead({
        fields: [createField("temperature", "float")],
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
      await pickMessageFormat("Any key", message.name, shared.name);
      await waitFor(async () =>
        expect((await retrieveRecords(draft.key))[0]).toMatchObject({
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
    });

    it("should delete a message with no fields that the task made when its record stops reading it", async () => {
      const message: icd.Message = {
        key: uuid.create(),
        name: uniqueName("status"),
        payload: { format: "json", fields: [createField("pressure", "float")] },
      };
      const shared = await client.icds.create({
        name: uniqueName("pump"),
        messages: [message],
      });
      const { draft, dev } = await renderRead({ empty: true });
      await screen.findByText("No topics");
      const scan = await createScanTask(client, dev);
      const { answered } = await answerCommandsUntil(client, [scan], "browse", {
        browse: { data: browseOf(listTopic("plant", { records: 0 })) },
      });
      const dialog = await clickAddData();
      await answered;
      await dialog.findByText(/The topic holds no records/);
      fireEvent.click(dialog.getByRole("button", { name: "Add an empty record" }));
      const [rec] = await waitFor(async () => {
        const next = await retrieveRecords(draft.key);
        expect(next).toHaveLength(1);
        return next;
      });
      await pickMessageFormat("plant", message.name, shared.name);
      await waitFor(async () =>
        expect((await client.icds.retrieve({ key: rec.icd })).messages).toEqual([]),
      );
    });

    /** @returns a record that a deploy bound to a float channel for /temperature. */
    const createBoundRecord = async () => {
      const index = await createTimeChannel();
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        index: index.key,
      });
      const temperature = createField("temperature", "float");
      const rec = await createRecord({
        fields: [temperature],
        bound: { [temperature.key]: ch.key },
      });
      const beforeRender = async (dev: kafka.cluster.Cluster) =>
        await storeChannels(dev.key, rec, {
          index: index.key,
          channels: { "/temperature": ch.key },
        });
      return { ch, rec, beforeRender };
    };

    /** Picks a message of another ICD whose temperature field is of kind. */
    const switchTemperature = async (kind: payload.Kind) => {
      const { ch, rec, beforeRender } = await createBoundRecord();
      const next = createField("temperature", kind);
      const message: icd.Message = {
        key: uuid.create(),
        name: uniqueName("status"),
        payload: { format: "json", fields: [next] },
      };
      const shared = await client.icds.create({
        name: uniqueName("pump"),
        messages: [message],
      });
      const { draft } = await renderRead({ records: [rec], beforeRender });
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
      await pickMessageFormat("Any key", message.name, shared.name);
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

    it("should give a new channel to a pointer whose new field does not fit its data type", async () => {
      const { next, draft } = await switchTemperature("string");
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toEqual([
          { field: next.key, channel: 0 },
        ]),
      );
    });

    it("should wait for the data types of the stored channels before it binds", async () => {
      const { rec, beforeRender } = await createBoundRecord();
      // A new client has no channels cached, so the form fetches the stored one.
      const viewer = createTestClient();
      await viewer.connect();
      const { release } = holdRequests(viewer, "/channel/retrieve");
      await renderRead({ records: [rec], beforeRender, as: viewer });
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
      const addField = await screen.findByRole("button", { name: "Add field" });
      const format = await findDialogTriggerByText("Any key");
      const read = await screen.findByRole<HTMLInputElement>("checkbox", {
        name: "Read temperature",
      });
      expect(addField.getAttribute("aria-disabled")).toBe("true");
      expect(format.getAttribute("aria-disabled")).toBe("true");
      expect(read.disabled).toBe(true);
      release();
      await waitFor(() => {
        expect(addField.getAttribute("aria-disabled")).toBeNull();
        expect(format.getAttribute("aria-disabled")).toBeNull();
        expect(read.disabled).toBe(false);
      });
    });

    it("should wait for the data types before a message of a record adds a field", async () => {
      const { rec, beforeRender } = await createBoundRecord();
      await addMessage(rec, "status", [createField("mode", "string")], KIND_MATCH);
      const viewer = createTestClient();
      await viewer.connect();
      const { release } = holdRequests(viewer, "/channel/retrieve");
      await renderRead({ records: [rec], beforeRender, as: viewer });
      fireEvent.click(await screen.findByRole("treeitem", { name: "status" }));
      const addField = await screen.findByRole("button", { name: "Add field" });
      expect(addField.getAttribute("aria-disabled")).toBe("true");
      release();
      await waitFor(() => expect(addField.getAttribute("aria-disabled")).toBeNull());
    });
  });

  describe("channel name preview", () => {
    it("should preview a numbered name for a new channel whose name is taken", async () => {
      const { dev } = await renderRead({
        fields: [createField("temperature", "float")],
        beforeRender: async ({ name }) =>
          await client.channels.create({
            name: `${name}_oven_temperature`,
            dataType: DataType.FLOAT64,
            virtual: true,
          }),
      });
      await selectField("temperature");
      await screen.findByDisplayValue(`${dev.name}_oven_temperature_2`);
    });

    it("should preview a name for each record that reads one message", async () => {
      const first = await createRecord({
        fields: [createField("temperature", "float")],
      });
      const second = kafka.readRecordZ.parse({
        icd: first.icd,
        recordKey: "",
        messages: first.messages,
      });
      const { dev } = await renderRead({ records: [first, second] });
      const items = await screen.findAllByRole("treeitem", { name: /^temperature/ });
      expect(items).toHaveLength(2);
      const name = `${dev.name}_oven_temperature`;
      fireEvent.click(items[1]);
      await screen.findByDisplayValue(`${name}_2`);
      fireEvent.click(items[0]);
      await screen.findByDisplayValue(name);
      expect(screen.queryByDisplayValue(`${name}_2`)).toBeNull();
    });

    it("should preview a numbered name for a new channel of a text field whose name is taken", async () => {
      const level = createField("level", "float");
      const rec = await createRecord({ fields: [level] });
      await client.icds.dispatch(
        rec.icd,
        icd.set({
          path: ["messages", rec.messages[0].message, "payload"],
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
        records: [rec],
        beforeRender: async ({ name }) =>
          await client.channels.create({
            name: `${name}_oven_level`,
            dataType: DataType.FLOAT64,
            virtual: true,
          }),
      });
      await selectField("level");
      await screen.findByDisplayValue(`${dev.name}_oven_level_2`);
    });
  });

  describe("deploying against a live Core", () => {
    it("should name the ICD of each record of each topic in the redeploy tooltip", async () => {
      const first = await createRecord({
        fields: [createField("temperature", "float")],
      });
      const second = await createRecord({ fields: [createField("pressure", "float")] });
      const { draft } = await renderRead({
        records: [first],
        topics: [kafka.readTopicZ.parse({ name: "press", records: [second] })],
      });
      const [a, b] = await retrieveNames(client, [first.icd, second.icd]);
      await reportTaskRunning(client, draft, "stale");
      await expectRedeployTooltip(
        `This task or the ICDs ${a} and ${b} changed since deploy. Redeploy to apply.`,
      );
    });

    it("should preview the stored channel of a field that binds none", async () => {
      const index = await createTimeChannel();
      const ch = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        index: index.key,
      });
      const rec = await createRecord({ fields: [createField("temperature", "float")] });
      await renderRead({
        records: [rec],
        beforeRender: async (dev) =>
          await storeChannels(dev.key, rec, {
            index: index.key,
            channels: { "/temperature": ch.key },
          }),
      });
      await selectField("temperature");
      await screen.findByDisplayValue(ch.name);
      const item = screen.getByRole("treeitem", { name: /^temperature/ });
      expect(within(item).queryByRole("img", { name: "New channel" })).toBeNull();
    });

    it("should preview the stored index of a record that binds none", async () => {
      const index = await createTimeChannel();
      const time = createTimeField();
      const rec = await createRecord({
        fields: [time, createField("temperature", "float")],
        time: time.key,
      });
      await renderRead({
        records: [rec],
        beforeRender: async (dev) =>
          await storeChannels(dev.key, rec, { index: index.key, channels: {} }),
      });
      fireEvent.click(await screen.findByRole("treeitem", { name: /JSON.*Any key/ }));
      await screen.findByDisplayValue(index.name);
    });

    it("should reuse the channels of a deploy that failed partway", async () => {
      const rec = await createRecord({ fields: [createField("temperature", "float")] });
      await addMessage(rec, "status", [createField("pressure", "float")], KIND_MATCH);
      const { container, dev, draft, statuses } = await renderRead({ records: [rec] });
      const create = client.channels.create.bind(client.channels);
      const dropped = vi
        .spyOn(client.channels, "create")
        .mockImplementation(async (channels, options) => {
          if (array.toArray(channels).some(({ name }) => name.endsWith("_pressure")))
            throw new Error("Connection lost");
          return await create(channels, options);
        });
      await clickDeploy(container);
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({ description: "Connection lost" }),
        ),
      );
      dropped.mockRestore();
      const made = await retrieveStored(dev.key, rec);
      expect(made.channels["/temperature"]).toBeGreaterThan(0);
      await deploy(container, draft.key);
      const [first] = (await retrieveRecords(draft.key))[0].messages;
      expect(first.bindings[0].channel).toBe(made.channels["/temperature"]);
      expect((await retrieveStored(dev.key, rec)).index).toBe(made.index);
    });

    it("should keep the channel of a field that stops and starts reading", async () => {
      const temperature = createField("temperature", "float");
      const { container, draft } = await renderRead({ fields: [temperature] });
      await deploy(container, draft.key);
      const [{ channel }] = await retrieveBindings(draft.key);
      const box = await screen.findByRole("checkbox", { name: "Read temperature" });
      fireEvent.click(box);
      await waitFor(async () => expect(await retrieveBindings(draft.key)).toEqual([]));
      fireEvent.click(box);
      await waitFor(async () =>
        expect(await retrieveBindings(draft.key)).toMatchObject([
          { field: temperature.key, channel },
        ]),
      );
      await deploy(container, draft.key);
      expect((await retrieveBindings(draft.key))[0].channel).toBe(channel);
    });

    it("should create an index and a data channel for a record stamped by Kafka", async () => {
      const temperature = createField("temperature", "float");
      const { container, dev, draft } = await renderRead({ fields: [temperature] });
      const created = await deploy(container, draft.key);
      expect(created.rack).toBe(dev.rack);
      const [binding] = created.config.topics[0].records[0].messages[0].bindings;
      const dataCh = await client.channels.retrieve(binding.channel);
      expect(dataCh.name).toBe(`${dev.name}_oven_temperature`);
      expect(dataCh.dataType.equals(DataType.FLOAT64)).toBe(true);
      const indexCh = await client.channels.retrieve(dataCh.index);
      expect(indexCh.isIndex).toBe(true);
      expect(indexCh.name).toBe(`${dev.name}_oven_time`);
    });

    it("should name and store the channels of each topic apart", async () => {
      const { container, dev, draft } = await renderRead({
        fields: [createField("temperature", "float")],
        topics: [await createTopic("plant", [createField("temperature", "float")])],
      });
      const created = await deploy(container, draft.key);
      const [oven, plant] = await Promise.all(
        created.config.topics.map(async ({ records: [rec] }) => ({
          rec,
          ch: await client.channels.retrieve(rec.messages[0].bindings[0].channel),
        })),
      );
      expect(oven.ch.name).toBe(`${dev.name}_oven_temperature`);
      expect(plant.ch.name).toBe(`${dev.name}_plant_temperature`);
      const stored = Kafka.Task.storedOf(
        await client.kafka.clusters.retrieve({ key: dev.key }),
      );
      expect(stored[storedKeyOf(oven.rec)].channels["/temperature"]).toBe(oven.ch.key);
      expect(
        stored[`plant##${plant.rec.messages[0].message}`].channels["/temperature"],
      ).toBe(plant.ch.key);
    });

    it("should bind the index field to the index of the data channels", async () => {
      const time = createTimeField();
      const temperature = createField("temperature", "float");
      const { container, dev, draft } = await renderRead({
        fields: [time, temperature],
        recordKey: "pump",
        time: time.key,
      });
      const created = await deploy(container, draft.key);
      const [read] = created.config.topics[0].records[0].messages;
      const channelOf = (field: string) =>
        read.bindings.find((b) => b.field === field)?.channel ?? 0;
      const indexCh = await client.channels.retrieve(channelOf(time.key));
      expect(indexCh.isIndex).toBe(true);
      expect(indexCh.name).toBe(`${dev.name}_oven_pump_time`);
      const dataCh = await client.channels.retrieve(channelOf(temperature.key));
      expect(dataCh.index).toBe(indexCh.key);
      expect(read.time).toBe(time.key);
    });

    /**
     * Deploys two records: the first binds temperature to a channel, and the device
     * stores that channel for the temperature of the second, which binds none.
     * @returns the container, the draft, the stored index, the channel, and the
     * bindings of the second record.
     */
    const deployShared = async (disabled: boolean) => {
      const index = await createTimeChannel();
      const shared = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        index: index.key,
      });
      const temperature = createField("temperature", "float");
      const owner = await createRecord({
        fields: [temperature],
        recordKey: "pump-1",
        bound: { [temperature.key]: shared.key },
      });
      const other = await createRecord({
        fields: [createField("temperature", "float")],
        recordKey: "pump-2",
      });
      const { container, dev, draft } = await renderRead({
        records: [{ ...owner, disabled }, other],
      });
      await storeChannels(dev.key, other, {
        index: index.key,
        channels: { "/temperature": shared.key },
      });
      const created = await deploy(container, draft.key);
      return {
        container,
        draft,
        index,
        shared,
        bindings: created.config.topics[0].records[1].messages[0].bindings,
      };
    };

    it("should not reuse a stored channel that another record reads", async () => {
      const { index, shared, bindings } = await deployShared(false);
      expect(bindings[0].channel).not.toBe(0);
      expect(bindings[0].channel).not.toBe(shared.key);
      // The Core refuses an index that two messages write.
      expect((await client.channels.retrieve(bindings[0].channel)).index).not.toBe(
        index.key,
      );
    });

    it("should not reuse a stored channel that a disabled record reads", async () => {
      const { shared, bindings } = await deployShared(true);
      expect(bindings[0].channel).not.toBe(0);
      expect(bindings[0].channel).not.toBe(shared.key);
    });

    it("should deploy after enabling a record whose channel a new record stored", async () => {
      const { container, draft, shared, bindings } = await deployShared(true);
      await reportTaskStopped(
        client,
        (await client.tasks.retrieve({ key: draft.key })).payload,
      );
      fireEvent.contextMenu(
        await screen.findByRole("treeitem", { name: /JSON.*pump-1/ }),
      );
      fireEvent.click(await screen.findByText("Enable"));
      const created = await deploy(container, draft.key);
      const [owner, other] = created.config.topics[0].records;
      expect(owner.disabled).toBe(false);
      expect(owner.messages[0].bindings[0].channel).toBe(shared.key);
      expect(other.messages[0].bindings[0].channel).toBe(bindings[0].channel);
    });

    it("should keep the channels of fields that have them", async () => {
      const index = await createTimeChannel();
      const existing = await client.channels.create({
        name: uniqueName("temperature"),
        dataType: DataType.FLOAT64,
        index: index.key,
      });
      const temperature = createField("temperature", "float");
      const pressure = createField("pressure", "float");
      const { container, draft } = await renderRead({
        fields: [temperature, pressure],
        bound: { [temperature.key]: existing.key, [pressure.key]: 0 },
      });
      const created = await deploy(container, draft.key);
      const [a, b] = created.config.topics[0].records[0].messages[0].bindings;
      expect(a.channel).toBe(existing.key);
      expect((await client.channels.retrieve(b.channel)).index).toBe(index.key);
    });

    it("should create virtual channels with no index for string fields", async () => {
      const { container, draft } = await renderRead({
        fields: [createField("mode", "string")],
      });
      const created = await deploy(container, draft.key);
      const [binding] = created.config.topics[0].records[0].messages[0].bindings;
      const ch = await client.channels.retrieve(binding.channel);
      expect(ch.virtual).toBe(true);
      expect(ch.dataType.equals(DataType.STRING)).toBe(true);
    });

    it("should give each message of a record its own index", async () => {
      const rec = await createRecord({ fields: [createField("temperature", "float")] });
      await addMessage(rec, "flow", [createField("rate", "float")], KIND_MATCH);
      const { container, dev, draft } = await renderRead({ records: [rec] });
      const created = await deploy(container, draft.key);
      const [first, second] = created.config.topics[0].records[0].messages;
      const a = await client.channels.retrieve(first.bindings[0].channel);
      const b = await client.channels.retrieve(second.bindings[0].channel);
      expect(b.name).toBe(`${dev.name}_oven_rate`);
      expect(a.index).not.toBe(b.index);
    });

    it("should store a string field on the index of a number field", async () => {
      const { container, draft } = await renderRead({
        fields: [createField("mode", "string"), createField("temperature", "float")],
      });
      const created = await deploy(container, draft.key);
      const [mode, temperature] =
        created.config.topics[0].records[0].messages[0].bindings;
      const modeCh = await client.channels.retrieve(mode.channel);
      expect(modeCh.virtual).toBe(false);
      expect(modeCh.dataType.equals(DataType.STRING)).toBe(true);
      const temperatureCh = await client.channels.retrieve(temperature.channel);
      expect(modeCh.index).toBe(temperatureCh.index);
    });

    it("should refuse a record that reads no fields", async () => {
      const { container, statuses } = await renderRead({
        fields: [createField("temperature", "float")],
        recordKey: "pump",
        bound: {},
      });
      await clickDeploy(container);
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({
            message: "Failed to start task",
            description: "The task reads no fields of record pump in topic oven",
          }),
        ),
      );
    });

    it("should refuse a record whose message is gone", async () => {
      const rec = await createRecord({ fields: [createField("temperature", "float")] });
      const { container, statuses } = await renderRead({
        records: [rec],
        beforeRender: () => removeMessage(rec),
      });
      await screen.findByText("Message not found");
      await clickDeploy(container);
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({
            message: "Failed to start task",
            description: "The message of record Any key in topic oven is missing",
          }),
        ),
      );
    });
  });
});
