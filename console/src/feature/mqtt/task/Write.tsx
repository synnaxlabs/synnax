// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/mqtt/task/Form.css";

import { type channel, DisconnectedError, type icd, mqtt } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { useExclusiveCallback } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { ICD as PICD, Synnax } from "@synnaxlabs/pluto";
import { deep, id, payload, unique } from "@synnaxlabs/x";
import {
  type Dispatch,
  type FC,
  type ReactElement,
  type SetStateAction,
  useRef,
  useState,
} from "react";

import { Broker } from "@/feature/mqtt/broker";
import type { Format, Kind } from "@/feature/mqtt/task/discover/Discover";
import { createDiscoverModal } from "@/feature/mqtt/task/discover/modal";
import { formatOf, type TopicPick } from "@/feature/mqtt/task/discover/Topics";
import { EntryItem, EntryLabel } from "@/feature/mqtt/task/EntryLabel";
import type { Leaf } from "@/feature/mqtt/task/leaves";
import { QoSField } from "@/feature/mqtt/task/QoSField";
import { toSparkplugDataType } from "@/feature/mqtt/task/sparkplug";
import { SparkplugTagFields } from "@/feature/mqtt/task/SparkplugTagFields";
import { SparkplugTypeField } from "@/feature/mqtt/task/SparkplugTypeField";
import {
  deployWriteConfigZ,
  type HeldEntry,
  type PlainWriteTarget,
  type SparkplugTag,
  type SparkplugWriteTarget,
  WRITE_SCHEMAS,
  type WriteSchemas,
  type WriteTarget,
} from "@/feature/mqtt/task/types";
import { CSS } from "@/platform/css";
import type { Device } from "@/platform/device";
import { Empty } from "@/platform/empty";
import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<WriteSchemas>>();

const Properties = () => (
  <>
    <Broker.Select />
    <Task.FolderField />
  </>
);

const NO_COMMAND: mqtt.WriteCommand = { type: "none" };

/** @returns the command that creates a channel of the name, or of the default one. */
const createCommand = (name: string): mqtt.WriteCommand =>
  name === "" ? NO_COMMAND : { type: "create", name };

/** @returns the channel of a command, with the name that deploying gives a new one. */
const channelOf = (command: mqtt.WriteCommand) => ({
  channel: command.type === "channel" ? command.channel : 0,
  name: command.type === "create" ? command.name : "",
});

const plainPath = (key: string) =>
  deep.variant(root.config.targets[key], "type", "plain");

const TargetItem = (props: Tree.ItemRenderProps<string>) => (
  <EntryItem
    {...props}
    path={root.config.targets[props.itemKey]}
    channel={
      deep.variant(
        deep.variant(root.config.targets[props.itemKey], "type", "sparkplug").command,
        "type",
        "channel",
      ).channel
    }
  />
);

interface PaneProps<T> {
  path: deep.Path<T>;
}

const SparkplugTargetPane = ({ path }: PaneProps<SparkplugWriteTarget>) => {
  const target = PForm.useFieldValue(path);
  const { set } = PForm.useContext();
  const { command } = target;
  const channelPath = deep.variant(path.command, "type", "channel").channel;
  const handleNameChange = (next: string) => set(path.command, createCommand(next));
  const handlePick = (key: channel.Key) =>
    set(path.command, key === 0 ? NO_COMMAND : { type: "channel", channel: key });
  return (
    <PForm.Sections>
      <PForm.Section title="Tag">
        <SparkplugTagFields path={path} />
      </PForm.Section>
      <PForm.Section title="Channel">
        <PForm.Field path={path.command} label="Channel" padHelpText={false}>
          {({ preview }) => (
            <Task.ChannelSelect
              path={channelPath}
              onPick={handlePick}
              preview={preview}
              full="x"
              shared
            />
          )}
        </PForm.Field>
        {command.type === "channel" ? (
          <Task.ChannelNameField
            label="Name"
            channel={command.channel}
            path={channelPath}
            skipped={target.disabled}
          />
        ) : (
          <Task.NewChannelNameField
            path={channelPath}
            namePath={deep.variant(path.command, "type", "create").name}
            value={channelOf(command).name}
            onChange={handleNameChange}
          />
        )}
        <SparkplugTypeField
          path={path.tagType}
          label="Sparkplug B type"
          padHelpText={false}
        />
      </PForm.Section>
    </PForm.Sections>
  );
};

interface PlainTargetPaneProps {
  path: deep.Path<PlainWriteTarget>;
  onAddField: () => void;
  /** The key of each message that this form created. */
  created: icd.MessageKey[];
}

const PlainTargetPane = ({
  path,
  onAddField,
  created,
}: PlainTargetPaneProps): ReactElement => {
  const { set, get } = PForm.useContext();
  const isPreview = Task.useIsPreview();
  const formats = ICD.useFormats();
  const target = PForm.useFieldValue(path);
  const message = ICD.useMessage(target.icd, target.message.message);
  const pick = ICD.Write.usePick();
  const handleFormatChange = (icdKey: icd.Key, picked: icd.Message) =>
    pick(target, icdKey, picked, (sent) =>
      set(path, { ...target, icd: icdKey, message: sent }),
    );
  // A message that this form created and no other target sends follows its topic while
  // it keeps the name that the topic gave it.
  const follow = (topic: string) => {
    const key = target.message.message;
    if (!created.includes(key)) return;
    const shared = get(root.config.targets).value.some(
      (t) => t.key !== target.key && t.type === "plain" && t.message.message === key,
    );
    if (shared) return;
    const format = ICD.formatOf(formats, target.icd);
    const { messages } = format.value();
    const message = messages.find((m) => m.key === key);
    if (message == null || !ICD.namedBy(message.name, target.topic)) return;
    format.set(
      PICD.formPath.messages[key].name,
      ICD.messageName(
        topic,
        messages.filter((m) => m.key !== key),
      ),
    );
  };
  return (
    <PForm.Sections>
      <PForm.Section title="Publish">
        <PForm.TextField
          path={path.topic}
          label="Topic"
          padHelpText={false}
          onChange={follow}
        />
        <QoSField path={path.qos} />
        <PForm.CheckboxField path={path.retained} label="Retain" padHelpText={false} />
      </PForm.Section>
      <PForm.Section
        title="Message"
        actions={<ICD.AddField onClick={onAddField} disabled={message == null} />}
      >
        <ICD.MessageFormatField
          icdKey={target.icd}
          message={target.message.message}
          onChange={handleFormatChange}
          formats={payload.FORMATS}
          preview={isPreview}
        />
        <ICD.MessageError message={message} written />
        <ICD.Write.ChannelError path={path.message} message={message} />
      </PForm.Section>
    </PForm.Sections>
  );
};

interface TargetPaneProps
  extends
    PaneProps<WriteTarget>,
    Pick<PlainTargetPaneProps, "onAddField" | "created"> {}

const TargetPane: FC<TargetPaneProps> = ({ path, onAddField, created }) => {
  const type = PForm.useFieldValue(path.type);
  return (
    <Flex.Box y grow empty className={CSS.BE("details", "form")}>
      {type === "plain" ? (
        <PlainTargetPane
          path={deep.variant(path, "type", "plain")}
          onAddField={onAddField}
          created={created}
        />
      ) : (
        <SparkplugTargetPane path={deep.variant(path, "type", "sparkplug")} />
      )}
    </Flex.Box>
  );
};

const createSparkplugTarget = (tag?: SparkplugTag): SparkplugWriteTarget => {
  const target = mqtt.sparkplugWriteTargetZ.parse({ type: "sparkplug" });
  if (tag == null) return target;
  const { dataType, ...tagID } = tag;
  return { ...target, ...tagID, tagType: toSparkplugDataType(dataType) };
};

const createPlainTarget = (
  topic: string,
  icdKey: icd.Key,
  message: icd.WriteMessage,
): PlainWriteTarget =>
  mqtt.plainWriteTargetZ.parse({ type: "plain", topic, icd: icdKey, message });

/** A topic to write, and the message format of its target. */
interface Draft {
  type: "plain";
  topic: string;
  /** The fields that the topic sends, as the task infers them, with no format. */
  fields: icd.JSONField[];
  /** The message that the target sends, when the dialog picked one. */
  format: Format | null;
  /** The held message that the target sends. Absent, it sends a new message. */
  fit?: ICD.Reuse.HeldFit;
}

/** What the discovery dialog adds: topics to write and Sparkplug B tags. */
type Addition = Draft | SparkplugWriteTarget;

const isDraft = (addition: Addition): addition is Draft => addition.type === "plain";

const createDraft = (
  topic: string,
  leaves: Leaf[],
  format: Format | null,
  fit?: ICD.Reuse.HeldFit,
): Draft => ({
  type: "plain",
  topic,
  fields: format == null ? ICD.createFields(leaves) : [],
  format,
  fit,
});

/** @returns the picked leaves of the shape that sets the format of a topic. */
const formatLeaves = (pick: TopicPick): Leaf[] => {
  const format = formatOf(pick);
  if (format == null) return [];
  return format.shape.leaves.filter(({ pointer }) => format.pointers.has(pointer));
};

const DISCOVER_KIND: Kind<Addition> = {
  title: "Add targets",
  hint: "Select the topics to write. Each one becomes a target.",
  tagHint: "Select the tags to write. Each one becomes a target.",
  unlistedHint: "Command topics often do not show here.",
  noun: "target",
  whole: true,
  formatPickable: true,
  create: ({ topics, tags, format, held }) => [
    ...[...topics].map(([topic, pick]) =>
      createDraft(topic, formatLeaves(pick), format, held.get(topic)),
    ),
    ...[...tags.values()].map((t) => createSparkplugTarget(t)),
  ],
  createTopic: (topic, { format }) => createDraft(topic, [], format),
  createTag: () => createSparkplugTarget(),
};

const heldEntry = (target: WriteTarget): HeldEntry =>
  target.type === "plain"
    ? { type: "plain", topic: target.topic, icd: target.icd, messages: [] }
    : target;

const useDiscoverModal = createDiscoverModal(DISCOVER_KIND);

interface TargetsProps {
  device: mqtt.broker.Broker;
  selected: string[];
  onSelect: Dispatch<SetStateAction<string[]>>;
  expanded: string[];
  onExpand: Dispatch<SetStateAction<string[]>>;
  created: icd.MessageKey[];
  onCreate: Dispatch<SetStateAction<icd.MessageKey[]>>;
}

/** The targets of the task as a tree, beside the details of the selected item. */
const Targets = ({
  device,
  selected,
  onSelect,
  expanded,
  onExpand,
  created,
  onCreate,
}: TargetsProps) => {
  const client = Synnax.use();
  const ctx = PForm.useContext();
  const handleError = Status.useErrorHandler();
  const formats = ICD.useFormats();
  const inheritFolder = Task.useInheritFolder();
  const list = PForm.useFieldListUtils(root.config.targets);
  const targets = PForm.useFieldValue(root.config.targets);
  const plain = targets.filter((t) => t.type === "plain");
  const newMessageDisabledReason = ICD.useAddDisabledReason(plain);
  const discover = useDiscoverModal();
  const treeRef = useRef<HTMLDivElement>(null);
  const messageOf = (target: WriteTarget): ICD.Write.TargetMessage | null => {
    if (target.type !== "plain") return null;
    return {
      icd: target.icd,
      message: target.message.message,
      path: plainPath(target.key).message,
    };
  };
  /** @returns added on a new command channel in the folder of copied. */
  const inFolderOf = (
    added: SparkplugWriteTarget,
    copied?: ReturnType<typeof channelOf>,
  ): SparkplugWriteTarget => {
    const { name } = inheritFolder({ channel: 0, name: "" }, copied);
    return { ...added, command: createCommand(name) };
  };
  const duplicate = (target: WriteTarget): WriteTarget => {
    const copy = { ...target, key: id.create() };
    return copy.type === "plain" ? copy : inFolderOf(copy, channelOf(copy.command));
  };
  const targetMove = (key: string): ICD.Move => {
    const path = deep.variant(root.config.targets[key], "type", "sparkplug").command;
    return {
      channels: [channelOf(ctx.get(path).value).channel],
      onRename: (inFolder) => {
        const { channel, name } = channelOf(ctx.get(path).value);
        if (channel === 0) ctx.set(path, createCommand(inFolder(name)));
      },
    };
  };
  const { tree, handleSelect, contextMenu, renderItem, pane, current } =
    ICD.Write.useTree({
      path: root.config.targets,
      messageOf,
      TargetItem,
      targetPane: (target, onAddField) => ({
        path: root.config.targets[target.key],
        title: <EntryLabel path={root.config.targets[target.key]} />,
        details: (
          <TargetPane
            key={target.key}
            path={root.config.targets[target.key]}
            created={created}
            onAddField={onAddField}
          />
        ),
      }),
      duplicate,
      targetMove,
      selected,
      onSelect,
      expanded,
      onExpand,
    });
  /** @returns the channel of the selected field or tag, or else of the last tag. */
  const channelToCopy = (): ReturnType<typeof channelOf> | undefined => {
    const all = list.value();
    const target = all.find(({ key }) => key === current?.target);
    if (current?.kind === "field" && target?.type === "plain") {
      const { bindings, disabledBindings } = target.message;
      const binding = [...bindings, ...disabledBindings].find(
        ({ field }) => field === current.field.key,
      );
      if (binding?.type === "channel") return binding;
    }
    const tag = Task.channelToCopy(
      all.filter((t) => t.type === "sparkplug"),
      current?.target,
    );
    return tag == null ? undefined : channelOf(tag.command);
  };

  const add = async () => {
    if (client == null) throw new DisconnectedError();
    const additions = await discover({
      device,
      entries: list.value().map(heldEntry),
      // A topic with no picked format and no held message sends a new message.
      addDisabledReason: (picked) =>
        picked.some((a) => isDraft(a) && a.format == null && a.fit == null)
          ? newMessageDisabledReason
          : undefined,
      formats,
      home: ICD.mostRead(plain),
    });
    if (additions == null || additions.length === 0) return;
    const drafts = additions.filter(isDraft);
    const writes = new Map<Draft, { icd: icd.Key; message: icd.WriteMessage }>();
    // A picked format sends before any edit, so a failed send leaves nothing behind.
    for (const d of drafts)
      if (d.format != null)
        writes.set(d, {
          icd: d.format.icd,
          message: await ICD.Write.send({ client, formats, ...d.format }),
        });
    const inferred = drafts.filter(({ format, fit }) => format == null && fit == null);
    if (inferred.length > 0) {
      const { icd: key, messages } = await ICD.Write.addMessages({
        client,
        formats,
        targets: plain,
        name: device.name,
        messages: inferred.map(({ topic, fields }) => ({ name: topic, fields })),
      });
      for (const [i, d] of inferred.entries())
        writes.set(d, { icd: key, message: ICD.Write.create(messages[i]) });
      onCreate((prev) => [...prev, ...messages.map(({ key }) => key)]);
    }
    // One at a time, so each reuse of a message sees the edits of the last.
    for (const d of drafts)
      if (d.format == null && d.fit != null) {
        const { fit, fields } = d;
        const message = await ICD.Write.reuse({ client, formats, fit, fields });
        writes.set(d, { icd: fit.icd, message });
      }
    const copied = channelToCopy();
    const created = additions.map((a): PlainWriteTarget | SparkplugWriteTarget => {
      if (!isDraft(a)) return inFolderOf(a, copied);
      const write = writes.get(a);
      if (write == null) throw new Error(`No write was made for ${a.topic}`);
      return createPlainTarget(a.topic, write.icd, write.message);
    });
    list.push(created);
    onSelect([created[0].key]);
    onExpand((prev) => unique.unique([...prev, ...ICD.Write.expandedOf(created)]));
    treeRef.current?.focus();
  };
  // Adds run one at a time, so a second click cannot make a second ICD.
  const addExclusive = useExclusiveCallback(add);
  const handleAdd = () => handleError(addExclusive, "Failed to add targets");
  const isPreview = Task.useIsPreview();

  return (
    <Task.Views.Panes
      listTitle="Targets"
      list={
        <Task.Views.TreeList
          {...tree}
          ref={treeRef}
          onSelect={handleSelect}
          menu={contextMenu}
          emptyMessage="No targets"
          addLabel="Add targets"
          onAdd={handleAdd}
        >
          {renderItem}
        </Task.Views.TreeList>
      }
      detailsPath={pane?.path ?? null}
      title={pane?.title}
    >
      {pane?.details ?? (
        <Empty.Action
          grow
          message="No target selected"
          action={isPreview ? undefined : "Add targets"}
          onClick={handleAdd}
        />
      )}
    </Task.Views.Panes>
  );
};

const Content = ({ device }: Device.TaskFormContentProps<mqtt.broker.Broker>) => {
  const targets = PForm.useFieldValue(root.config.targets);
  const [selected, setSelected] = useState<string[]>([]);
  const [expanded, setExpanded] = useState<string[]>(() =>
    ICD.Write.expandedOf(targets),
  );
  const [created, setCreated] = useState<icd.MessageKey[]>([]);
  const icds = targets.flatMap((t) => (t.type === "plain" ? [t.icd] : []));
  return (
    <ICD.WithFormats icdKeys={icds}>
      <Targets
        device={device}
        selected={selected}
        onSelect={setSelected}
        expanded={expanded}
        onExpand={setExpanded}
        created={created}
        onCreate={setCreated}
      />
    </ICD.WithFormats>
  );
};

const Form = Broker.wrapTaskForm(Content);

const useRedeployTooltip = () => {
  const targets = PForm.useFieldValue(root.config.targets);
  return ICD.useRedeployTooltip(
    targets.flatMap((t) => (t.type === "plain" ? [t.icd] : [])),
  );
};

export const Write = Task.wrapForm({
  Properties,
  Form,
  schemas: WRITE_SCHEMAS,
  deployConfigZ: deployWriteConfigZ,
  type: "mqtt_write",
  useRedeployTooltip,
});
