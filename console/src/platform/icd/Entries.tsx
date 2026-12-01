// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type device, DisconnectedError, icd } from "@synnaxlabs/client";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { useExclusiveCallback } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { ICD as PICD, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { deep, uuid } from "@synnaxlabs/x";
import {
  type Dispatch,
  type PropsWithChildren,
  type ReactElement,
  type RefObject,
  type SetStateAction,
  useRef,
  useState,
} from "react";

import { Empty } from "@/platform/empty";
import { SuitRead } from "@/platform/icd/Bindings";
import { type BoundMessage, messageOf } from "@/platform/icd/configure";
import { MessageMark } from "@/platform/icd/Details";
import { entryPrefix, planEntries } from "@/platform/icd/entryChannels";
import {
  formatOf,
  messagesOf,
  useFormats,
  useMessages,
  WithFormats,
} from "@/platform/icd/Formats";
import { createSiblingPayload, FORMAT_KINDS } from "@/platform/icd/payload";
import { type PlannedRead, Plans } from "@/platform/icd/Plans";
import { type Field, type Messages, mostRead, readFields } from "@/platform/icd/read";
import { Stored } from "@/platform/icd/stored";
import { initialExpanded } from "@/platform/icd/tree/nodes";
import { use as useTree } from "@/platform/icd/tree/use";
import { Task } from "@/platform/task";

/** The entries of every task form that reads ICD messages from a port or a socket. */
const ENTRIES = deep.path<{ config: { entries: icd.ReadEntry[] } }>().config.entries;

const entryPath = (key: string): deep.Path<icd.ReadEntry> => ENTRIES[key];

const MISSING_DESCRIPTION =
  "The ICD no longer has this message. Add a message to the entry, then remove this one.";

/** @returns the payload of each message that one of entries reads and its ICD holds. */
const payloadsIn = (entries: icd.ReadEntry[], messages: Messages): icd.Payload[] =>
  entries
    .flatMap((e) => e.messages.map((_, r) => messageOf(messages, e, r)?.payload))
    .filter((p) => p != null);

const enabledIn = (entries: icd.ReadEntry[]): icd.ReadEntry[] =>
  entries.filter(({ disabled }) => !disabled);

// The Core reads the enabled entries of a task as one stream of one format.

/**
 * @returns an empty payload for a new message of entries, beside the messages of the
 * enabled entries, else of any entry, else binary.
 */
const streamPayload = (entries: icd.ReadEntry[], messages: Messages): icd.Payload => {
  const enabled = payloadsIn(enabledIn(entries), messages);
  const siblings = enabled.length > 0 ? enabled : payloadsIn(entries, messages);
  return createSiblingPayload(siblings, "binary");
};

/** @returns a name like "Message 2" that no message in held has. */
const messageName = (held: icd.Message[]): string => {
  const names = new Set(held.map(({ name }) => name));
  let n = held.length + 1;
  while (names.has(`Message ${n}`)) n++;
  return `Message ${n}`;
};

interface EntryLabelProps {
  icdKey: icd.Key;
  /** The first message of the entry. */
  message?: icd.MessageKey;
}

/** Names an entry by the format of its first message and the name of its ICD. */
const EntryLabel = ({ icdKey, message }: EntryLabelProps): ReactElement => {
  const ctx = useFormats().get(icdKey);
  const name = PForm.useFieldValue(PICD.formPath.name, { optional: true, ctx });
  const format = PForm.useFieldValue(
    PICD.formPath.messages[message ?? ""].payload.format,
    { optional: true, ctx },
  );
  return (
    <Task.Views.ItemLabel
      kind={format == null ? "" : FORMAT_KINDS[format]}
      kindColor="var(--pluto-secondary-z)"
    >
      {name ?? ""}
    </Task.Views.ItemLabel>
  );
};

const EntryItem = (props: Tree.ItemRenderProps<string>) => {
  const path = entryPath(props.itemKey);
  const disabled = PForm.useFieldValue(path.disabled, { optional: true });
  const icdKey = PForm.useFieldValue(path.icd, { optional: true });
  const messages = PForm.useFieldValue(path.messages, { optional: true });
  if (disabled == null || icdKey == null || messages == null) return null;
  return (
    <Task.Views.TreeGroupItem
      {...props}
      label={<EntryLabel icdKey={icdKey} message={messages[0]?.message} />}
      off={disabled}
    >
      <MessageMark
        icdKey={icdKey}
        messages={messages.map(({ message }) => message)}
        missingDescription={() => MISSING_DESCRIPTION}
      />
      <Task.EnabledCheckbox path={path.disabled} />
    </Task.Views.TreeGroupItem>
  );
};

interface PanesProps extends EntriesProps {
  /** The key of each selected tree item. */
  selected: string[];
  onSelect: Dispatch<SetStateAction<string[]>>;
  expanded: string[];
  onExpand: Dispatch<SetStateAction<string[]>>;
  /** The key of each message that the task made. */
  made: RefObject<Set<string>>;
}

export interface EntriesProps {
  device: Pick<device.Device, "name"> & {
    properties: { read: Task.StoredChannels["read"] };
  };
}

/** The entries as a tree. */
const Panes = ({
  device,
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
  const { tree, handleSelect, contextMenu, renderItem } = useTree({
    sources: ENTRIES,
    sourceOf: (entry) => entry,
    pathOf: entryPath,
    SourceItem: EntryItem,
    missingDescription: () => MISSING_DESCRIPTION,
    bindingOf: (_, __, { key }) => icd.readBindingZ.parse({ field: key }),
    messageName: (_, held) => messageName(held),
    fallbackPayload: () => streamPayload(ctx.get(ENTRIES).value, messagesOf(formats)),
    made,
    selected,
    onSelect,
    expanded,
    onExpand,
  });

  /**
   * Adds an entry that reads a new message with no fields, in the ICD that the most
   * entries read, or in a new ICD named after the device when no entry reads one.
   */
  const add = async () => {
    if (client == null) throw new DisconnectedError();
    const current = ctx.get(ENTRIES).value;
    const home = mostRead(current);
    const form = home == null ? null : formatOf(formats, home);
    const held = form?.value().messages ?? [];
    const message: icd.Message = {
      key: uuid.create(),
      name: messageName(held),
      payload: streamPayload(current, messagesOf(formats)),
    };
    let icdKey = home;
    if (form == null)
      icdKey = (await client.icds.create({ name: device.name, messages: [message] }))
        .key;
    else form.insert(PICD.formPath.messages, message, held.at(-1)?.key);
    made.current.add(message.key);
    const entry = icd.readEntryZ.parse({
      icd: icdKey,
      messages: [icd.readMessageZ.parse({ message: message.key })],
    });
    PForm.fieldListUtils(ctx, ENTRIES).push(entry);
    onSelect([entry.key]);
    tree.expand(entry.key);
  };
  // Adds run one at a time, so a second click cannot make a second ICD.
  const addExclusive = useExclusiveCallback(add);
  const handleAdd = () => handleError(addExclusive, "Failed to add entry");
  const isPreview = Task.useIsPreview();

  return (
    <Task.Views.Panes
      listTitle="Entries"
      list={
        <Task.Views.TreeList
          {...tree}
          onSelect={handleSelect}
          menu={contextMenu}
          emptyMessage="No entries"
          addLabel="Add entry"
          onAdd={handleAdd}
        >
          {renderItem}
        </Task.Views.TreeList>
      }
      detailsPath={null}
    >
      {selected.length === 0 && (
        <Empty.Action
          grow
          message="No entry selected"
          action={isPreview ? undefined : "Add entry"}
          onClick={handleAdd}
        />
      )}
    </Task.Views.Panes>
  );
};

interface EntryPlansProps extends PropsWithChildren {
  prefix: string;
  /** The channels that the device stores for each message. */
  stored: Task.StoredChannels["read"];
}

/**
 * Plans the channels of every message that an enabled entry reads, together and as
 * deploying plans them, for the tree and the panes.
 */
const EntryPlans = ({ prefix, stored, children }: EntryPlansProps): ReactElement => {
  const entries = PForm.useFieldValue(ENTRIES);
  const messages = useMessages();
  const bound = entries
    .filter(({ disabled }) => !disabled)
    .flatMap((source) =>
      source.messages.flatMap((read, r): BoundMessage<icd.ReadEntry>[] => {
        const message = messageOf(messages, source, r);
        if (message == null) return [];
        const fields = readFields<Field>(message.payload.fields, read);
        return [{ source, read: r, message, fields }];
      }),
    );
  const sources = bound.map(({ source, read, message }) => ({
    key: source.key,
    position: read,
    read: source.messages[read],
    message,
    prefix: entryPrefix(prefix, entries, source.key),
    props: stored[Stored.key(source.key, source.messages[read].message)],
  }));
  const plans = Task.useChannelPlans(sources, (planner) =>
    planEntries(planner, prefix, entries, bound, stored),
  );
  const reads = bound.map(({ source, read }, i): PlannedRead => ({
    path: entryPath(source.key),
    read,
    plan: plans[i],
  }));
  return <Plans plans={reads}>{children}</Plans>;
};

/**
 * The entries of a task that reads ICD messages from a port or a socket, at
 * `config.entries` of its form. Each entry reads messages of one ICD. A new entry with
 * no ICD to join reads a new ICD named after the device. The channels that deploying
 * creates start with the name of the device and the position of the entry, such as
 * `port_2_pressure`.
 */
export const Entries = ({ device }: EntriesProps): ReactElement => {
  const entries = PForm.useFieldValue(ENTRIES);
  // A new ICD mounts the children of WithFormats again, so their state lives here.
  const [selected, setSelected] = useState<string[]>([]);
  const [expanded, setExpanded] = useState(() => initialExpanded(entries));
  const made = useRef(new Set<string>());
  return (
    <WithFormats icdKeys={entries.map((e) => e.icd)}>
      <EntryPlans
        prefix={channel.escapeInvalidName(device.name)}
        stored={device.properties.read}
      >
        <Panes
          device={device}
          selected={selected}
          onSelect={setSelected}
          expanded={expanded}
          onExpand={setExpanded}
          made={made}
        />
        {entries.flatMap(({ key, messages }) =>
          messages.map(({ message }, read) => (
            <SuitRead key={`${key}/${message}`} path={entryPath(key)} read={read} />
          )),
        )}
      </EntryPlans>
    </WithFormats>
  );
};
