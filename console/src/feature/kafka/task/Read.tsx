// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/kafka/task/Task.css";

import { type batch, channel, DisconnectedError, icd, kafka } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { useExclusiveCallback } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { ICD as PICD, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { deep, payload, unique, uuid } from "@synnaxlabs/x";
import {
  type Dispatch,
  type FC,
  type PropsWithChildren,
  type ReactElement,
  type RefObject,
  type SetStateAction,
  useRef,
  useState,
} from "react";

import { Cluster } from "@/feature/kafka/cluster";
import {
  type Addition,
  createRecords,
  type Extension,
  type KindMessage,
  type MessagesOf,
  readsOf,
  sourceKey,
  uniqueName,
} from "@/feature/kafka/task/additions";
import { bind, type ReadBinding, storedOf } from "@/feature/kafka/task/bindings";
import { createDiscoverModal } from "@/feature/kafka/task/Discover";
import { RecordLabel, TopicLabel } from "@/feature/kafka/task/Labels";
import {
  findProblem,
  type Plan,
  planAdd,
  type TopicPick,
  withFields,
} from "@/feature/kafka/task/plan";
import { lastRecord } from "@/feature/kafka/task/scan";
import {
  deployReadConfigZ,
  READ_SCHEMAS,
  READ_TYPE,
  type ReadRecord,
  type ReadSchemas,
  type ReadTopic,
  type StartOffset,
} from "@/feature/kafka/task/types";
import { CSS } from "@/platform/css";
import type { Device as PlatformDevice } from "@/platform/device";
import { Empty } from "@/platform/empty";
import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<ReadSchemas>>();

const ANY_KEY = "Any key";

const topicPath = (topic: string) => root.config.topics[topic];

const recordPath = (topic: string, record: string) => topicPath(topic).records[record];

/** @returns the key of the topic that holds a record, or "" for a removed record. */
const topicOf = (topics: ReadTopic[], record: string): string =>
  topics.find(({ records }) => records.some(({ key }) => key === record))?.key ?? "";

const SELECT_TRIGGER_PROPS = { className: CSS.BE("kafka-select", "trigger") };

const SELECT_DIALOG_PROPS = { className: CSS.BE("kafka-select", "dialog") };

const TEXT_FIELD_CLASS = CSS.BE("kafka-properties", "text");

const TOPIC_INPUT_PROPS = { placeholder: "sensor-readings" } as const;

const useAddDataModal = createDiscoverModal({
  title: "Add data",
  hint: "Select the fields to read. Records that hold the same fields share a message.",
  noun: "field",
  verb: "Read",
});

const GROUP_INPUT_PROPS = { placeholder: "Derived from the task" } as const;

const RECORD_KEY_INPUT_PROPS = { placeholder: ANY_KEY } as const;

const SelectStartOffset = (
  p: Omit<Select.SingleSimpleProps<StartOffset>, "children" | "resourceName">,
) => (
  <Select.Simple<StartOffset>
    {...p}
    resourceName="start offset"
    triggerProps={SELECT_TRIGGER_PROPS}
    dialogProps={SELECT_DIALOG_PROPS}
  >
    <Select.Item itemKey="latest">Latest</Select.Item>
    <Select.Item itemKey="earliest">Earliest</Select.Item>
    <Select.Item itemKey="none">Committed only</Select.Item>
  </Select.Simple>
);

const renderStartOffsetSelect = Component.renderProp(SelectStartOffset);

const Properties = () => (
  <>
    <Cluster.Select />
    <Flex.Box x grow wrap>
      <PForm.TextField
        className={TEXT_FIELD_CLASS}
        path={root.config.group}
        label="Consumer group"
        inputProps={GROUP_INPUT_PROPS}
        grow
      />
      <PForm.Field path={root.config.startOffset} label="Start from">
        {renderStartOffsetSelect}
      </PForm.Field>
    </Flex.Box>
  </>
);

/** @returns the record key, or a stand-in for a record that reads any key. */
const recordLabel = ({ recordKey }: Pick<ReadRecord, "recordKey">): string =>
  recordKey === "" ? ANY_KEY : recordKey;

/**
 * @returns the name of a new message that the records of topic with recordKey read: the
 * topic, then the key when there is one, such as `plant.sensors pump-1`. A topic with
 * no name gives the record label.
 */
const topicMessageName = (topic: string, recordKey: string): string => {
  if (topic.trim() === "") return recordLabel({ recordKey });
  return recordKey === "" ? topic : `${topic} ${recordKey}`;
};

/** The prefix of the names of the channels that deploying creates for a record. */
const recordPrefix = (deviceName: string, topic: string, recordKey: string): string => {
  const prefix = `${channel.escapeInvalidName(deviceName)}_${channel.escapeInvalidName(topic)}`;
  return recordKey === ""
    ? prefix
    : `${prefix}_${channel.escapeInvalidName(recordKey)}`;
};

/** @returns where the cluster stores the channels of the messages of a record. */
const storedSource = (
  topic: string,
  { recordKey, messages }: Pick<ReadRecord, "recordKey" | "messages">,
): ICD.Stored.Source => ({ key: sourceKey(topic, recordKey), messages });

/** @returns the channels that the records of topics bind. */
const writtenChannels = (topics: ReadTopic[]): Set<channel.Key> =>
  ICD.writtenChannels(topics.flatMap(({ records }) => records));

/** @returns the prefix of the channel names of a record, current with its key. */
const usePrefix = (
  deviceName: string,
  topicKey: string,
  path: deep.Path<ReadRecord>,
): string => {
  const topic = PForm.useFieldValue(topicPath(topicKey).name);
  const recordKey = PForm.useFieldValue(path.recordKey);
  return recordPrefix(deviceName, topic, recordKey);
};

const TopicItem = (props: Tree.ItemRenderProps<string>) => {
  const path = topicPath(props.itemKey);
  const name = PForm.useFieldValue(path.name, { optional: true });
  if (name == null) return null;
  return <Task.Views.TreeGroupItem {...props} label={<TopicLabel name={name} />} />;
};

const MISSING_DESCRIPTION =
  "The ICD no longer has this message. Add a message to the record, then remove this one.";

const RecordItem = (props: Tree.ItemRenderProps<string>) => {
  const ctx = PForm.useContext();
  const topic = topicOf(ctx.get(root.config.topics).value, props.itemKey);
  const path = recordPath(topic, props.itemKey);
  const disabled = PForm.useFieldValue(path.disabled, { optional: true });
  const recordKey = PForm.useFieldValue(path.recordKey, { optional: true });
  const icdKey = PForm.useFieldValue(path.icd, { optional: true });
  const messages = PForm.useFieldValue(path.messages, { optional: true });
  if (disabled == null || recordKey == null || icdKey == null) return null;
  return (
    <Task.Views.TreeGroupItem
      {...props}
      label={
        <RecordLabel
          recordKey={recordKey}
          emptyLabel={ANY_KEY}
          icdKey={icdKey}
          message={messages?.[0]?.message}
        />
      }
      off={disabled}
    >
      {messages != null && (
        <ICD.MessageMark
          icdKey={icdKey}
          messages={messages.map(({ message }) => message)}
          missingDescription={() => MISSING_DESCRIPTION}
        />
      )}
      <Task.EnabledCheckbox path={path.disabled} />
    </Task.Views.TreeGroupItem>
  );
};

/** @returns the props that the panels of a message of a record share. */
const useMessageProps = (
  device: kafka.cluster.Cluster,
  topic: string,
  path: deep.Path<ReadRecord>,
  read: number,
): Omit<ICD.MessageSectionsProps, "format"> => {
  const { index, bindings } = PForm.useFieldValue(path.messages[read]);
  const prefix = usePrefix(device.name, topic, path);
  return {
    path,
    read,
    prefix,
    // A new index field keeps the channel of the old one.
    indexChannel: bindings.find(({ field }) => field === index)?.channel ?? 0,
    sourceLabel: "Kafka timestamp",
    missingDescription: MISSING_DESCRIPTION,
  };
};

interface MessagePanelProps {
  /** The key of the topic of the record. */
  topic: string;
  path: deep.Path<ReadRecord>;
  /** The index of the message in the record's reads. */
  read: number;
  format: ICD.FormatForm;
  device: kafka.cluster.Cluster;
}

const MessageSections = ({ device, topic, path, read, format }: MessagePanelProps) => {
  const props = useMessageProps(device, topic, path, read);
  return <ICD.MessageSections {...props} format={format} />;
};

interface MessageDetailsProps extends MessagePanelProps {
  onAddField: () => void;
  bindDisabled: boolean;
}

const MessageDetails = ({
  device,
  topic,
  path,
  read,
  format,
  onAddField,
  bindDisabled,
}: MessageDetailsProps) => {
  const props = useMessageProps(device, topic, path, read);
  return (
    <ICD.MessageDetails
      {...props}
      format={format}
      matchTitle="Values"
      anyLabel="Any value"
      onAddField={onAddField}
      addFieldDisabled={bindDisabled}
    />
  );
};

/**
 * @returns the record keys that the other enabled records of a topic read. A record
 * with no record key reads only the records that none of them read.
 */
const claimedOf = (siblings: readonly ReadRecord[], recordKey: string): string[] =>
  recordKey === ""
    ? siblings.filter((r) => !r.disabled && r.recordKey !== "").map((r) => r.recordKey)
    : [];

/** @returns the note for a sample of topic name that holds no record of the record. */
const emptyMessage = (
  name: string,
  recordKey: string,
  claimed: readonly string[],
): string => {
  if (recordKey !== "") return `Read no record with key ${recordKey} from ${name}.`;
  if (claimed.length === 0) return `Read no records from ${name}.`;
  return `Read no records from ${name} that no other record reads.`;
};

interface LastPayloadProps extends Pick<
  ICD.LastPayloadProps,
  "state" | "payload" | "field"
> {
  /** The name of the topic of the record. */
  name: string;
  recordKey: string;
  /** The record keys that the other records of the topic read. */
  claimed: readonly string[];
}

/** The last payload of a record. */
const LastPayload = ({ name, recordKey, claimed, ...rest }: LastPayloadProps) => (
  <ICD.LastPayload
    {...rest}
    pendingMessage={`Reading ${name}`}
    emptyMessage={emptyMessage(name, recordKey, claimed)}
  />
);

interface FieldDetailsProps extends MessagePanelProps {
  field: ICD.TreeField;
  /** The listen of the record, when it listens. */
  lastPayload?: ICD.LastPayloadState;
}

const FieldDetails = ({ device, topic, lastPayload, ...rest }: FieldDetailsProps) => {
  const prefix = usePrefix(device.name, topic, rest.path);
  const name = PForm.useFieldValue(topicPath(topic).name);
  const recordKey = PForm.useFieldValue(rest.path.recordKey);
  const siblings = PForm.useFieldValue(topicPath(topic).records);
  const message = PForm.useFieldValue(rest.path.messages[rest.read].message);
  const read = PForm.useFieldValue(PICD.formPath.messages[message].payload, {
    optional: true,
    ctx: rest.format,
  });
  return (
    <ICD.FieldDetails {...rest} prefix={prefix}>
      {lastPayload != null && read != null && read.format !== "json" && (
        <LastPayload
          state={lastPayload}
          payload={read}
          field={rest.field.key}
          name={name}
          recordKey={recordKey}
          claimed={claimedOf(siblings, recordKey)}
        />
      )}
    </ICD.FieldDetails>
  );
};

/** The name of a topic. */
const TopicDetails = ({ path }: { path: deep.Path<ReadTopic> }) => (
  <Flex.Box y grow empty className={CSS.BE("details", "form")}>
    <PForm.Sections>
      <PForm.Section title="Topic">
        <PForm.TextField
          path={path.name}
          label="Name"
          padHelpText={false}
          inputProps={TOPIC_INPUT_PROPS}
        />
      </PForm.Section>
    </PForm.Sections>
  </Flex.Box>
);

interface RecordDetailsProps {
  /** The key of the topic of the record. */
  topic: string;
  path: deep.Path<ReadRecord>;
  format: ICD.FormatForm;
  device: kafka.cluster.Cluster;
  /** Adds a field to the message of a record that reads one. */
  onAddField: () => void;
  /** Adds a message to the record, for values that its messages do not cover. */
  onAddMessage: () => void;
  /** Reads a message of an ICD instead of the one message that the record reads. */
  onFormatChange: (icdKey: icd.Key, message: icd.Message) => void;
  /** Makes the record read a new message of the format with no fields. */
  onFormatCreate: (format: payload.Format) => void;
  bindDisabled: boolean;
  /** The listen of the record, when it listens. */
  lastPayload?: ICD.LastPayloadState;
}

/**
 * The record key of a record. A record that reads one message also shows its timestamp,
 * which each message of a record that reads several shows on its own.
 */
const RecordDetails: FC<RecordDetailsProps> = ({
  topic,
  path,
  format,
  device,
  onAddField,
  onAddMessage,
  onFormatChange,
  onFormatCreate,
  bindDisabled,
  lastPayload,
}) => {
  const isPreview = Task.useIsPreview();
  const name = PForm.useFieldValue(topicPath(topic).name);
  const recordKey = PForm.useFieldValue(path.recordKey);
  const siblings = PForm.useFieldValue(topicPath(topic).records);
  const reads = PForm.useFieldValue(path.messages);
  const icdKey = PForm.useFieldValue(path.icd);
  const read = PForm.useFieldValue(
    PICD.formPath.messages[reads.length === 1 ? reads[0].message : ""].payload,
    { optional: true, ctx: format },
  );
  const encoding = read?.format;
  return (
    <Flex.Box y grow empty className={CSS.BE("details", "form")}>
      <PForm.Sections>
        <PForm.Section
          title="Record"
          actions={
            !isPreview && (
              <>
                {encoding != null && (
                  <ICD.AddField onClick={onAddField} disabled={bindDisabled} />
                )}
                <Button.Button variant="text" size="small" onClick={onAddMessage}>
                  <Icon.Add />
                  Add message
                </Button.Button>
              </>
            )
          }
        >
          <PForm.TextField
            path={path.recordKey}
            label="Record key"
            padHelpText={false}
            inputProps={RECORD_KEY_INPUT_PROPS}
          />
          {reads.length === 1 && (
            <ICD.MessageFormatField
              icdKey={icdKey}
              message={reads[0].message}
              onChange={onFormatChange}
              formats={payload.FORMATS}
              onCreate={onFormatCreate}
              disabled={bindDisabled}
              preview={isPreview}
            />
          )}
        </PForm.Section>
        {lastPayload != null && read != null && read.format !== "json" && (
          <LastPayload
            state={lastPayload}
            payload={read}
            name={name}
            recordKey={recordKey}
            claimed={claimedOf(siblings, recordKey)}
          />
        )}
        {reads.length === 1 && (
          <MessageSections
            topic={topic}
            path={path}
            read={0}
            format={format}
            device={device}
          />
        )}
      </PForm.Sections>
    </Flex.Box>
  );
};

const NO_HOLDERS: icd.ICD[] = [];

/** @returns the ICD of holders with the given key. */
const holderOf = (holders: icd.ICD[], key: icd.Key): icd.ICD => {
  const holder = holders.find((h) => h.key === key);
  if (holder == null) throw new Error(`The form of ICD ${key} is not open`);
  return holder;
};

/**
 * Puts the new messages of added in an ICD that holds held, then the fields that each
 * reused message gains.
 * @returns each addition as its records read it: null when held lacks its reused
 * message, and with the keys of ICD.boundKey.
 */
const writeAdditions = (
  to: ICD.Inserter,
  held: icd.Message[],
  added: Addition[],
): (Addition | null)[] => {
  let after = held.at(-1)?.key;
  for (const { message, reused } of added) {
    if (reused === true) continue;
    to.insert(PICD.formPath.messages, message, after);
    after = message.key;
  }
  const messages = new Map(held.map((m) => [m.key, m]));
  return added.map((addition) => {
    const { message, reused, appended = [], index, fields } = addition;
    if (reused !== true) return addition;
    const prior = messages.get(message.key);
    if (prior == null) return null;
    const placed = ICD.appendFields(to, prior, appended);
    const now = withFields(prior, placed);
    messages.set(message.key, now);
    if (placed.length === appended.length) return addition;
    const bound = (key: icd.FieldKey) =>
      ICD.boundKey(ICD.jsonFields(now), appended, index, key);
    return {
      ...addition,
      appended: placed,
      index: index == null ? undefined : bound(index),
      fields: fields.flatMap((key) => bound(key) ?? []),
    };
  });
};

interface RecordsProps {
  device: kafka.cluster.Cluster;
  /** The key of each selected tree item. */
  selected: string[];
  onSelect: Dispatch<SetStateAction<string[]>>;
  expanded: string[];
  onExpand: Dispatch<SetStateAction<string[]>>;
  /** The key of each message that the task made. */
  made: RefObject<Set<string>>;
}

/** The topics of the task as a tree, beside the details of the selected item. */
const Records: FC<RecordsProps> = ({
  device,
  selected,
  onSelect,
  expanded,
  onExpand,
  made,
}) => {
  const client = PSynnax.use();
  const ctx = PForm.useContext();
  const handleError = Status.useErrorHandler();
  const formats = ICD.useFormats();
  const topics = PForm.useFieldValue(root.config.topics);
  const records = topics.flatMap((t) => t.records);
  const stored = storedOf(device);
  const { dataTypes, bindDisabled } = ICD.Stored.useDataTypes(stored);
  const pathOf = (record: string) =>
    recordPath(topicOf(ctx.get(root.config.topics).value, record), record);
  const {
    tree,
    handleSelect,
    contextMenu,
    renderItem,
    current,
    currentGroup,
    addField,
    addMessage,
    setMessage,
    setNewMessage,
  } = ICD.Tree.use({
    groups: {
      path: root.config.topics,
      sourcesOf: (topic) => topicPath(topic).records,
      Item: TopicItem,
    },
    sourceOf: (r) => r,
    pathOf,
    SourceItem: RecordItem,
    missingDescription: () => MISSING_DESCRIPTION,
    // Starting reuses the channel that the cluster stores for the field's pointer,
    // unless a record reads it, disabled ones too. A record that reads one message also
    // reuses the channels of its earlier messages, so a new message format keeps its
    // channels.
    bindDisabled,
    bindingOf: (key, read, field) => {
      const all = ctx.get(root.config.topics).value;
      const topic = ctx.get(topicPath(topicOf(all, key))).value.name;
      const rec = ctx.get(pathOf(key)).value;
      const { message } = rec.messages[read];
      const channels =
        rec.messages.length === 1
          ? ICD.Stored.channels(stored, storedSource(topic, rec), message)
          : (ICD.Stored.of(stored, storedSource(topic, rec), read)?.channels ?? {});
      return ICD.Stored.bindingsOf(
        channels,
        [field],
        writtenChannels(all),
        dataTypes,
      )[0];
    },
    messageName: (key, held) => {
      const all = ctx.get(root.config.topics).value;
      const topic = ctx.get(topicPath(topicOf(all, key))).value.name;
      const rec = ctx.get(pathOf(key)).value;
      return uniqueName(
        `${topicMessageName(topic, rec.recordKey)} ${rec.messages.length + 1}`,
        held,
      );
    },
    made,
    selected,
    onSelect,
    expanded,
    onExpand,
  });

  const addData = useAddDataModal();
  const label = (recordKey: string) => recordLabel({ recordKey });

  /**
   * Adds records to the topic named name, or adds that topic with the records in one
   * change when the task has none.
   * @returns the key of the topic.
   */
  const pushRecords = (name: string, added: ReadRecord[]): string => {
    const held = ctx.get(root.config.topics).value.find((t) => t.name === name);
    if (held != null) {
      PForm.fieldListUtils(ctx, topicPath(held.key).records).push(added);
      return held.key;
    }
    const topic = kafka.readTopicZ.parse({ name, records: added });
    PForm.fieldListUtils(ctx, root.config.topics).push(topic);
    return topic.key;
  };

  /**
   * Saves the add in one batch: its new enumerations, a new ICD named after the device
   * for the new messages that no ICD takes, and the additions to each ICD of holders.
   * @param holders - ICDs that no form opens.
   * @returns the key of the new ICD, or undefined when the add needs none.
   */
  const savePlan = async (
    { enumerations, additions }: Plan,
    holders: icd.ICD[],
  ): Promise<icd.Key | undefined> => {
    if (client == null) throw new DisconnectedError();
    const all = [...additions.values()].flat();
    const homeless = all.filter(({ icd: k }) => k == null);
    const created =
      homeless.length === 0 || ICD.mostRead(records) != null
        ? undefined
        : uuid.create();
    const requests: batch.Request[] = [];
    if (enumerations.length > 0)
      requests.push(client.enumerations.createRequest(enumerations));
    if (created != null) {
      const messages = homeless.map(({ message }) => message);
      requests.push(
        client.icds.createRequest({ key: created, name: device.name, messages }),
      );
    }
    for (const holder of holders) {
      const added = all.filter(({ icd: k }) => k === holder.key);
      if (added.length === 0) continue;
      const actions: icd.Action[] = [];
      writeAdditions(ICD.actionInserter(actions), holder.messages, added);
      requests.push(client.icds.dispatchRequest(holder.key, actions));
    }
    if (requests.length > 0) await client.batch.send(requests);
    return created;
  };

  /**
   * Puts each new message in the ICD of its addition, else in the ICD that the most
   * records read, else in created. Then it adds the records that read them to their
   * topics.
   * @param additions - The additions of each topic, by topic name.
   * @param created - The ICD that savePlan made for the additions, if any.
   */
  const addRecords = (
    additions: Map<string, Addition[]>,
    holders: icd.ICD[],
    created?: icd.Key,
  ) => {
    const home = ICD.mostRead(records);
    const all = [...additions.values()].flat();
    const addedIn = (target?: icd.Key): Addition[] =>
      all.filter(({ icd: k }) => (k ?? home) === target);
    const targets = unique.unique(all.map(({ icd: k }) => k ?? home));
    const dispatched = new Set(holders.map(({ key }) => key));
    // The form can change while the add saves, so each record reads what it holds now.
    const written = new Map<Addition, Addition | null>();
    for (const target of targets) {
      if (target == null || dispatched.has(target)) continue;
      const format = ICD.formatOf(formats, target);
      const targeted = addedIn(target);
      format.batch(() =>
        writeAdditions(format, format.value().messages, targeted).forEach((a, i) =>
          written.set(targeted[i], a),
        ),
      );
    }
    for (const { message, reused } of all)
      if (reused !== true) made.current.add(message.key);
    const readable = (a: Addition[]): Addition[] =>
      a.flatMap((addition) => {
        const read = written.has(addition) ? written.get(addition) : addition;
        return read == null ? [] : [read];
      });
    const added = [...additions]
      .map(
        ([topic, a]) => [topic, createRecords(readable(a), home ?? created)] as const,
      )
      .filter(([, recs]) => recs.length > 0);
    if (added.length === 0) return;
    const keys = added.map(([topic, recs]) => pushRecords(topic, recs));
    const [[, [{ key: shown }]]] = added;
    onSelect([shown]);
    onExpand((prev) => unique.unique([...prev, ...keys, shown]));
  };

  /** @returns the name of the topic of the selected item, or of the only topic. */
  const selectedTopic = (): string => {
    let key = currentGroup;
    if (key == null && current != null) key = topicOf(topics, current.source);
    if (key == null && topics.length === 1) key = topics[0].key;
    return topics.find((t) => t.key === key)?.name ?? "";
  };

  /** @returns the records of the topic named name. */
  const topicRecords = (name: string): ReadRecord[] =>
    topics.find((t) => t.name === name)?.records ?? [];

  /** @returns the messages of each ICD that a form opens, or that holders holds. */
  const messagesIn =
    (holders: icd.ICD[]): MessagesOf =>
    (icdKey) =>
      formats.get(icdKey)?.value().messages ?? holderOf(holders, icdKey).messages;

  const messagesOf = messagesIn(NO_HOLDERS);

  /**
   * Puts new fields in held messages, and messages for new kinds in the ICDs of
   * records. Then it reads them on those records. A field whose pointer its message
   * holds now is not put or bound, and a message that is gone gains no field or read.
   */
  const extend = (extensions: Extension[], kinds: KindMessage[]) =>
    ctx.batch(() => {
      for (const { icd: icdKey, message, read, records: keys } of kinds) {
        const format = ICD.formatOf(formats, icdKey);
        format.insert(
          PICD.formPath.messages,
          message,
          format.value().messages.at(-1)?.key,
        );
        made.current.add(message.key);
        for (const key of keys) {
          const path = pathOf(key).messages;
          ctx.set(path, [...ctx.get(path).value, read]);
        }
      }
      for (const { icd: icdKey, message, fields, bindings, reads } of extensions) {
        const format = ICD.formatOf(formats, icdKey);
        // The form can change while the add saves, so the add reads the message again.
        const held = ICD.heldMessage(formats, icdKey, message);
        if (held == null) continue;
        const appended: icd.JSONField[] = [];
        format.batch(() => appended.push(...ICD.appendFields(format, held, fields)));
        const now = [...ICD.jsonFields(held), ...appended];
        const bound = (key: icd.FieldKey, index?: icd.FieldKey) =>
          ICD.boundKey(now, fields, index, key);
        for (const { record, read, fields: keys } of bindings) {
          const path = pathOf(record).messages[read].bindings;
          ctx.set(path, [
            ...ctx.get(path).value,
            ...keys.flatMap((key) => {
              const field = bound(key);
              return field == null ? [] : [icd.readBindingZ.parse({ field })];
            }),
          ]);
        }
        for (const { record, read } of reads) {
          const path = pathOf(record).messages;
          const { index } = read;
          ctx.set(path, [
            ...ctx.get(path).value,
            {
              ...read,
              index: index == null ? undefined : bound(index, index),
              bindings: read.bindings.flatMap((binding) => {
                const field = bound(binding.field, index);
                return field == null ? [] : [{ ...binding, field }];
              }),
            },
          ]);
        }
      }
    });

  /**
   * @returns what an add of the picks of topics, and of an empty record of record,
   * puts in the ICDs and the task.
   */
  const plan = (
    picked: TopicPick[],
    holders: icd.ICD[] = NO_HOLDERS,
    record: string | null = null,
  ): Plan =>
    planAdd({
      topics: picked,
      record,
      recordsOf: topicRecords,
      messagesOf: messagesIn(holders),
      home: ICD.mostRead(records),
      nameOf: topicMessageName,
      icdName: (key) =>
        key == null
          ? device.name
          : (formats.get(key)?.value().name ?? holderOf(holders, key).name),
    });

  /** Adds the fields that the user picks from topics, and any empty record. */
  const add = async () => {
    const result = await addData({
      device,
      topic: selectedTopic(),
      topics: topics.map(({ name }) => name),
      reads: (name) => readsOf(topicRecords(name), messagesOf),
      label,
      formats,
      home: ICD.mostRead(records),
      plan,
    });
    if (result == null) return;
    const planned = plan(result.topics, result.holders, result.record);
    // The dialog closes only when every Default input spells a default.
    const problem = findProblem(planned);
    if (problem != null)
      throw new Error(
        `The default of ${problem.pointer} in ${problem.topic} is invalid: ${problem.message}`,
      );
    const { extensions, kinds, additions } = planned;
    // The batch is the last step that can fail, so a failed add leaves each found ICD
    // as it was.
    const created = await savePlan(planned, result.holders);
    extend(extensions, kinds);
    if (additions.size === 0) return;
    addRecords(additions, result.holders, created);
  };

  // Adds run one at a time, so a second click cannot make a second ICD.
  const addExclusive = useExclusiveCallback(add);
  const handleAdd = () => handleError(addExclusive, "Failed to add data");
  const isPreview = Task.useIsPreview();

  const rec =
    current == null ? undefined : records.find(({ key }) => key === current.source);
  const topic = rec == null ? "" : topicOf(topics, rec.key);
  const format = rec == null ? undefined : formats.get(rec.icd);
  // The record and field panes of a record that reads one message share one listen.
  const single = rec != null && rec.messages.length === 1 ? rec : undefined;
  const singleFormat = PForm.useFieldValue(
    PICD.formPath.messages[single?.messages[0].message ?? ""].payload.format,
    { optional: true, ctx: format },
  );
  const recordTopic = topics.find(({ key }) => key === topic);
  const name = recordTopic?.name ?? "";
  const listened =
    single != null && name !== "" && singleFormat != null && singleFormat !== "json";
  const recordKey = single?.recordKey ?? "";
  const claimed = claimedOf(recordTopic?.records ?? [], recordKey);
  let source = "";
  if (listened) source = recordKey === "" ? name : `${name}, key ${recordKey}`;
  const lastPayloadState = ICD.useLastPayload({
    // A sibling that claims or frees a key changes the records this one reads.
    key: [device.key, single?.key ?? "", ...claimed].join("/"),
    source,
    sample: (client) => lastRecord(client, device, name, recordKey, claimed),
  });
  const lastPayload = listened ? lastPayloadState : undefined;
  let details = null;
  let title = null;
  let detailsPath: deep.Target<unknown> | null = null;
  if (currentGroup != null) {
    detailsPath = topicPath(currentGroup);
    title = (
      <TopicLabel name={topics.find((t) => t.key === currentGroup)?.name ?? ""} />
    );
    details = <TopicDetails key={currentGroup} path={topicPath(currentGroup)} />;
  } else if (rec != null && format != null && current?.kind === "field") {
    const read = recordPath(topic, rec.key).messages[current.read];
    const i = rec.messages[current.read].bindings.findIndex(
      ({ field }) => field === current.field.key,
    );
    detailsPath = i < 0 ? read : read.bindings[i];
    title = (
      <Text.Text level="p" weight={500} overflow="fade">
        {current.field.name}
      </Text.Text>
    );
    details = (
      <FieldDetails
        key={selected[0]}
        topic={topic}
        path={recordPath(topic, rec.key)}
        read={current.read}
        field={current.field}
        format={format}
        device={device}
        lastPayload={lastPayload}
      />
    );
  } else if (rec != null && format != null && current?.kind === "message") {
    detailsPath = recordPath(topic, rec.key).messages[current.read];
    title = <ICD.MessageLabel path={recordPath(topic, rec.key)} read={current.read} />;
    details = (
      <MessageDetails
        key={selected[0]}
        topic={topic}
        path={recordPath(topic, rec.key)}
        read={current.read}
        format={format}
        device={device}
        onAddField={() => addField(rec.key, current.read)}
        bindDisabled={bindDisabled}
      />
    );
  } else if (rec != null) {
    detailsPath = recordPath(topic, rec.key);
    title = (
      <RecordLabel
        recordKey={rec.recordKey}
        emptyLabel={ANY_KEY}
        icdKey={rec.icd}
        message={rec.messages[0]?.message}
      />
    );
    if (format != null)
      details = (
        <RecordDetails
          key={rec.key}
          topic={topic}
          path={recordPath(topic, rec.key)}
          format={format}
          device={device}
          onAddField={() => addField(rec.key, 0)}
          onAddMessage={() => addMessage(rec.key)}
          onFormatChange={(icdKey, message) => setMessage(rec.key, icdKey, message)}
          onFormatCreate={(format) => setNewMessage(rec.key, format)}
          bindDisabled={bindDisabled}
          lastPayload={lastPayload}
        />
      );
  }
  return (
    <Task.Views.Panes
      listTitle="Topics"
      list={
        <Task.Views.TreeList
          {...tree}
          onSelect={handleSelect}
          menu={contextMenu}
          emptyMessage="No topics"
          addLabel="Add data"
          onAdd={handleAdd}
        >
          {renderItem}
        </Task.Views.TreeList>
      }
      detailsPath={detailsPath}
      title={title ?? undefined}
    >
      {details ?? (
        <Empty.Action
          grow
          message="No entry selected"
          action={isPreview ? undefined : "Add data"}
          onClick={handleAdd}
        />
      )}
    </Task.Views.Panes>
  );
};

/** A message that a record of a topic reads. */
interface BoundMessage extends ICD.BoundMessage<ReadRecord> {
  topic: ReadTopic;
}

/** @returns the key of the stored channels of a message. */
const storedKeyOf = ({ topic, source, read }: BoundMessage): string =>
  ICD.Stored.key(
    sourceKey(topic.name, source.recordKey),
    source.messages[read].message,
  );

/** @returns the prefix of the names of the channels that a message creates. */
const prefixOf = (deviceName: string, { topic, source }: BoundMessage) =>
  recordPrefix(deviceName, topic.name, source.recordKey);

/**
 * Plans the channels of each message, in deploy order with one planner. A message plans
 * with the channels that earlier ones keep added to written, so it leaves a stored
 * channel that another binding writes.
 */
const planRead = (
  planner: Task.Planner,
  cluster: Pick<kafka.cluster.Cluster, "name" | "reads">,
  bound: BoundMessage[],
  written: Set<channel.Key>,
): ICD.MessagePlan[] => {
  const stored = storedOf(cluster);
  return ICD.planMessages(
    planner,
    bound,
    written,
    (b) => prefixOf(cluster.name, b),
    (b) => stored[storedKeyOf(b)],
  );
};

interface PlansProps extends PropsWithChildren {
  device: kafka.cluster.Cluster;
}

/**
 * Plans the channels of every message that the task reads, together and as deploying
 * plans them, for the tree and the panes.
 */
const Plans = ({ device, children }: PlansProps): ReactElement => {
  const topics = PForm.useFieldValue(root.config.topics);
  const messages = ICD.useMessages();
  const bound = topics.flatMap((topic) =>
    topic.records
      .filter(({ disabled }) => !disabled)
      .flatMap((source) =>
        source.messages.flatMap((read, r): BoundMessage[] => {
          const message = ICD.messageOf(messages, source, r);
          if (message == null) return [];
          const fields = ICD.readFields<ICD.Field>(message.payload.fields, read);
          return [{ topic, source, read: r, message, fields }];
        }),
      ),
  );
  const stored = storedOf(device);
  const sources = bound.map((b) => ({
    key: b.source.key,
    position: b.read,
    read: b.source.messages[b.read],
    message: b.message,
    prefix: prefixOf(device.name, b),
    props: stored[storedKeyOf(b)],
  }));
  const plans = Task.useChannelPlans(sources, (planner) =>
    planRead(planner, device, bound, writtenChannels(topics)),
  );
  const reads = bound.map(({ topic, source, read }, i): ICD.PlannedRead => ({
    path: recordPath(topic.key, source.key),
    read,
    plan: plans[i],
  }));
  return <ICD.Plans plans={reads}>{children}</ICD.Plans>;
};

const Content = ({
  device,
}: PlatformDevice.TaskFormContentProps<kafka.cluster.Cluster>) => {
  const topics = PForm.useFieldValue(root.config.topics);
  const records = topics.flatMap((t) => t.records);
  // The tree selects its first item, a topic, when nothing is selected.
  const [selected, setSelected] = useState<string[]>(() =>
    records.length === 0 ? [] : [records[0].key],
  );
  const [expanded, setExpanded] = useState<string[]>(() => [
    ...topics.map(({ key }) => key),
    ...ICD.Tree.initialExpanded(records),
  ]);
  const made = useRef(new Set<string>());
  const body = (
    <Plans device={device}>
      <Records
        device={device}
        selected={selected}
        onSelect={setSelected}
        expanded={expanded}
        onExpand={setExpanded}
        made={made}
      />
      {topics.flatMap((topic) =>
        topic.records.flatMap(({ key, messages }) =>
          messages.map(({ message }, read) => (
            <ICD.SuitRead
              key={`${key}/${message}`}
              path={recordPath(topic.key, key)}
              read={read}
            />
          )),
        ),
      )}
    </Plans>
  );
  return <ICD.WithFormats icdKeys={records.map((r) => r.icd)}>{body}</ICD.WithFormats>;
};

const Form = Cluster.wrapTaskForm(Content);

/** @returns the channel of each field with a pointer that a message binds. */
const readBindings = ({ topic, source, read, fields }: BoundMessage): ReadBinding[] => {
  const { message, bindings } = source.messages[read];
  return bindings.flatMap(({ field, channel }) => {
    const f = fields.find(({ key }) => key === field);
    if (channel === 0 || f == null || !("pointer" in f)) return [];
    return [
      {
        topic: topic.name,
        recordKey: source.recordKey,
        message,
        pointer: f.pointer,
        channel,
      },
    ];
  });
};

/**
 * Gives each field that an enabled record reads a channel, binds it, and stores the
 * bindings on the cluster.
 */
const onConfigure: Task.OnConfigure<ReadSchemas["config"]> = async (client, config) => {
  if (config.device == null) throw new Error("Select a cluster for the task");
  const cluster = await client.kafka.clusters.retrieve({ key: config.device });
  const enabled = config.topics.flatMap((topic) =>
    topic.records.filter(({ disabled }) => !disabled).map((rec) => ({ topic, rec })),
  );
  const messages = await ICD.retrieveMessages(
    client,
    enabled.map(({ rec }) => rec.icd),
  );
  // Every format is checked before any channel is created.
  const bound = enabled.flatMap(({ topic, rec }) =>
    rec.messages.map((_, read): BoundMessage => ({
      ...ICD.boundMessage(
        messages,
        rec,
        read,
        `record ${recordLabel(rec)} in topic ${topic.name}`,
      ),
      topic,
    })),
  );
  // A deploy that fails partway keeps the channels it made for the next one.
  try {
    const plans = await Task.planChannels(client, (planner) =>
      planRead(planner, cluster, bound, writtenChannels(config.topics)),
    );
    for (const [i, b] of bound.entries()) await ICD.applyMessage(client, b, plans[i]);
  } finally {
    await bind(client, cluster, bound.flatMap(readBindings));
  }
  return [config, cluster.rack];
};

export const Read = Task.wrapForm({
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  type: READ_TYPE,
  onConfigure,
});
