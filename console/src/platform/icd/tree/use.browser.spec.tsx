// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, icd, mqtt, type Synnax } from "@synnaxlabs/client";
import { createTestClient, holdRequests } from "@synnaxlabs/client/testutil";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { deep, payload, unique, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { type FC, useRef, useState } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { ICD } from "@/platform/icd";
import { moveToFolder } from "@/platform/icd/testutil";
import { Task } from "@/platform/task";
import {
  awaitTare,
  renderTaskFormTab,
  reportTaskRunning,
} from "@/platform/task/testutil";
import { getIconButtons } from "@/testutil";

// The Core keeps the config of a known task type only, so the sources are MQTT topics.
const schemas = {
  type: z.literal("mqtt_read"),
  config: mqtt.readConfigZ,
  statusData: z.object({ running: z.boolean() }).nullish(),
};

const path = deep.path<Task.Values<typeof schemas>>();

const topicPath = (key: string) =>
  deep.variant(path.config.entries[key], "type", "plain");

const SourceItem = (props: Tree.ItemRenderProps<string>) => (
  <Task.Views.TreeGroupItem {...props} label={props.itemKey} />
);

/** The arguments of the read that the "Read fields" button starts. */
const reading: { fields: icd.FieldKey[]; time?: icd.FieldKey } = { fields: [] };

const Sources: FC = () => {
  const entries = PForm.useFieldValue(path.config.entries);
  const [selected, setSelected] = useState<string[]>([]);
  const [expanded, setExpanded] = useState(() => ICD.Tree.initialExpanded(entries));
  const made = useRef(new Set<string>());
  const treeRef = useRef<HTMLDivElement>(null);
  const { tree, handleSelect, contextMenu, renderItem, setNewMessage, readFields } =
    ICD.Tree.use<mqtt.ReadEntry>({
      sources: path.config.entries,
      sourceOf: (e) => (e.type === "plain" ? e : null),
      nameOf: (e) => (e.type === "plain" ? e.topic : e.tag),
      pathOf: topicPath,
      SourceItem,
      tareable: true,
      messageName: () => "Message",
      made,
      selected,
      onSelect: setSelected,
      expanded,
      onExpand: setExpanded,
      treeRef,
    });
  return (
    <>
      <Task.Views.TreeList
        {...tree}
        ref={treeRef}
        onSelect={handleSelect}
        menu={contextMenu}
        emptyMessage="No sources"
        addLabel="Add source"
        onAdd={() => {}}
      >
        {renderItem}
      </Task.Views.TreeList>
      {payload.FORMATS.map((format) => (
        <button
          key={format}
          type="button"
          onClick={() => setNewMessage(entries[0].key, format)}
        >
          Create {format} message
        </button>
      ))}
      <button
        type="button"
        onClick={() => readFields(entries[0].key, 0, reading.fields, reading.time)}
      >
        Read fields
      </button>
    </>
  );
};

const Form: FC = () => {
  // The task form renders before it loads the config of the task.
  const entries = PForm.useFieldValue(path.config.entries, { optional: true });
  const icdKeys = unique.unique(
    (entries ?? []).flatMap((e) => (e.type === "plain" ? [e.icd] : [])),
  );
  if (icdKeys.length === 0) return null;
  return (
    <ICD.WithFormats icdKeys={icdKeys}>
      <Sources />
    </ICD.WithFormats>
  );
};

const Renderer = Task.wrapForm<typeof schemas>({
  Form,
  schemas,
  deployConfigZ: schemas.config,
  type: "mqtt_read",
  onConfigure: async (_client, config) => [config, 0],
});

/** Renders a source that reads one message of payload. @returns its ICD. */
const renderSource = async (client: Synnax, payload: icd.Payload): Promise<icd.ICD> => {
  const message: icd.Message = {
    key: uuid.create(),
    name: "Status",
    payload,
    replies: [],
  };
  const ic = await client.icds.create({
    name: uniqueName("icd"),
    messages: [message],
  });
  const entry = mqtt.plainReadEntryZ.parse({
    type: "plain",
    key: "s0",
    topic: "plant/oven",
    icd: ic.key,
    messages: [icd.readMessageZ.parse({ message: message.key })],
  });
  const rack = await client.racks.create({ name: uniqueName("rack") });
  const tsk = await rack.createTask({
    name: uniqueName("tsk"),
    type: "mqtt_read",
    config: mqtt.readConfigZ.parse({ entries: [entry] }),
  });
  await renderTaskFormTab(Renderer, { client, taskKey: tsk.key });
  // The Core reads only JSON messages over MQTT, so it would undo the read of each new
  // message. Held saves keep the reads in the form.
  holdRequests(client, "/task/create");
  return ic;
};

describe("ICD.Tree.use", () => {
  describe("line under the tree", () => {
    const client = createTestClient();

    interface Source {
      topic: string;
      fields: string[];
    }

    // Each source reads its own message, or those of all sources when readAll is true.
    const renderSources = async (sources: Source[], readAll = false) => {
      const messages = sources.map(({ topic, fields }) => ({
        key: uuid.create(),
        name: topic,
        payload: {
          format: "json" as const,
          fields: fields.map((name) =>
            icd.jsonFieldZ.parse({ name, pointer: `/${name}`, type: "float" }),
          ),
        },
      }));
      const ic = await client.icds.create({ name: uniqueName("icd"), messages });
      const entries = sources.map(({ topic }, i) =>
        mqtt.plainReadEntryZ.parse({
          type: "plain",
          key: `s${i}`,
          topic,
          icd: ic.key,
          messages: (readAll ? messages : [messages[i]]).map(({ key, payload }) =>
            icd.readMessageZ.parse({
              message: key,
              bindings: payload.fields.map((field) => ({
                field: field.key,
                channel: 0,
              })),
            }),
          ),
        }),
      );
      const tsk = await client.tasks.create(
        {
          name: uniqueName("tsk"),
          type: "mqtt_read",
          config: mqtt.readConfigZ.parse({ entries }),
        },
        schemas,
      );
      await renderTaskFormTab(Renderer, { client, taskKey: tsk.key });
      await screen.findByRole("treeitem", { name: "s0" });
    };

    it("should name the first problem of the tree and count the others", async () => {
      await renderSources([
        { topic: "oven", fields: ["temperature"] },
        { topic: "pump", fields: [] },
        { topic: "valve", fields: [] },
      ]);
      await screen.findByText("pump: Message has no fields");
      screen.getByText("(1 more error)");
    });

    it("should name the source and the message when a source reads several", async () => {
      await renderSources(
        [
          { topic: "oven", fields: ["temperature"] },
          { topic: "pump", fields: [] },
        ],
        true,
      );
      await screen.findByText("oven pump: Message has no fields");
      screen.getByText("(1 more error)");
    });

    it("should show no line while each message has fields", async () => {
      await renderSources([{ topic: "oven", fields: ["temperature"] }]);
      await screen.findByRole("treeitem", { name: /^temperature/ });
      expect(screen.queryByText(/^oven: /)).toBeNull();
    });
  });

  describe("tare", () => {
    const client = createTestClient();

    const createChannel = async (dataType: DataType) =>
      (
        await client.channels.create({
          name: uniqueName("tare"),
          dataType,
          virtual: true,
        })
      ).key;

    // Creates a running task with a source for each value of disabled. Each source
    // reads a float and an integer field of one message.
    const createRunningTask = async (disabled = [false]) => {
      const fields = [
        icd.jsonFieldZ.parse({ name: "float", pointer: "/float", type: "float" }),
        icd.jsonFieldZ.parse({ name: "count", pointer: "/count", type: "integer" }),
      ];
      const message = {
        key: uuid.create(),
        name: "Status",
        payload: { format: "json" as const, fields },
      };
      const ic = await client.icds.create({
        name: uniqueName("icd"),
        messages: [message],
      });
      const floats: number[] = [];
      const entries = await Promise.all(
        disabled.map(async (off, i) => {
          const [float, integer] = await Promise.all([
            createChannel(DataType.FLOAT32),
            createChannel(DataType.INT32),
          ]);
          floats[i] = float;
          return mqtt.plainReadEntryZ.parse({
            type: "plain",
            key: `s${i}`,
            topic: `plant/oven${i}`,
            disabled: off,
            icd: ic.key,
            messages: [
              icd.readMessageZ.parse({
                message: message.key,
                bindings: [
                  { field: fields[0].key, channel: float },
                  { field: fields[1].key, channel: integer },
                ],
              }),
            ],
          });
        }),
      );
      const rack = await client.racks.create({ name: uniqueName("rack") });
      const tsk = await rack.createTask({
        name: uniqueName("tsk"),
        type: "mqtt_read",
        config: mqtt.readConfigZ.parse({ entries }),
      });
      await reportTaskRunning(client, tsk);
      return { task: tsk.key, floats };
    };

    // Resolves with the tare command that the action on the form of a task sends.
    const tareThrough = async (
      action: (container: HTMLElement) => Promise<void>,
      disabled?: boolean[],
    ): Promise<{ args: unknown; floats: number[] }> => {
      const { task, floats } = await createRunningTask(disabled);
      const args = await awaitTare(client, task, async () => {
        const { container } = await renderTaskFormTab(Renderer, {
          client,
          taskKey: task,
        });
        await action(container);
      });
      return { args, floats };
    };

    it("should tare from the one button, which a float field shows", async () => {
      const { args, floats } = await tareThrough(async (container) => {
        await waitFor(() => expect(getIconButtons(container, "tare")).toHaveLength(1));
        fireEvent.click(getIconButtons(container, "tare")[0]);
      });
      expect(args).toEqual({ keys: floats });
    });

    it("should tare the channel of a field from its menu", async () => {
      const { args, floats } = await tareThrough(async () => {
        fireEvent.contextMenu(await screen.findByText("float"));
        fireEvent.click(await screen.findByText("Tare"));
      });
      expect(args).toEqual({ keys: floats });
    });

    it("should tare no field of a source that the task skips from the menu", async () => {
      const { args, floats } = await tareThrough(async () => {
        const [first, second] = await waitFor(() => {
          const found = screen.getAllByText("float");
          expect(found).toHaveLength(2);
          return found;
        });
        fireEvent.click(first);
        fireEvent.keyDown(window, { key: "Shift", shiftKey: true });
        fireEvent.click(second, { shiftKey: true });
        fireEvent.keyUp(window, { key: "Shift" });
        fireEvent.contextMenu(second);
        fireEvent.click(await screen.findByText("Tare"));
      }, [false, true]);
      expect(args).toEqual({ keys: [floats[0]] });
    });

    it("should disable the tare button of a field whose source the task skips", async () => {
      const { task } = await createRunningTask([true]);
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: task,
      });
      await waitFor(() => expect(getIconButtons(container, "tare")).toHaveLength(1));
      expect(getIconButtons(container, "tare")[0].getAttribute("aria-disabled")).toBe(
        "true",
      );
    });
  });

  describe("folders", () => {
    const client = createTestClient();

    const time = icd.jsonFieldZ.parse({
      name: "time",
      pointer: "/time",
      type: "timestamp",
      timeFormat: "unix_ms",
    });
    const [level, flow, spare] = ["level", "flow", "spare"].map((name) =>
      icd.jsonFieldZ.parse({ name, pointer: `/${name}`, type: "float" }),
    );

    const createFolder = async () =>
      await client.groups.create({ name: uniqueName("folder"), scope: "channel" });

    const createChannel = async (group?: string) =>
      await client.channels.create({
        name: uniqueName("level"),
        dataType: DataType.FLOAT64,
        virtual: true,
        group,
      });

    // Renders a source that reads level and flow, with time as its time field and spare
    // switched off.
    const renderBindings = async (
      bindings: Partial<icd.ReadBinding>[],
      disabledBindings: Partial<icd.ReadBinding>[] = [],
    ) => {
      const message: icd.Message = {
        key: uuid.create(),
        name: "Status",
        payload: { format: "json", fields: [time, level, flow, spare] },
        replies: [],
      };
      const ic = await client.icds.create({
        name: uniqueName("icd"),
        messages: [message],
      });
      const config = mqtt.readConfigZ.parse({
        entries: [
          {
            type: "plain",
            key: "s0",
            topic: "plant/oven",
            icd: ic.key,
            messages: [
              { message: message.key, time: time.key, bindings, disabledBindings },
            ],
          },
        ],
      });
      const { key } = await client.tasks.create({
        name: uniqueName("tsk"),
        type: "mqtt_read",
        config,
      });
      await renderTaskFormTab(Renderer, { client, taskKey: key });
      const reads = async (): Promise<icd.ReadMessage[]> =>
        (await client.tasks.retrieve({ key, schemas })).config.entries.flatMap((e) =>
          e.type === "plain" ? e.messages : [],
        );
      /** Waits until the names of the bindings of each source are the given ones. */
      const awaitNames = async (...names: string[][]): Promise<void> =>
        await waitFor(async () =>
          expect(
            (await reads()).map(({ bindings, disabledBindings }) =>
              [...bindings, ...disabledBindings].map(({ name }) => name),
            ),
          ).toEqual(names),
        );
      return { awaitNames };
    };

    const findItem = async (name: string): Promise<HTMLElement> =>
      await screen.findByRole("treeitem", { name: new RegExp(`^${name}`) });

    it("should put the new channel of a field in the picked folder", async () => {
      const { name } = await createFolder();
      const { awaitNames } = await renderBindings([
        { field: level.key, name: "tank.main" },
        { field: flow.key, name: "tank.flow" },
      ]);
      await moveToFolder(await findItem("level"), name);
      await awaitNames([`${name}.main`, "tank.flow"]);
    });

    it("should put each new channel of a source in the picked folder", async () => {
      const { name } = await createFolder();
      const { awaitNames } = await renderBindings(
        [
          { field: time.key, name: "clock" },
          { field: level.key, name: "tank.main" },
          { field: flow.key },
        ],
        [{ field: spare.key, name: "spare" }],
      );
      await moveToFolder(await findItem("s0"), name);
      await awaitNames([`${name}.clock`, `${name}.main`, `${name}.`, `${name}.spare`]);
    });

    it("should move the channels that exist of a source", async () => {
      const { key: group, name } = await createFolder();
      const existing = await createChannel();
      const { awaitNames } = await renderBindings([
        { field: level.key, channel: existing.key },
        { field: flow.key, name: "flow" },
      ]);
      await moveToFolder(await findItem("s0"), name);
      await awaitNames(["", `${name}.flow`]);
      await waitFor(async () =>
        expect((await client.channels.retrieve(existing.key)).group).toBe(group),
      );
    });

    it("should not offer Move to folder on a field that has no channel", async () => {
      await renderBindings([{ field: level.key }]);
      fireEvent.contextMenu(await findItem("flow"));
      await screen.findByText("Duplicate");
      expect(screen.queryByText("Move to folder")).toBeNull();
    });

    it("should keep only the folder in the name of a copied field", async () => {
      const { awaitNames } = await renderBindings([
        { field: level.key, name: "tank.main" },
        { field: flow.key, name: "flow" },
      ]);
      fireEvent.contextMenu(await findItem("level"));
      fireEvent.click(await screen.findByText("Duplicate"));
      await awaitNames(["tank.main", "flow", "tank."]);
      fireEvent.contextMenu(await findItem("flow"));
      fireEvent.click(await screen.findByText("Duplicate"));
      await awaitNames(["tank.main", "flow", "tank.", ""]);
    });

    it("should copy a field into the folder that its channel is in", async () => {
      const { key: group, name } = await createFolder();
      const existing = await createChannel(group);
      const { awaitNames } = await renderBindings([
        { field: level.key, channel: existing.key },
      ]);
      fireEvent.contextMenu(await findItem("level"));
      fireEvent.click(await screen.findByText("Duplicate"));
      await awaitNames(["", `${name}.`]);
    });

    it("should keep only the folders in the names of a copied source", async () => {
      const { awaitNames } = await renderBindings(
        [
          { field: level.key, name: "tank.main" },
          { field: flow.key, name: "flow" },
        ],
        [{ field: spare.key, name: "tank.spare" }],
      );
      fireEvent.contextMenu(await findItem("s0"));
      fireEvent.click(await screen.findByText("Duplicate"));
      await awaitNames(["tank.main", "flow", "tank.spare"], ["tank.", "", "tank."]);
    });

    it("should add a field in the folder of the last field", async () => {
      const { awaitNames } = await renderBindings([
        { field: level.key, name: "main" },
        { field: flow.key, name: "tank.flow" },
      ]);
      fireEvent.contextMenu(await findItem("s0"));
      fireEvent.click(await screen.findByText("Add field"));
      await awaitNames(["main", "tank.flow", "tank."]);
    });

    it("should add a field in the folder of the selected field", async () => {
      const { awaitNames } = await renderBindings([
        { field: level.key, name: "tank.main" },
        { field: flow.key, name: "flow" },
      ]);
      fireEvent.click(await findItem("level"));
      fireEvent.contextMenu(await findItem("s0"));
      fireEvent.click(await screen.findByText("Add field"));
      await awaitNames(["tank.main", "flow", "tank."]);
    });

    it("should add a field in the folder of a selected field that is off", async () => {
      const { awaitNames } = await renderBindings(
        [{ field: level.key, name: "main" }],
        [{ field: spare.key, name: "tank.spare" }],
      );
      fireEvent.click(await findItem("spare"));
      fireEvent.contextMenu(await findItem("s0"));
      fireEvent.click(await screen.findByText("Add field"));
      await awaitNames(["main", "tank.", "tank.spare"]);
    });

    const switchOn = async (name: string): Promise<void> => {
      const item = within(await findItem(name));
      fireEvent.click(item.getByRole("checkbox", { name: `Read ${name}` }));
    };

    it("should switch a field on in the folder of the last field that is on", async () => {
      const { awaitNames } = await renderBindings([
        { field: level.key, name: "tank.main" },
      ]);
      await switchOn("flow");
      await awaitNames(["tank.main", "tank."]);
    });

    it("should switch a field on in the folder of the selected field", async () => {
      const { awaitNames } = await renderBindings([
        { field: level.key, name: "tank.main" },
        { field: flow.key, name: "flow" },
      ]);
      fireEvent.click(await findItem("level"));
      await switchOn("spare");
      await awaitNames(["tank.main", "flow", "tank."]);
    });

    it("should keep the name of a field that is switched on again", async () => {
      const { awaitNames } = await renderBindings(
        [{ field: level.key, name: "tank.main" }],
        [{ field: spare.key, name: "spare" }],
      );
      await switchOn("spare");
      await switchOn("flow");
      await awaitNames(["tank.main", "spare", ""]);
    });
  });

  describe("delete from ICD", () => {
    const client = createTestClient();

    const createMessage = (name: string, fields: string[]): icd.Message => ({
      key: uuid.create(),
      name,
      payload: {
        format: "json",
        fields: fields.map((f) =>
          icd.jsonFieldZ.parse({ name: f, pointer: `/${f}`, type: "float" }),
        ),
      },
      replies: [],
    });

    const createICD = async (...messages: icd.Message[]): Promise<icd.ICD> =>
      await client.icds.create({ name: uniqueName("icd"), messages });

    // Renders a task with a source for each message, which reads it.
    const renderSources = async (
      ...sources: [icd.ICD, icd.Message][]
    ): Promise<{ name: string }> => {
      const entries = sources.map(([ic, message], i) =>
        mqtt.plainReadEntryZ.parse({
          type: "plain",
          key: `s${i}`,
          topic: `plant/oven${i}`,
          icd: ic.key,
          messages: [icd.readMessageZ.parse({ message: message.key })],
        }),
      );
      const rack = await client.racks.create({ name: uniqueName("rack") });
      const tsk = await rack.createTask({
        name: uniqueName("tsk"),
        type: "mqtt_read",
        config: mqtt.readConfigZ.parse({ entries }),
      });
      await renderTaskFormTab(Renderer, { client, taskKey: tsk.key });
      return tsk;
    };

    // Chooses the items and opens the menu on the last of them.
    const openMenu = async (...items: HTMLElement[]): Promise<void> => {
      fireEvent.click(items[0]);
      fireEvent.keyDown(window, { key: "Control", ctrlKey: true });
      for (const item of items.slice(1)) fireEvent.click(item, { ctrlKey: true });
      fireEvent.keyUp(window, { key: "Control" });
      fireEvent.contextMenu(items.at(-1) as HTMLElement);
    };

    const findField = async (name: string): Promise<HTMLElement[]> =>
      await screen.findAllByRole("treeitem", { name: new RegExp(`^${name}`) });

    const namesIn = ({ messages }: icd.ICD): string[] =>
      messages.flatMap(({ payload }) => payload.fields.map(({ name }) => name));

    const fieldNames = async (key: icd.Key): Promise<string[]> =>
      namesIn(await client.icds.retrieve({ key }));

    /** Edits the ICD through a client that the form does not use. */
    const dispatchElsewhere = async (
      key: icd.Key,
      action: icd.Action,
    ): Promise<void> => {
      const other = createTestClient();
      await other.icds.retrieve({ key });
      expect(await other.icds.dispatch(key, action)).toBe(true);
    };

    /** The private parts of an ICD client that tell how far a change came. */
    interface Internals {
      cfg: { cache: { epoch: number; live: boolean; current: boolean } };
      store: {
        seqOf: (key: icd.Key) => number;
        get: (key: icd.Key) => icd.ICD | undefined;
      };
      dispatcher: { hasPending: (key: icd.Key) => boolean };
    }

    const stateOf = ({ connection, icds }: Synnax, key: icd.Key) => {
      const { cfg, store, dispatcher } = icds as unknown as Internals;
      const { epoch, live, current } = cfg.cache;
      const cached = store.get(key);
      return {
        connection: connection.status.variant,
        stream: { epoch, live, current },
        seq: store.seqOf(key),
        pending: dispatcher.hasPending(key),
        fields: cached == null ? null : namesIn(cached),
      };
    };

    /**
     * Waits until the tree shows no pressure field. A failure tells how far the change
     * of the other client came: to the Core, to the cache of the form, or to the tree.
     */
    const waitForNoPressure = async (key: icd.Key): Promise<void> => {
      const before = stateOf(client, key);
      try {
        await waitFor(() =>
          expect(screen.queryByRole("treeitem", { name: /^pressure/ })).toBeNull(),
        );
      } catch (cause) {
        const after = stateOf(client, key);
        const reader = createTestClient();
        const core = await reader.icds
          .retrieve({ key })
          .then(() => stateOf(reader, key), String);
        const state = JSON.stringify({ before, after, core });
        throw new Error(`the tree still shows pressure: ${state}`, { cause });
      }
    };

    const clickDelete = async (): Promise<void> => {
      fireEvent.click(await screen.findByRole("menuitem", { name: "Delete from ICD" }));
    };

    it("should offer Delete from ICD in place of Remove on a field", async () => {
      const status = createMessage("Status", ["temperature", "pressure"]);
      await renderSources([await createICD(status), status]);
      await openMenu(...(await findField("pressure")));
      await screen.findByRole("menuitem", { name: "Delete from ICD" });
      expect(screen.queryByRole("menuitem", { name: "Remove" })).toBeNull();
    });

    it("should ask before it deletes a field, and keep it on cancel", async () => {
      const status = createMessage("Status", ["temperature", "pressure"]);
      const ic = await createICD(status);
      await renderSources([ic, status]);
      await openMenu(...(await findField("pressure")));
      await clickDelete();
      await screen.findByText("Delete pressure from Status?");
      screen.getByText(
        `This deletes it from the ICD ${ic.name}. ` +
          "Tasks that bind it lose that channel.",
      );
      fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
      await waitFor(() =>
        expect(screen.queryByText("Delete pressure from Status?")).toBeNull(),
      );
      expect(await fieldNames(ic.key)).toEqual(["temperature", "pressure"]);
    });

    it("should delete the chosen fields once the user confirms", async () => {
      const status = createMessage("Status", ["temperature", "pressure", "flow"]);
      const ic = await createICD(status);
      await renderSources([ic, status]);
      const [temperature] = await findField("temperature");
      const [pressure] = await findField("pressure");
      await openMenu(temperature, pressure);
      await clickDelete();
      await screen.findByText("Delete 2 fields from Status?");
      screen.getByText(
        `This deletes them from the ICD ${ic.name}. ` +
          "Tasks that bind them lose those channels.",
      );
      fireEvent.click(screen.getByRole("button", { name: "Delete" }));
      await waitFor(async () => expect(await fieldNames(ic.key)).toEqual(["flow"]));
    });

    it("should list the tasks that use the ICD", async () => {
      const status = createMessage("Status", ["temperature"]);
      const ic = await createICD(status);
      const tsk = await renderSources([ic, status]);
      await openMenu(...(await findField("temperature")));
      await clickDelete();
      await screen.findByText(`Tasks that use ${ic.name}`);
      await screen.findByText(tsk.name);
    });

    it("should name the ICD when the fields are in several of its messages", async () => {
      const status = createMessage("Status", ["temperature"]);
      const alarm = createMessage("Alarm", ["level"]);
      const ic = await createICD(status, alarm);
      await renderSources([ic, status], [ic, alarm]);
      const [temperature] = await findField("temperature");
      const [level] = await findField("level");
      await openMenu(temperature, level);
      await clickDelete();
      await screen.findByText(`Delete 2 fields from ${ic.name}?`);
    });

    it("should count a field once when several sources read it", async () => {
      const status = createMessage("Status", ["temperature", "pressure"]);
      const ic = await createICD(status);
      await renderSources([ic, status], [ic, status]);
      await openMenu(...(await findField("pressure")));
      await clickDelete();
      await screen.findByText("Delete pressure from Status?");
    });

    it("should delete the rest when another client deletes a chosen field while it asks", async () => {
      const status = createMessage("Status", ["temperature", "pressure", "flow"]);
      const ic = await createICD(status);
      await renderSources([ic, status]);
      const [temperature] = await findField("temperature");
      const [pressure] = await findField("pressure");
      await openMenu(temperature, pressure);
      await clickDelete();
      await screen.findByText("Delete 2 fields from Status?");
      await dispatchElsewhere(
        ic.key,
        icd.remove({
          path: ["messages", status.key, "payload", "fields"],
          key: status.payload.fields[1].key,
        }),
      );
      await waitForNoPressure(ic.key);
      fireEvent.click(screen.getByRole("button", { name: "Delete" }));
      await waitFor(async () => expect(await fieldNames(ic.key)).toEqual(["flow"]));
    });

    it("should say this field and this message for blank names", async () => {
      const status = createMessage("Status", ["temperature", "pressure"]);
      const ic = await createICD(status);
      await renderSources([ic, status]);
      const message = ["messages", status.key];
      for (const path of [
        [...message, "name"],
        [...message, "payload", "fields", status.payload.fields[1].key, "name"],
      ])
        await dispatchElsewhere(ic.key, icd.set({ path, value: " " }));
      await waitForNoPressure(ic.key);
      const items = screen.getAllByRole("treeitem");
      const [temperature] = await findField("temperature");
      await openMenu(items[items.indexOf(temperature) + 1]);
      await clickDelete();
      await screen.findByText("Delete this field from this message?");
    });

    it("should offer no delete for fields of several ICDs", async () => {
      const first = createMessage("Status", ["temperature"]);
      const second = createMessage("Status", ["pressure"]);
      await renderSources(
        [await createICD(first), first],
        [await createICD(second), second],
      );
      const [temperature] = await findField("temperature");
      const [pressure] = await findField("pressure");
      await openMenu(temperature, pressure);
      await screen.findByText("Reload Console");
      expect(screen.queryByRole("menuitem", { name: "Delete from ICD" })).toBeNull();
      expect(screen.queryByRole("menuitem", { name: "Remove" })).toBeNull();
    });
  });

  describe("addMessage", () => {
    const client = createTestClient();

    const addMessage = async () => {
      fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /^s0/ }));
      fireEvent.click(await screen.findByText("Add message"));
    };

    const retrieveFormats = async (key: icd.Key) =>
      (await client.icds.retrieve({ key })).messages.map(
        ({ payload }) => payload.format,
      );

    it("should add a text message to a source that reads a text message", async () => {
      const { key } = await renderSource(
        client,
        icd.textPayloadZ.parse({ format: "text" }),
      );
      await addMessage();
      await waitFor(async () =>
        expect(await retrieveFormats(key)).toEqual(["text", "text"]),
      );
    });

    it("should split a text message added to a source on the delimiter of its text messages", async () => {
      const { key } = await renderSource(
        client,
        icd.textPayloadZ.parse({ format: "text", delimiter: ";", prefix: "$T" }),
      );
      await addMessage();
      await waitFor(async () =>
        expect(
          (await client.icds.retrieve({ key })).messages.map(({ payload }) => payload),
        ).toMatchObject([
          { format: "text", delimiter: ";", prefix: "$T" },
          { format: "text", delimiter: ";", prefix: "" },
        ]),
      );
    });

    it("should add a binary message to a source that reads a binary message", async () => {
      const { key } = await renderSource(
        client,
        icd.binaryPayloadZ.parse({ format: "binary" }),
      );
      await addMessage();
      await waitFor(async () =>
        expect(await retrieveFormats(key)).toEqual(["binary", "binary"]),
      );
    });
  });

  describe("setNewMessage", () => {
    const client = createTestClient();

    it("should delete an empty message of any format that the task made when the source reads a new one", async () => {
      const ic = await renderSource(client, { format: "json", fields: [] });
      const [message] = ic.messages;
      const retrieveMessages = async () =>
        (await client.icds.retrieve({ key: ic.key })).messages;
      fireEvent.click(
        await screen.findByRole("button", { name: "Create text message" }),
      );
      const text = await waitFor(async () => {
        const messages = await retrieveMessages();
        expect(messages).toHaveLength(2);
        return messages[1];
      });
      expect(text).toMatchObject({
        name: "Message",
        payload: { format: "text", delimiter: ",", prefix: "", fields: [] },
      });
      fireEvent.click(screen.getByRole("button", { name: "Create binary message" }));
      await waitFor(async () =>
        expect(await retrieveMessages()).toMatchObject([
          { key: message.key },
          { name: "Message", payload: { format: "binary", fields: [] } },
        ]),
      );
    });
  });

  describe("readFields", () => {
    const client = createTestClient();

    it("should drop the binding to no channel of the old time field", async () => {
      const [clock, stamp] = ["clock", "stamp"].map((name) =>
        icd.jsonFieldZ.parse({
          name,
          pointer: `/${name}`,
          type: "timestamp",
          timeFormat: "unix_ms",
        }),
      );
      const flow = icd.jsonFieldZ.parse({
        name: "flow",
        pointer: "/flow",
        type: "float",
      });
      const message: icd.Message = {
        key: uuid.create(),
        name: "Status",
        payload: { format: "json", fields: [clock, stamp, flow] },
        replies: [],
      };
      const ic = await client.icds.create({
        name: uniqueName("icd"),
        messages: [message],
      });
      // A read that binds only its time field binds it to no channel.
      const config = mqtt.readConfigZ.parse({
        entries: [
          {
            type: "plain",
            key: "s0",
            topic: "plant/oven",
            icd: ic.key,
            messages: [
              {
                message: message.key,
                time: clock.key,
                bindings: [{ field: clock.key }],
              },
            ],
          },
        ],
      });
      const { key } = await client.tasks.create({
        name: uniqueName("tsk"),
        type: "mqtt_read",
        config,
      });
      await renderTaskFormTab(Renderer, { client, taskKey: key });
      reading.fields = [flow.key];
      reading.time = stamp.key;
      fireEvent.click(await screen.findByRole("button", { name: "Read fields" }));
      await waitFor(async () => {
        const { config } = await client.tasks.retrieve({ key, schemas });
        const [read] = config.entries.flatMap((e) =>
          e.type === "plain" ? e.messages : [],
        );
        expect(read.time).toEqual(stamp.key);
        expect(read.bindings.map(({ field }) => field)).toEqual([flow.key]);
      });
    });
  });
});
