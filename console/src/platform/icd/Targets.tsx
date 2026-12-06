// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  bus,
  channel,
  type device,
  DisconnectedError,
  type icd,
} from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { useExclusiveCallback } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { ICD as PICD, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { deep, id, payload, TimeSpan, unique } from "@synnaxlabs/x";
import {
  type Dispatch,
  type ReactElement,
  type RefObject,
  type SetStateAction,
  useRef,
  useState,
} from "react";

import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { CycleField } from "@/platform/icd/CycleField";
import {
  AddField,
  MessageFrame,
  MessageMark,
  MessageWarning,
} from "@/platform/icd/Details";
import {
  formatOf,
  messagesOf,
  useAddDisabledReason,
  useFormats,
  useMessage,
  WithFormats,
} from "@/platform/icd/Formats";
import { MessageFormatField } from "@/platform/icd/MessageFormatField";
import {
  createPayload,
  createSiblingPayload,
  FORMAT_KINDS,
} from "@/platform/icd/payload";
import type { Messages } from "@/platform/icd/read";
import { addHomeMessages, createNumbered, removeMade } from "@/platform/icd/sources";
import {
  commandTargets,
  othersParams,
  targetNaming,
} from "@/platform/icd/targetChannels";
import { Write } from "@/platform/icd/write";
import { Task } from "@/platform/task";

/** The targets of every task form that sends ICD messages on a port or a socket. */
const TARGETS = deep.path<{ config: { targets: bus.WriteTarget[] } }>().config.targets;

interface TargetLabelProps {
  icdKey: icd.Key;
  message: icd.MessageKey;
}

/** Names a target by the format and the name of the message that it sends. */
const TargetLabel = ({ icdKey, message }: TargetLabelProps): ReactElement => {
  const ctx = useFormats().get(icdKey);
  const path = PICD.formPath.messages[message];
  const name = PForm.useFieldValue(path.name, { optional: true, ctx });
  const format = PForm.useFieldValue(path.payload.format, { optional: true, ctx });
  return (
    <Task.Views.ItemLabel
      kind={format == null ? "" : FORMAT_KINDS[format]}
      kindColor="var(--pluto-secondary-z)"
    >
      {name ?? ""}
    </Task.Views.ItemLabel>
  );
};

const TargetItem = (props: Tree.ItemRenderProps<string>) => {
  const path = TARGETS[props.itemKey];
  const disabled = PForm.useFieldValue(path.disabled, { optional: true });
  const icdKey = PForm.useFieldValue(path.icd, { optional: true });
  const message = PForm.useFieldValue(path.message.message, { optional: true });
  if (disabled == null || icdKey == null || message == null) return null;
  return (
    <Task.Views.TreeGroupItem
      {...props}
      label={<TargetLabel icdKey={icdKey} message={message} />}
      off={disabled}
    >
      <MessageMark
        icdKey={icdKey}
        messages={[message]}
        missingDescription={() => Write.MISSING_DESCRIPTION}
        written
      />
      <Task.EnabledCheckbox path={path.disabled} />
    </Task.Views.TreeGroupItem>
  );
};

/** @returns the cycle time of message in nanoseconds, or undefined when it has none. */
const cycleNanos = ({ cycleTime }: icd.Message): number | undefined =>
  cycleTime == null ? undefined : Number(new TimeSpan(cycleTime).valueOf());

const toNanos = (span: TimeSpan): number => Number(span.valueOf());

interface TargetDetailsProps {
  /** The key of the target. */
  target: string;
  onAddField: () => void;
  /** The key of each message that the task made. */
  made: RefObject<Set<string>>;
}

/**
 * The message that a target sends, and how often. A message picked for the target sets
 * the period to its cycle time when it has one.
 */
const TargetDetails = ({ target: key, onAddField, made }: TargetDetailsProps) => {
  const path = TARGETS[key];
  const { get, set, batch } = PForm.useContext();
  const formats = useFormats();
  const isPreview = Task.useIsPreview();
  const target = PForm.useFieldValue(path);
  const message = useMessage(target.icd, target.message.message);
  const form = formats.get(target.icd);
  const pick = Write.usePick();
  /** Removes the message that the target stops sending, as removeMade does. */
  const leave = ({ icd: icdKey, message: { message: left } }: bus.WriteTarget) =>
    removeMade({
      formats,
      made: made.current,
      icd: icdKey,
      message: left,
      usedElsewhere: get(TARGETS).value.some(
        (t) => t.key !== key && t.message.message === left,
      ),
    });
  const handleFormatChange = (icdKey: icd.Key, picked: icd.Message) =>
    pick(icdKey, picked, (sent) => {
      const current = get(path).value;
      if (current.message.message !== sent.message) leave(current);
      const period = cycleNanos(picked);
      batch(() => {
        set(path.icd, icdKey);
        set(path.message, sent);
        if (period != null) set(path.period, period);
      });
    });
  const handleFormatCreate = (format: payload.Format) => {
    const home = formatOf(formats, target.icd);
    const held = home.value().messages;
    const created = createNumbered(held, createPayload(format));
    home.insert(PICD.formPath.messages, created, held.at(-1)?.key);
    made.current.add(created.key);
    leave(get(path).value);
    set(path.message, Write.create(created));
  };
  return (
    <Flex.Box y grow empty className={CSS.BE("details", "form")}>
      <PForm.Sections>
        <PForm.Section
          title="Target"
          actions={<AddField onClick={onAddField} disabled={message == null} />}
        >
          <MessageFormatField
            icdKey={target.icd}
            message={target.message.message}
            onChange={handleFormatChange}
            onCreate={handleFormatCreate}
            formats={payload.FORMATS}
            preview={isPreview}
          />
          <MessageWarning
            message={message}
            missingDescription={Write.MISSING_DESCRIPTION}
            written
          />
          <CycleField
            path={path.period}
            label="Period"
            placeholder="On command"
            toValue={toNanos}
          />
        </PForm.Section>
        {form != null && message != null && (
          <MessageFrame format={form} message={message} />
        )}
      </PForm.Sections>
    </Flex.Box>
  );
};

/**
 * @returns an empty payload for the message of a new target, in the format of the
 * messages that the enabled targets send, else binary.
 */
const targetPayload = (targets: bus.WriteTarget[], messages: Messages): icd.Payload =>
  createSiblingPayload(
    targets
      .filter(({ disabled }) => !disabled)
      .flatMap(
        (t) =>
          messages.get(t.icd)?.find(({ key }) => key === t.message.message)?.payload ??
          [],
      ),
    "binary",
  );

const duplicate = (target: bus.WriteTarget): bus.WriteTarget => ({
  ...target,
  key: id.create(),
  message: Write.unbind(target.message),
});

export interface TargetsProps {
  device: Pick<device.Device, "key" | "name"> & {
    properties: { write: Record<string, channel.Key> };
  };
}

interface PanesProps extends TargetsProps {
  /** The escaped name of the device, which starts the names of new channels. */
  prefix: string;
  /** The key of each selected tree item. */
  selected: string[];
  onSelect: Dispatch<SetStateAction<string[]>>;
  expanded: string[];
  onExpand: Dispatch<SetStateAction<string[]>>;
  /** The key of each message that the task made. */
  made: RefObject<Set<string>>;
}

/** The targets as a tree, beside the details of the selected item. */
const Panes = ({
  device,
  prefix,
  selected,
  onSelect,
  expanded,
  onExpand,
  made,
}: PanesProps): ReactElement => {
  const client = PSynnax.use();
  const ctx = PForm.useContext();
  const handleError = Status.useErrorHandler();
  const formats = useFormats();
  const targets = PForm.useFieldValue(TARGETS);
  const addDisabledReason = useAddDisabledReason(targets);
  const commandChannelsOf = Write.useCommandChannels();
  const others = Write.useOthers(device.key, othersParams(prefix));
  const specs = commandChannelsOf(
    commandTargets(prefix, targets),
    device.properties.write,
    others,
  );
  const plans = Task.useCommandChannelPlans(device.properties.write, specs);
  const messageOf = (target: bus.WriteTarget): Write.TargetMessage => ({
    icd: target.icd,
    message: target.message.message,
    path: TARGETS[target.key].message,
    naming: targetNaming(prefix, ctx.get(TARGETS).value, target.key),
  });
  const { tree, handleSelect, contextMenu, renderItem, pane } = Write.useTree({
    path: TARGETS,
    messageOf,
    plans,
    TargetItem,
    targetPane: (target, onAddField) => ({
      path: TARGETS[target.key],
      title: <TargetLabel icdKey={target.icd} message={target.message.message} />,
      details: (
        <TargetDetails
          key={target.key}
          target={target.key}
          onAddField={onAddField}
          made={made}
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
   * Adds a target that sends a new message with no fields, in the ICD that the most
   * targets send, or in a new ICD named after the device when no target sends one.
   */
  const add = async () => {
    if (client == null) throw new DisconnectedError();
    const current = ctx.get(TARGETS).value;
    const payload = targetPayload(current, messagesOf(formats));
    const {
      icd: icdKey,
      messages: [message],
    } = await addHomeMessages({
      client,
      formats,
      sources: current,
      name: device.name,
      create: (held) => [createNumbered(held, payload)],
    });
    made.current.add(message.key);
    const target = bus.writeTargetZ.parse({
      icd: icdKey,
      message: Write.create(message),
    });
    PForm.fieldListUtils(ctx, TARGETS).push(target);
    onSelect([target.key]);
    onExpand((prev) => unique.unique([...prev, ...Write.expandedOf([target])]));
  };
  // Adds run one at a time, so a second click cannot make a second ICD.
  const addExclusive = useExclusiveCallback(add);
  const handleAdd = () => handleError(addExclusive, "Failed to add target");
  const isPreview = Task.useIsPreview();

  return (
    <Task.Views.Panes
      listTitle="Targets"
      list={
        <Task.Views.TreeList
          {...tree}
          onSelect={handleSelect}
          menu={contextMenu}
          emptyMessage="No targets"
          addLabel="Add target"
          onAdd={handleAdd}
          addDisabledReason={addDisabledReason}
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
          action={isPreview || addDisabledReason != null ? undefined : "Add target"}
          onClick={handleAdd}
        />
      )}
      {targets.map(({ key, icd: icdKey }) => (
        <Write.Suit key={key} icdKey={icdKey} path={TARGETS[key].message} />
      ))}
    </Task.Views.Panes>
  );
};

/**
 * The targets of a task that sends ICD messages on a port or a socket, at
 * `config.targets` of its form. Each target sends one message of an ICD, on each
 * command or every period. A new target with no ICD to join sends a message of a new
 * ICD named after the device. The command channels that deploying creates start with
 * the name of the device and the position of the target, such as `port_2_valve_cmd`.
 */
export const Targets = ({ device }: TargetsProps): ReactElement => {
  const targets = PForm.useFieldValue(TARGETS);
  // A new ICD mounts the children of WithFormats again, so their state lives here.
  const [selected, setSelected] = useState<string[]>([]);
  const [expanded, setExpanded] = useState(() => Write.expandedOf(targets));
  const made = useRef(new Set<string>());
  return (
    <WithFormats icdKeys={targets.map(({ icd }) => icd)}>
      <Panes
        device={device}
        prefix={channel.escapeInvalidName(device.name)}
        selected={selected}
        onSelect={setSelected}
        expanded={expanded}
        onExpand={setExpanded}
        made={made}
      />
    </WithFormats>
  );
};
