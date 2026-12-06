// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/kafka/task/Task.css";

import {
  channel,
  DisconnectedError,
  type icd,
  kafka,
  type Synnax,
} from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { useExclusiveCallback } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { Synnax as PSynnax } from "@synnaxlabs/pluto";
import { deep, id, type json, payload, unique } from "@synnaxlabs/x";
import { type Dispatch, type SetStateAction, useState } from "react";

import { Device } from "@/feature/kafka/device";
import { createDiscoverModal, type HeldFit } from "@/feature/kafka/task/Discover";
import { RecordLabel, TopicLabel } from "@/feature/kafka/task/Labels";
import {
  deployWriteConfigZ,
  WRITE_SCHEMAS,
  WRITE_TYPE,
  type WriteSchemas,
  type WriteTarget,
} from "@/feature/kafka/task/types";
import { CSS } from "@/platform/css";
import { Device as PlatformDevice } from "@/platform/device";
import { Empty } from "@/platform/empty";
import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<WriteSchemas>>();

const TOPIC_INPUT_PROPS = { placeholder: "synnax-samples" } as const;

const commandPrefix = (
  deviceName: string,
  { topic, recordKey }: Pick<WriteTarget, "topic" | "recordKey">,
): string => {
  const prefix = `${channel.escapeInvalidName(deviceName)}_${channel.escapeInvalidName(topic)}`;
  return recordKey === ""
    ? prefix
    : `${prefix}_${channel.escapeInvalidName(recordKey)}`;
};

/** Keys and names the command channels of a target, as deploying does. */
const namingOf = (deviceName: string, target: WriteTarget): ICD.Write.ChannelNaming => {
  const prefix = commandPrefix(deviceName, target);
  return {
    address: `${target.topic}#${target.recordKey}`,
    name: (field) => ICD.Write.commandName(prefix, field),
  };
};

/** @returns the targets of a task, keyed and named as deploying does. */
const commandTargets = (
  deviceName: string,
  targets: WriteTarget[],
): ICD.Write.CommandTarget[] =>
  targets.map((t) => ({ ...t, naming: namingOf(deviceName, t) }));

/** Reads the targets of the other write tasks on a device. */
const othersParams = (deviceName: string) => ({
  config: WRITE_SCHEMAS.config,
  targetsOf: ({ targets }: { targets: WriteTarget[] }) =>
    commandTargets(deviceName, targets),
});

/**
 * Each channel binding of an enabled target gets a command channel, which the device
 * keeps for the next deploy.
 */
const onConfigure: Task.OnConfigure<WriteSchemas["config"]> = async (
  client,
  config,
  _,
  task,
) => {
  const dev = await client.devices.retrieve({
    key: config.device,
    schemas: Device.SCHEMAS,
  });
  const before = deep.copy(dev.properties);
  try {
    await ICD.Write.configureChannels(
      client,
      dev.properties.write,
      commandTargets(dev.name, config.targets),
      await ICD.Write.retrieveOthers(
        client,
        { type: WRITE_TYPE, task, device: dev.key },
        othersParams(dev.name),
      ),
    );
  } finally {
    await PlatformDevice.setProperties(client, dev, before, Device.SCHEMAS);
  }
  return [config, dev.rack];
};

const Properties = () => <Device.Select />;

/** Stands in for the record key of a target whose records have no key. */
const NO_KEY = "No key";

const RECORD_KEY_INPUT_PROPS = { placeholder: NO_KEY } as const;

/** A topic in the tree. It only groups the targets that produce to it. */
const TopicItem = ({ name, ...props }: ICD.Write.GroupItemProps) => (
  <Task.Views.TreeGroupItem {...props} label={<TopicLabel name={name} />} />
);

const TOPICS: ICD.Write.Groups<WriteTarget> = {
  of: ({ topic }) => topic,
  Item: TopicItem,
};

/** A target in the tree, named by its record key. */
const TargetItem = (props: Tree.ItemRenderProps<string>) => {
  const path = root.config.targets[props.itemKey];
  const disabled = PForm.useFieldValue(path.disabled, { optional: true });
  const recordKey = PForm.useFieldValue(path.recordKey, { optional: true });
  const icdKey = PForm.useFieldValue(path.icd, { optional: true });
  const message = PForm.useFieldValue(path.message.message, { optional: true });
  if (disabled == null || recordKey == null || icdKey == null || message == null)
    return null;
  return (
    <Task.Views.TreeGroupItem
      {...props}
      label={
        <RecordLabel
          recordKey={recordKey}
          emptyLabel={NO_KEY}
          icdKey={icdKey}
          message={message}
        />
      }
      off={disabled}
    >
      <ICD.MessageMark
        icdKey={icdKey}
        messages={[message]}
        missingDescription={() => ICD.Write.MISSING_DESCRIPTION}
        written
      />
      <Task.EnabledCheckbox path={path.disabled} />
    </Task.Views.TreeGroupItem>
  );
};

interface TargetDetailsProps {
  path: deep.Path<WriteTarget>;
  onAddField: () => void;
}

/** Where a target produces, and the format of its message. */
const TargetDetails = ({ path, onAddField }: TargetDetailsProps) => {
  const { set } = PForm.useContext();
  const isPreview = Task.useIsPreview();
  const target = PForm.useFieldValue(path);
  const message = ICD.useMessage(target.icd, target.message.message);
  const pick = ICD.Write.usePick();
  const handleFormatChange = (icdKey: icd.Key, picked: icd.Message) =>
    pick(icdKey, picked, (sent) =>
      set(path, { ...target, icd: icdKey, message: sent }),
    );
  const handleAddressChange = () => set(path.message, ICD.Write.unbind(target.message));
  return (
    <Flex.Box y grow empty className={CSS.BE("details", "form")}>
      <PForm.Sections>
        <PForm.Section title="Produce">
          <PForm.TextField
            path={path.topic}
            label="Topic"
            padHelpText={false}
            inputProps={TOPIC_INPUT_PROPS}
            onChange={handleAddressChange}
          />
          <PForm.TextField
            path={path.recordKey}
            label="Record key"
            padHelpText={false}
            inputProps={RECORD_KEY_INPUT_PROPS}
            onChange={handleAddressChange}
          />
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
          <ICD.MessageWarning
            message={message}
            missingDescription={ICD.Write.MISSING_DESCRIPTION}
            written
          />
        </PForm.Section>
      </PForm.Sections>
    </Flex.Box>
  );
};

const keyLabel = (recordKey: string): string => (recordKey === "" ? NO_KEY : recordKey);

/** @returns the key that sent every record of shape, or "" for none or several. */
const recordKeyOf = (shape: json.Shape | null): string =>
  shape?.sources.length === 1 ? shape.sources[0] : "";

const useAddTargetsModal = createDiscoverModal({
  title: "Add targets",
  hint: "Select the topics to write. Each one becomes a target.",
  noun: "target",
  verb: "Write",
  whole: true,
});

/** The ICD message that a new target sends, with its bindings. */
interface Sent {
  icd: icd.Key;
  message: icd.WriteMessage;
}

const duplicate = (target: WriteTarget): WriteTarget => ({
  ...target,
  key: id.create(),
  message: ICD.Write.unbind(target.message),
});

interface TargetsProps {
  device: Device.Device;
  selected: string[];
  onSelect: Dispatch<SetStateAction<string[]>>;
  expanded: string[];
  onExpand: Dispatch<SetStateAction<string[]>>;
}

/** The targets of the task as a tree of topics, beside the selected item's details. */
const Targets = ({ device, selected, onSelect, expanded, onExpand }: TargetsProps) => {
  const client = PSynnax.use();
  const handleError = Status.useErrorHandler();
  const formats = ICD.useFormats();
  const targets = PForm.useFieldListUtils(root.config.targets);
  const all = PForm.useFieldValue(root.config.targets);
  const addDisabledReason = ICD.useAddDisabledReason(all);
  const addTargets = useAddTargetsModal();
  const commandChannelsOf = ICD.Write.useCommandChannels();
  const others = ICD.Write.useOthers(device.key, othersParams(device.name));
  const specs = commandChannelsOf(
    commandTargets(device.name, all),
    device.properties.write,
    others,
  );
  const plans = Task.useCommandChannelPlans(device.properties.write, specs);
  const messageOf = (target: WriteTarget): ICD.Write.TargetMessage => {
    const naming = namingOf(device.name, target);
    return {
      icd: target.icd,
      message: target.message.message,
      path: root.config.targets[target.key].message,
      naming,
    };
  };
  const { tree, handleSelect, contextMenu, renderItem, pane, currentGroup } =
    ICD.Write.useTree<WriteTarget>({
      path: root.config.targets,
      messageOf,
      plans,
      groups: TOPICS,
      TargetItem,
      targetPane: (target, onAddField) => ({
        path: root.config.targets[target.key],
        title: (
          <RecordLabel
            recordKey={target.recordKey}
            emptyLabel={NO_KEY}
            icdKey={target.icd}
            message={target.message.message}
          />
        ),
        details: (
          <TargetDetails
            key={target.key}
            path={root.config.targets[target.key]}
            onAddField={onAddField}
          />
        ),
      }),
      duplicate,
      selected,
      onSelect,
      expanded,
      onExpand,
    });

  /**
   * @returns the write of the held message of fit, for a topic picked whole to send
   * shape. The message gains each field of shape that it lacks. Each field of shape
   * takes a channel, but a timestamp sends the time of each write.
   */
  const reuse = async (
    client: Synnax,
    fit: HeldFit,
    shape: json.Shape | null,
  ): Promise<Sent> => {
    const form = ICD.formatOf(formats, fit.icd);
    const messageOf = (): icd.Message => {
      const message = form.value().messages.find(({ key }) => key === fit.message.key);
      if (message == null) throw new Error(`The ICD no longer has ${fit.message.name}`);
      return message;
    };
    const sampled = ICD.createFields(shape?.fields ?? []);
    ICD.Write.append(form, messageOf(), sampled);
    const message = messageOf();
    const bound = ICD.jsonFields(message)
      .filter(
        (f) =>
          f.type !== "timestamp" &&
          sampled.some(({ pointer }) => ICD.Reuse.covers(f, pointer)),
      )
      .map(({ key }) => key);
    const sent = await ICD.Write.send({
      client,
      formats,
      icd: fit.icd,
      message,
      bound,
    });
    return { icd: fit.icd, message: sent };
  };

  const add = async () => {
    if (client == null) throw new DisconnectedError();
    const held = targets.value();
    const result = await addTargets({
      device,
      topic: currentGroup ?? "",
      topics: held.map(({ topic }) => topic),
      label: keyLabel,
      formats,
      home: ICD.mostRead(held),
      addDisabledReason,
    });
    if (result == null || result.whole.length === 0) return;
    const { whole, format } = result;
    let sent: Sent[];
    if (format != null) {
      const message = await ICD.Write.send({ client, formats, ...format });
      sent = whole.map(() => ({ icd: format.icd, message }));
    } else {
      const fresh = whole.filter(({ fit }) => fit == null);
      const created = new Map<string, Sent>();
      if (fresh.length > 0) {
        const { icd: icdKey, messages } = await ICD.Write.addMessages({
          client,
          formats,
          targets: held,
          name: device.name,
          messages: fresh.map(({ topic, shape }) => ({
            name: topic,
            fields: ICD.createFields(shape?.fields ?? []),
          })),
        });
        fresh.forEach(({ topic }, i) =>
          created.set(topic, { icd: icdKey, message: ICD.Write.create(messages[i]) }),
        );
      }
      sent = [];
      // One at a time, so each reuse of a message sees the edits of the last.
      for (const { topic, shape, fit } of whole) {
        if (fit != null) {
          sent.push(await reuse(client, fit, shape));
          continue;
        }
        const write = created.get(topic);
        if (write == null) throw new Error(`No message was made for ${topic}`);
        sent.push(write);
      }
    }
    const added = whole.map(({ topic, shape }, i) =>
      kafka.writeTargetZ.parse({
        topic,
        recordKey: recordKeyOf(shape),
        icd: sent[i].icd,
        message: sent[i].message,
      }),
    );
    targets.push(added);
    onSelect([added[0].key]);
    onExpand((prev) =>
      unique.unique([...prev, ...ICD.Write.expandedOf(added, TOPICS)]),
    );
  };
  // Adds run one at a time, so a second click cannot make a second ICD.
  const addExclusive = useExclusiveCallback(add);
  const handleAdd = () => handleError(addExclusive, "Failed to add targets");
  const isPreview = Task.useIsPreview();

  return (
    <Task.Views.Panes
      listTitle="Topics"
      list={
        <Task.Views.TreeList
          {...tree}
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
      title={
        pane?.title ??
        (currentGroup == null ? null : <TopicLabel name={currentGroup} />)
      }
    >
      {pane?.details ??
        (currentGroup == null ? (
          <Empty.Action
            grow
            message="No target selected"
            action={isPreview ? undefined : "Add targets"}
            onClick={handleAdd}
          />
        ) : (
          <Empty.Action grow message="Select a record key of the topic" />
        ))}
      {all.map(({ key, icd: icdKey }) => (
        <ICD.Write.Suit
          key={key}
          icdKey={icdKey}
          path={root.config.targets[key].message}
        />
      ))}
    </Task.Views.Panes>
  );
};

const Content = ({ device }: PlatformDevice.TaskFormContentProps<Device.Device>) => {
  const targets = PForm.useFieldValue(root.config.targets);
  const [selected, setSelected] = useState<string[]>([]);
  const [expanded, setExpanded] = useState<string[]>(() =>
    ICD.Write.expandedOf(targets, TOPICS),
  );
  return (
    <ICD.WithFormats icdKeys={targets.map(({ icd }) => icd)}>
      <Targets
        device={device}
        selected={selected}
        onSelect={setSelected}
        expanded={expanded}
        onExpand={setExpanded}
      />
    </ICD.WithFormats>
  );
};

const Form = PlatformDevice.wrapTaskForm({
  use: Device.use,
  useConfigure: Device.useConnectModal,
  useNoneSelected: Device.useNoneSelected,
  Content,
});

export const Write = Task.wrapForm({
  Properties,
  Form,
  schemas: WRITE_SCHEMAS,
  deployConfigZ: deployWriteConfigZ,
  type: WRITE_TYPE,
  onConfigure,
});
