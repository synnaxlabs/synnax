// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/impact/Dialog.css";

import {
  AccessDeniedError,
  channel,
  CrossedLinkError,
  GlobalLinkError,
  group,
  impact,
  isConnectionError,
  PathError,
  PlanChangedError,
  project,
  resource,
  type Synnax as Client,
  TooLargeError,
  ValidationError,
} from "@synnaxlabs/client";
import { HTTPStatusError, Timeout, Unreachable } from "@synnaxlabs/freighter";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Header } from "@synnaxlabs/lyra/header";
import { useAsyncEffect, useSpinner } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Note } from "@synnaxlabs/lyra/note";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Flux, Synnax } from "@synnaxlabs/pluto";
import { compare, map, type record, strings } from "@synnaxlabs/x";
import {
  type ReactElement,
  type ReactNode,
  useEffect,
  useId,
  useLayoutEffect,
  useReducer,
  useRef,
  useState,
} from "react";
import { flushSync } from "react-dom";

import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";

/** A change that the dialog plans: a change to records, or the import of a file. */
type Change = impact.Change | impact.ImportChange;

/** The inputs of the dialog: the change to plan, and the names of what it names. */
export interface DialogParams {
  change: Change;
  /** names are the names of the records of the change, in the order of its keys. */
  names: string[];
  /** to is the path of the group that a move goes to. Absent moves out of any group. */
  to?: string;
  /**
   * onRefused runs when a plan or the apply fails, with its error. When it returns
   * true, the caller shows the error, such as at the field that holds a refused name,
   * and the dialog closes as on Cancel, or does not open when its first plan failed. It
   * does not run for a plan that changed.
   */
  onRefused?: (error: unknown) => boolean;
}

const ITEM_HEIGHT = Component.HEIGHTS.large;
const DISPLAY_ITEMS = 8;
/** Past this many entries, every group but the first starts closed. */
const MANY_ENTRIES = 100;

interface GroupSpec {
  /**
   * effect is the effect of the group's entries. An entry that the spec's toggle
   * switches shows in the group of its default effect whatever its pick.
   */
  effect: impact.Effect;
  title: string;
  /** note says what the group's effect means, under its records. */
  note?: string;
}

/**
 * A check on each entry that offers both effects. A checked entry takes checked and a
 * cleared one takes cleared. An entry with no pick takes its default.
 */
interface Toggle {
  label: string;
  checked: impact.Effect;
  cleared: impact.Effect;
}

const PERMANENT = "This action cannot be undone.";

/** The label of every check that reconnects a record to a moved channel. */
const RECONNECT_LABEL = "Reconnect";

const RECONNECT: Toggle = {
  label: RECONNECT_LABEL,
  checked: "retarget",
  cleared: "keep",
};

/** The label of every check that removes a channel from an imported record. */
const REMOVE_LABEL = "Remove";

const REMOVE: Toggle = { label: REMOVE_LABEL, checked: "drop", cleared: "keep" };

/** Reports whether toggle switches e. A blocker takes its pick from its own control. */
const toggles = (toggle: Toggle | undefined, e: impact.Entry): boolean =>
  toggle != null &&
  e.effect !== "restrict" &&
  e.choices.includes(toggle.checked) &&
  e.choices.includes(toggle.cleared);

/** Returns the effect that pick gives e, which is its default when pick is cancel. */
const pickedEffectOf = (e: impact.Entry, pick: impact.Effect): impact.Effect =>
  pick === "cancel" ? (e.default ?? e.effect) : pick;

/** Returns the pick that gives e effect: cancel when effect is its default. */
const pickFor = (e: impact.Entry, effect: impact.Effect): impact.Effect =>
  effect === e.default ? "cancel" : effect;

const NO_RECONNECT =
  "A new channel with one of their handles will not reconnect the records that show " +
  "them.";

const NO_RECONNECT_ONE =
  "A new channel with its handle will not reconnect the records that show it.";

/** The text and rules of the dialog that depend on the type of the change. */
interface ChangeSpec {
  icon: Icon.ReactElement;
  breadcrumb: string;
  /** noun names the change in a sentence: "this delete touches". */
  noun: string;
  /** verb is the label of the button that applies the change. */
  verb: string;
  /** destructive is true when the apply button warns. */
  destructive: boolean;
  /**
   * message is the title. to is the new handle or name of an edit, or the group, the
   * project, or Global of a move.
   */
  message: (names: string[], to?: string) => string;
  /**
   * description says what the change does. empty is true for a plan with no entry,
   * changes is true when the plan changes a record that it lists, and follow is what a
   * new name does to the handle.
   */
  description: (
    names: string[],
    empty: boolean,
    changes: boolean,
    change: Change,
    follow?: impact.Follow,
  ) => string;
  failure: (names: string[]) => string;
  denied: (names: string[]) => string;
  /**
   * groups lists the groups in order. plural is true for a change of more than one
   * record, countOf counts the entries of a group by its effect, toggledOf counts the
   * ones that the toggle switches, and pathlessOf the ones with no path.
   */
  groups: (
    plural: boolean,
    countOf: (effect: impact.Effect) => number,
    toggledOf: (effect: impact.Effect) => number,
    pathlessOf: (effect: impact.Effect) => number,
  ) => GroupSpec[];
  /** kept says that count more records keep a link and show a deleted channel. */
  kept: (count: number, plural: boolean) => string;
  /** applyEmpty is true when a first plan with no entry applies with no dialog. */
  applyEmpty: boolean;
  /** toggle is the check on each entry that offers both of its effects. */
  toggle?: Toggle;
  /**
   * outcome names what the user checks to see whether an apply with no answer landed.
   * Absent, it is the Channels list.
   */
  outcome?: string;
  /** tooLarge says that the change is larger than the Core takes. */
  tooLarge?: string;
}

const keptOf = (count: number, plural: boolean): string => {
  const channel = plural ? "a channel" : "the channel";
  return count === 1
    ? `1 more record keeps a link and shows ${channel} as deleted.`
    : `${count} more records keep a link and show ${channel} as deleted.`;
};

const nameOrCount = (names: string[], one: string, verb: string, plural: string) =>
  names.length === 1 ? `${one} ${names[0]}` : `${verb} ${names.length} ${plural}`;

const GROUP_ICON = <Icon.Group />;

/** CHANGES_BELOW follows the description of an edit or move that touches records. */
const CHANGES_BELOW = "The records below change to match.";

const destinationOf = (to: string | undefined, plural: boolean): string => {
  if (to != null) return `to ${to}`;
  return plural ? "out of their folders" : "out of its folder";
};

interface PathSubject {
  /** one names the moved channel that one record shows. */
  one: string;
  /** many names the moved channels that several records show. */
  many: string;
  /** path names the new path of a record's deleted channel. */
  path: string;
}

const MOVED_CHANNEL: PathSubject = {
  one: "the moved channel",
  many: "the moved channel",
  path: "the new path",
};

const MOVED_CHANNELS: PathSubject = {
  one: "a moved channel",
  many: "moved channels",
  path: "a new path",
};

/** Returns the groups of the text that a change of paths edits, or cannot edit. */
const textGroups = (edited: string): GroupSpec[] => [
  { effect: "keep", title: "Text that cannot be edited" },
  { effect: "update_text", title: `Text edited to ${edited}` },
];

/** Returns the groups of an edit or move whose moved channel is subject. */
const pathGroups = (
  subject: PathSubject,
  edited: string,
  countOf: (effect: impact.Effect) => number,
): GroupSpec[] => {
  const oneRetarget = countOf("retarget") === 1;
  const oneHeal = countOf("delete") === 1;
  return [
    ...textGroups(edited),
    {
      effect: "retarget",
      title: oneRetarget
        ? `Reconnects to ${subject.one}`
        : `Reconnect to ${subject.many}`,
      note: `${
        oneRetarget
          ? `It shows a deleted channel at the new path, so it will show ${subject.one}.`
          : `Each one shows a deleted channel at ${subject.path}, so it will show ${subject.many}.`
      } Clear "${RECONNECT_LABEL}" to keep the deleted channel.`,
    },
    {
      effect: "delete",
      title: oneHeal
        ? `Older deleted channel replaced by ${subject.one}`
        : `Older deleted channels replaced by ${subject.many}`,
    },
  ];
};

const pathDescription = (text: string, changes: boolean): string =>
  changes ? `${text} ${CHANGES_BELOW}` : text;

const editDescription = (change: Change): string =>
  change.type === "edit_channel" && change.dataType != null
    ? `Changes the handle of the channel, and its data type to ${change.dataType.toString()}.`
    : "Changes the handle of the channel.";

const tierDescription = (change: Change): string =>
  change.type === "move_to_tier" && change.project != null
    ? "Only the records of a project can use its channels."
    : "Every project can use global channels.";

/** Says what an import does with the time channels whose replacements it lists. */
const replacedNote = (one: boolean): string =>
  one
    ? "The update to v0.63 removed the time channel that the file names. The import " +
      "uses this channel in its place."
    : "The update to v0.63 removed the time channels that the file names. The import " +
      "uses these channels in their place.";

/** Says what an import does with the time channels that it can only list by key. */
const pathlessNote = (one: boolean): string =>
  one
    ? "The update to v0.63 removed the time channel with this key. The import chooses " +
      "what to use in its place."
    : "The update to v0.63 removed the time channels with these keys. The import " +
      "chooses what to use in their place.";

export const IMPORT_TOO_LARGE = "The file is larger than the Core takes.";

const CHANGE_SPECS: Record<Change["type"], ChangeSpec> = {
  delete: {
    icon: <Icon.Channel />,
    breadcrumb: "Channel.Delete",
    noun: "delete",
    verb: "Delete",
    destructive: true,
    message: (names) => nameOrCount(names, "Delete channel", "Delete", "channels"),
    description: (names, empty) => {
      const one = names.length === 1;
      const text = one
        ? "Deletes the channel and its data."
        : "Deletes the channels and their data.";
      if (!empty) return `${text} ${PERMANENT}`;
      return `${text} Nothing else uses ${one ? "it" : "them"}. ${PERMANENT}`;
    },
    failure: (names) =>
      names.length === 1 ? "Failed to delete channel" : "Failed to delete channels",
    denied: (names) =>
      nameOrCount(names, "Cannot delete channel", "Cannot delete", "channels"),
    groups: (plural) => [
      { effect: "restrict", title: "Blocks the delete" },
      { effect: "cascade", title: plural ? "Deleted with them" : "Deleted with it" },
      { effect: "detach", title: plural ? "Loses a channel" : "Loses the channel" },
      {
        effect: "keep",
        title: plural ? "Text that still names them" : "Text that still names it",
      },
      {
        effect: "delete",
        title: plural ? "Older deleted channels" : "Older deleted channel",
        note: plural ? NO_RECONNECT : NO_RECONNECT_ONE,
      },
    ],
    kept: keptOf,
    applyEmpty: false,
  },
  delete_groups: {
    icon: GROUP_ICON,
    breadcrumb: "Folder.Delete",
    noun: "delete",
    verb: "Delete",
    destructive: true,
    message: (names) => nameOrCount(names, "Delete folder", "Delete", "folders"),
    description: (names) =>
      `${names.length === 1 ? "Deletes the folder." : "Deletes the folders."} ${PERMANENT}`,
    failure: (names) =>
      names.length === 1 ? "Failed to delete folder" : "Failed to delete folders",
    denied: (names) =>
      nameOrCount(names, "Cannot delete folder", "Cannot delete", "folders"),
    groups: (_, countOf) => {
      const one = countOf("delete") === 1;
      return [
        {
          effect: "delete",
          title: one ? "Older deleted channel" : "Older deleted channels",
          note: one ? NO_RECONNECT_ONE : NO_RECONNECT,
        },
      ];
    },
    kept: (count) => keptOf(count, true),
    applyEmpty: true,
  },
  ungroup_groups: {
    icon: GROUP_ICON,
    breadcrumb: "Folder.Delete",
    noun: "delete",
    verb: "Delete",
    destructive: false,
    message: (names) => nameOrCount(names, "Delete folder", "Delete", "folders"),
    description: (names, _, changes) =>
      pathDescription(
        names.length === 1
          ? "Moves what the folder holds to its parent, then deletes the folder."
          : "Moves what the folders hold to their parents, then deletes the folders.",
        changes,
      ),
    failure: (names) =>
      names.length === 1 ? "Failed to delete folder" : "Failed to delete folders",
    denied: (names) =>
      nameOrCount(names, "Cannot delete folder", "Cannot delete", "folders"),
    groups: (_, countOf) => {
      const oneDrop = countOf("drop") === 1;
      const oneRetarget = countOf("retarget") === 1;
      const oneHeal = countOf("delete") === 1;
      return [
        ...textGroups("the new paths"),
        {
          effect: "drop",
          title: oneDrop
            ? "Older deleted channel that cannot move"
            : "Older deleted channels that cannot move",
          note: oneDrop
            ? `The parent already holds its handle, so the move deletes it. ${NO_RECONNECT_ONE}`
            : `The parent already holds each handle, so the move deletes them. ${NO_RECONNECT}`,
        },
        {
          effect: "retarget",
          title: oneRetarget
            ? "Reconnects to a moved channel"
            : "Reconnect to moved channels",
          note: oneRetarget
            ? "It shows a deleted channel at the path that a moved channel takes, so it " +
              "will show the moved channel."
            : "Each one shows a deleted channel at a path that a moved channel takes, " +
              "so it will show that moved channel.",
        },
        {
          effect: "delete",
          title: oneHeal
            ? "Older deleted channel replaced by a moved channel"
            : "Older deleted channels replaced by moved channels",
        },
      ];
    },
    kept: (count) => keptOf(count, true),
    applyEmpty: true,
  },
  edit_channel: {
    icon: <Icon.Channel />,
    breadcrumb: "Channel.Change handle",
    noun: "change",
    verb: "Change",
    destructive: false,
    message: (names, to) => `Change handle of channel ${names[0]} to ${to}`,
    description: (_, __, changes, change) =>
      pathDescription(editDescription(change), changes),
    failure: () => "Failed to change handle of channel",
    denied: (names) => `Cannot change handle of channel ${names[0]}`,
    groups: (_, countOf) =>
      pathGroups(
        {
          one: "the changed channel",
          many: "the changed channel",
          path: "the new path",
        },
        "the new handle",
        countOf,
      ),
    kept: keptOf,
    applyEmpty: true,
    toggle: RECONNECT,
  },
  move_channels: {
    icon: <Icon.Channel />,
    breadcrumb: "Channel.Move",
    noun: "move",
    verb: "Move",
    destructive: false,
    message: (names, to) =>
      `${nameOrCount(names, "Move channel", "Move", "channels")} ${destinationOf(to, names.length > 1)}`,
    description: (names, _, changes) =>
      pathDescription(
        names.length === 1 ? "Moves the channel." : "Moves the channels.",
        changes,
      ),
    failure: (names) =>
      names.length === 1 ? "Failed to move channel" : "Failed to move channels",
    denied: (names) =>
      nameOrCount(names, "Cannot move channel", "Cannot move", "channels"),
    groups: (plural, countOf) =>
      pathGroups(
        plural ? MOVED_CHANNELS : MOVED_CHANNEL,
        plural ? "the new paths" : "the new path",
        countOf,
      ),
    kept: keptOf,
    applyEmpty: true,
    toggle: RECONNECT,
  },
  edit_group: {
    icon: GROUP_ICON,
    breadcrumb: "Folder.Change handle",
    noun: "change",
    verb: "Change",
    destructive: false,
    message: (names, to) => `Change handle of folder ${names[0]} to ${to}`,
    description: (_, __, changes) =>
      pathDescription(
        "Changes the handle of the folder, and so the path of each channel in it.",
        changes,
      ),
    failure: () => "Failed to change handle of folder",
    denied: (names) => `Cannot change handle of folder ${names[0]}`,
    groups: (_, countOf) => pathGroups(MOVED_CHANNELS, "the new paths", countOf),
    kept: (count) => keptOf(count, true),
    applyEmpty: true,
    toggle: RECONNECT,
  },
  move_groups: {
    icon: GROUP_ICON,
    breadcrumb: "Folder.Move",
    noun: "move",
    verb: "Move",
    destructive: false,
    message: (names, to) =>
      `${nameOrCount(names, "Move folder", "Move", "folders")} ${destinationOf(to, names.length > 1)}`,
    description: (names, _, changes) =>
      pathDescription(
        names.length === 1
          ? "Moves the folder, which changes the path of each channel in it."
          : "Moves the folders, which changes the path of each channel in them.",
        changes,
      ),
    failure: (names) =>
      names.length === 1 ? "Failed to move folder" : "Failed to move folders",
    denied: (names) =>
      nameOrCount(names, "Cannot move folder", "Cannot move", "folders"),
    groups: (_, countOf) => pathGroups(MOVED_CHANNELS, "the new paths", countOf),
    kept: (count) => keptOf(count, true),
    applyEmpty: true,
    toggle: RECONNECT,
  },
  move_to_tier: {
    icon: <Icon.Channel />,
    breadcrumb: "Channel.Move",
    noun: "move",
    verb: "Move",
    destructive: false,
    message: (names, to) => `${nameOrCount(names, "Move", "Move", "records")} to ${to}`,
    description: (_, __, changes, change) =>
      pathDescription(tierDescription(change), changes),
    failure: (names) =>
      nameOrCount(names, "Failed to move", "Failed to move", "records"),
    denied: (names) => nameOrCount(names, "Cannot move", "Cannot move", "records"),
    groups: (_, countOf) => pathGroups(MOVED_CHANNELS, "the new paths", countOf),
    kept: (count) => keptOf(count, true),
    applyEmpty: true,
    toggle: RECONNECT,
  },
  import: {
    icon: <Icon.Import />,
    breadcrumb: "Import",
    noun: "import",
    verb: "Import",
    destructive: false,
    message: (names) => `Import ${names[0]}`,
    description: (_, empty) =>
      empty
        ? "Imports the file."
        : "Check the channels below before you import the file.",
    failure: (names) => `Failed to import ${names[0]}`,
    denied: (names) => `Cannot import ${names[0]}`,
    tooLarge: IMPORT_TOO_LARGE,
    groups: (_, countOf, toggledOf, pathlessOf) => {
      const oneLink = countOf("keep") === 1;
      const oneDrop = countOf("drop") === 1;
      const oneDetach = countOf("detach") === 1;
      const oneRetarget = countOf("retarget") === 1;
      const pathless = pathlessOf("retarget");
      const replaced = countOf("retarget") - pathless;
      const linked = oneLink
        ? "The file names the channel by key. On this Core, the key can name a " +
          "different channel."
        : "The file names these channels by key. On this Core, a key can name a " +
          "different channel.";
      // Only a task keeps each linked channel, so it offers no check.
      const keptByTask = oneLink
        ? "The task keeps the channel. To change it, edit the task after the import."
        : "The task keeps each channel. To change one, edit the task after the import.";
      const removable = oneLink
        ? `Check "${REMOVE_LABEL}" to import without the channel.`
        : `Check "${REMOVE_LABEL}" on a channel to import without it.`;
      return [
        {
          effect: "keep",
          title: oneLink ? "Channel linked by key" : "Channels linked by key",
          note: `${linked} ${toggledOf("keep") === 0 ? keptByTask : removable}`,
        },
        {
          effect: "retarget",
          title: oneRetarget
            ? "Time channel with a replacement"
            : "Time channels with a replacement",
          note: [
            ...(replaced > 0 ? [replacedNote(replaced === 1)] : []),
            ...(pathless > 0 ? [pathlessNote(pathless === 1)] : []),
          ].join(" "),
        },
        {
          effect: "drop",
          title: oneDrop ? "Key with no channel" : "Keys with no channel",
          note: oneDrop
            ? "No channel on this Core has the key, so the import leaves it out."
            : "No channel on this Core has these keys, so the import leaves them out.",
        },
        {
          effect: "detach",
          title: oneDetach ? "Key with no channel" : "Keys with no channel",
          note: oneDetach
            ? "No channel on this Core has the key, so the task keeps its slot with no " +
              "channel."
            : "No channel on this Core has these keys, so the task keeps their slots " +
              "with no channel.",
        },
      ];
    },
    kept: keptOf,
    applyEmpty: true,
    toggle: REMOVE,
    outcome: "whether the file imported",
  },
};

/** Says that the handle of the renamed record follows its name. */
const followText = (follow?: impact.Follow): string =>
  follow == null || follow.stays ? "" : ` The handle becomes ${follow.handle}.`;

/** The specs of an edit that sets a name and no handle. */
const RENAME_SPECS = {
  edit_channel: {
    ...CHANGE_SPECS.edit_channel,
    breadcrumb: "Channel.Rename",
    noun: "rename",
    verb: "Rename",
    message: (names, to) => `Rename channel ${names[0]} to ${to}`,
    description: (_, __, changes, ___, follow) =>
      pathDescription(`Renames the channel.${followText(follow)}`, changes),
    failure: () => "Failed to rename channel",
    denied: (names) => `Cannot rename channel ${names[0]}`,
    groups: (_, countOf) =>
      pathGroups(
        {
          one: "the renamed channel",
          many: "the renamed channel",
          path: "the new path",
        },
        "the new handle",
        countOf,
      ),
  },
  edit_group: {
    ...CHANGE_SPECS.edit_group,
    breadcrumb: "Folder.Rename",
    noun: "rename",
    verb: "Rename",
    message: (names, to) => `Rename folder ${names[0]} to ${to}`,
    description: (_, __, changes, ___, follow) =>
      pathDescription(`Renames the folder.${followText(follow)}`, changes),
    failure: () => "Failed to rename folder",
    denied: (names) => `Cannot rename folder ${names[0]}`,
  },
} satisfies Partial<Record<Change["type"], ChangeSpec>>;

/** Returns whether change sets the handle of a record. */
const setsHandle = (change: Change): boolean =>
  "handle" in change && change.handle != null;

const specOf = (change: Change): ChangeSpec =>
  (change.type === "edit_channel" || change.type === "edit_group") &&
  !setsHandle(change)
    ? RENAME_SPECS[change.type]
    : CHANGE_SPECS[change.type];

/**
 * Returns the new handle or name of an edit, or the path of the group that a move goes
 * to, which the caller gives.
 */
const toOf = (change: Change, to: string | undefined): string | undefined =>
  change.type === "edit_channel" || change.type === "edit_group"
    ? (change.handle ?? change.name)
    : to;

/** The names that the title gives the records of a change and where a move goes. */
interface Heading {
  names: string[];
  to?: string;
}

/**
 * Returns the records that change deletes, moves, or edits, in key order. An import
 * returns none, since it creates its records.
 */
const subjectsOf = (change: Change): resource.ID[] => {
  switch (change.type) {
    case "import":
      return [];
    case "delete":
      return change.records;
    case "delete_groups":
    case "ungroup_groups":
    case "move_groups":
      return change.groups.map((key) => group.resourceID(key));
    case "move_channels":
      return change.channels.map((key) => channel.resourceID(key));
    case "move_to_tier":
      return [
        ...change.groups.map((key) => group.resourceID(key)),
        ...change.channels.map((key) => channel.resourceID(key)),
      ];
    case "edit_channel":
      return [channel.resourceID(change.channel)];
    case "edit_group":
      return [group.resourceID(change.group)];
  }
};

// The reads below skip the client cache for channels and groups, since the change
// stream can deliver another viewer's change after the Core refused the apply for it.

/**
 * Returns the text that names each record of ids that the Core finds, by the ID's
 * string: its handle when the change edits handles, else its name.
 */
const retrieveNames = async (
  client: Client,
  ids: resource.ID[],
  byHandle = false,
): Promise<Map<string, string>> => {
  const keysOf = (type: resource.Type): string[] =>
    ids.filter((id) => id.type === type).map(({ key }) => key);
  const channels = keysOf("channel").map(Number);
  const groups = keysOf("group");
  const others = ids.filter(({ type }) => type !== "channel" && type !== "group");
  const [foundChannels, foundGroups, foundOthers] = await Promise.all([
    channels.length === 0
      ? []
      : client.channels.store.retrieve(channels, { refresh: true }),
    groups.length === 0 ? [] : client.groups.store.retrieve(groups, { refresh: true }),
    others.length === 0 ? [] : client.resources.retrieve(others),
  ]);
  return new Map<string, string>([
    ...foundChannels.map((ch): [string, string] => [
      resource.idToString(channel.resourceID(ch.key)),
      byHandle ? ch.handle : channel.displayName(ch),
    ]),
    ...foundGroups.map(({ key, name, handle }): [string, string] => [
      resource.idToString(group.resourceID(key)),
      byHandle ? handle : name,
    ]),
    ...foundOthers.map(({ id, name }): [string, string] => [
      resource.idToString(id),
      name,
    ]),
  ]);
};

/**
 * Returns the names of the group with key and of each group above it, from the top, or
 * undefined when a group on the path is gone. Each group on the path is read once from
 * the Core, and a group that a read places on the path is read next.
 */
const retrievePath = async (
  client: Client,
  key: group.Key,
): Promise<string | undefined> => {
  const read = new Set<group.Key>();
  for (;;) {
    const { groups, complete } = client.groups.getCachedChain(key);
    const keys = groups.map((g) => g.key);
    const last = groups.at(-1);
    if (!complete) keys.push(last?.parent?.key ?? key);
    const unread = keys.filter((k) => !read.has(k));
    if (unread.length === 0) {
      if (!complete) return undefined;
      return groups
        .map(({ name }) => name)
        .reverse()
        .join(".");
    }
    await client.groups.store.retrieve(unread, { refresh: true });
    for (const k of unread) read.add(k);
  }
};

/**
 * Returns the path of the group, or the name of the project, that change moves its
 * records into, as the Core holds it now. Any other change returns undefined.
 */
const retrieveInto = async (
  client: Client,
  change: Change,
): Promise<string | undefined> => {
  let into: group.Key | undefined;
  if (change.type === "move_channels") into = change.group;
  else if (change.type === "move_groups") into = change.parent;
  else if (change.type === "move_to_tier" && change.project != null) {
    const id = project.resourceID(change.project);
    return (await retrieveNames(client, [id])).get(resource.idToString(id));
  }
  return into == null ? undefined : await retrievePath(client, into);
};

/**
 * Returns the names of the records of change as the Core holds them now, and the path
 * of the group that a move goes to. A record or a path that the Core no longer finds
 * keeps its text from shown, the heading that the dialog shows. An import keeps all of
 * shown, since it names no record that exists yet.
 */
const retrieveHeading = async (
  client: Client,
  change: Change,
  shown: Heading,
): Promise<Heading> => {
  const ids = subjectsOf(change);
  if (ids.length === 0) return shown;
  const [names, to] = await Promise.all([
    retrieveNames(client, ids, setsHandle(change)),
    retrieveInto(client, change),
  ]);
  return {
    names: ids.map((id, i) => names.get(resource.idToString(id)) ?? shown.names[i]),
    to: to ?? shown.to,
  };
};

/** Picks maps the text form of the record of each picked entry to its pick. */
type Picks = Record<string, impact.Effect>;

const recordKey = (e: impact.Entry): string => resource.idToString(e.record);

/** Returns whether the user can clear the blocker e in the dialog, with a selector. */
const isPickable = (e: impact.Entry): boolean => e.choices.includes("drop");

/** Returns the choices that the entries of each record of plan offer, by record. */
const choicesOf = (plan: impact.Plan): Map<string, Set<impact.Effect>> => {
  const choices = new Map<string, Set<impact.Effect>>();
  for (const e of plan.entries) {
    const offered = map.getOrInsert(
      choices,
      recordKey(e),
      () => new Set<impact.Effect>(),
    );
    for (const c of e.choices) offered.add(c);
  }
  return choices;
};

/**
 * Returns the plan that plan marks its new entries against: shown, the plan of an apply
 * that the Core refused, when there is one. Else onScreen, the plan on screen, when
 * plan takes back a pick of picks that the user made on it: plan lists the record of
 * the pick, but no entry of it offers the pick, as when another client deleted a
 * channel that an import entry names. A record that plan does not list takes back
 * nothing, since the user's own picks can remove it. Else null.
 */
const againstOf = (
  plan: impact.Plan,
  picks: Picks,
  shown: impact.Plan | null,
  onScreen: impact.Plan | null,
): impact.Plan | null => {
  if (shown != null) return shown;
  const choices = choicesOf(plan);
  const takesBack = Object.entries(picks).some(([key, effect]) => {
    const offered = choices.get(key);
    return offered != null && !offered.has(effect);
  });
  return takesBack ? onScreen : null;
};

const picksOf = (picks: Picks): impact.Pick[] =>
  Object.entries(picks).map(([key, effect]) => ({
    record: resource.parseID(key),
    effect,
  }));

const blockedOf = (count: number, { noun }: ChangeSpec): string =>
  count === 1 ? `1 record blocks the ${noun}` : `${count} records block the ${noun}`;

/** Returns what to do about count blockers. Each is a task, which the user can pick. */
const blockedNextOf = (count: number): string => {
  const pick = `Select "${CHOICE_NAMES.drop}" or "${CHOICE_NAMES.delete}"`;
  return count === 1 ? `${pick}, or cancel.` : `${pick} on each one, or cancel.`;
};

/** What failed: listing the records, or the change itself. */
type Step = "plan" | "apply";

const deniedReasonOf = (step: Step, { noun }: ChangeSpec): string =>
  step === "plan"
    ? `Your role cannot see a record that this ${noun} touches. Ask an admin for ` +
      "access, then try again."
    : `Your role cannot see or change a record that this ${noun} touches. Ask an ` +
      `admin for access or to ${noun} it for you, or cancel.`;

const unreachableOf = (step: Step, { verb }: ChangeSpec): string =>
  step === "plan"
    ? "Check the connection to the Core, then try again."
    : `Check the connection to the Core, then press ${verb} again.`;

/**
 * The next step when the Core may have the change but no answer came back. A browser
 * cannot tell a Core that is down from one that got the change, so this covers both.
 */
const unansweredOf = ({
  noun,
  verb,
  outcome = "the Channels list",
}: ChangeSpec): string =>
  `The Core can still apply the ${noun}, or it did not get it. Check the connection ` +
  `to the Core and ${outcome} before you press ${verb} again.`;

/**
 * Returns why the Core answered with the HTTP status of err, in our words, since the
 * text of err names the transport and the route.
 */
const statusReasonOf = (err: HTTPStatusError): string => {
  if (err.status >= 500) return `The Core failed to answer (HTTP ${err.status}).`;
  return `The Core refused the request (HTTP ${err.status}).`;
};

/** HTTP statuses under 500 that a later request can pass: a timeout, a rate limit. */
const RETRYABLE_STATUSES = new Set([408, 429]);

/**
 * Reports whether a plan that failed with err fails the same way when it plans again.
 */
const repeats = (err: unknown): boolean =>
  ValidationError.matches(err) ||
  (err instanceof HTTPStatusError &&
    err.status < 500 &&
    !RETRYABLE_STATUSES.has(err.status));

/** Reports whether err leaves the Core holding a request that it can still apply. */
const unanswered = (err: unknown): boolean =>
  Timeout.matches(err) || (err instanceof Unreachable && err.delivered);

/**
 * Returns why err failed step: our sentence with the next step when one helps, then the
 * error's own text and cause chain, as Status.fromException gives them. A denial gives
 * our sentence alone, since its text names users and records by key, and so does an
 * HTTP status.
 */
const reasonOf = (err: unknown, step: Step, spec: ChangeSpec): string => {
  if (AccessDeniedError.matches(err)) return deniedReasonOf(step, spec);
  if (TooLargeError.matches(err))
    return (
      spec.tooLarge ?? `This ${spec.noun} is larger than the Core takes in one request.`
    );
  if (err instanceof HTTPStatusError) return statusReasonOf(err);
  if (PathError.matchExact(err)) {
    // The path of an edit or a move is the position of a record, the field it sets, or
    // both. The text of any other path keeps it, since it can point into an imported
    // file.
    const path = err.path.join(".");
    const { message } = err.error;
    if (/^\d+$/.test(path)) return strings.startSentence(message);
    const field = /^(?:\d+\.)?(handle|name)$/.exec(path)?.[1];
    if (field != null) return Flux.refusalText(field, message);
  }
  const { description } = Status.fromException(err, "");
  if (!isConnectionError(err)) return description;
  if (step === "apply" && unanswered(err))
    return `${unansweredOf(spec)} ${description}`;
  return `${unreachableOf(step, spec)} ${description}`;
};

/** A plan with the records it names, as the dialog shows it. */
interface View {
  plan: impact.Plan;
  resources: Map<string, resource.Resource>;
  /** fresh holds each record that the plan lists and the plan before it did not. */
  fresh: Set<string>;
  /**
   * heading holds the names of the change's records as they were after the Core refused
   * a stale plan, since another viewer can have renamed or moved them.
   */
  heading?: Heading;
}

/**
 * Returns plan without each calculation that goes with its output. The Console shows
 * the two as one channel, so the calculation is not another record to the user.
 */
const withoutParts = (plan: impact.Plan): impact.Plan => ({
  ...plan,
  entries: plan.entries.filter(
    (e) => e.record.type !== "calculation" || e.effect !== "cascade",
  ),
});

/**
 * Returns the name to show for a record. A retention rule, and the status that the Core
 * sets for a record, have the name of that record, which others holds.
 */
const labelOf = ({ id, name }: resource.Resource, others: Set<string>): string => {
  if (id.type === "retention_rule") return `Retention rule of ${name}`;
  if (id.type === "status" && others.has(name)) return `Status of ${name}`;
  return name;
};

/**
 * Returns the view of plan for change, with the records that its entries name. An entry
 * with a path shows its path, a deleted channel's or an import key's, so it names no
 * record to retrieve. An import key with no choices has no channel to retrieve. When
 * the Core refused previous, the plan that the user saw, a record that previous does
 * not list is fresh, and the view holds the current names of the change's records.
 * Otherwise the records keep their names from shown, the heading that the dialog shows.
 */
const createView = async (
  client: Client,
  change: Change,
  plan: impact.Plan,
  previous: impact.Plan | null,
  shown: Heading,
): Promise<View> => {
  const ids = plan.entries
    .filter((e) => e.path == null && (change.type !== "import" || e.choices.length > 0))
    .map((e) => e.record);
  const [found, heading] = await Promise.all([
    ids.length === 0 ? [] : client.resources.retrieve(ids),
    previous == null ? undefined : retrieveHeading(client, change, shown),
  ]);
  const others = new Set((heading ?? shown).names);
  for (const { id, name } of found) if (id.type !== "status") others.add(name);
  const fresh = new Set<string>();
  if (previous != null) {
    const listed = new Set(previous.entries.map(recordKey));
    for (const e of plan.entries)
      if (!listed.has(recordKey(e))) fresh.add(recordKey(e));
  }
  return {
    plan,
    resources: new Map(
      found.map((r) => [resource.idToString(r.id), { ...r, name: labelOf(r, others) }]),
    ),
    fresh,
    heading,
  };
};

interface ResolvedEntry {
  key: string;
  entry: impact.Entry;
  resource?: resource.Resource;
  fresh: boolean;
}

/**
 * Icons for the records that no tree item shows, such as a channel's status or a
 * channel that an entry shows by its path.
 */
const TYPE_ICONS: Partial<Record<resource.Type, Icon.FC>> = {
  status: Icon.Status,
  channel: Icon.Channel,
  calculation: Icon.Calculation,
  retention_rule: Icon.Time,
};

/** Returns the name of the record of r, or the path of the channel that it names. */
const nameOf = (r: Pick<ResolvedEntry, "entry" | "resource">): string =>
  r.resource?.name ?? r.entry.path ?? r.entry.record.key;

/**
 * Splits path into its folders, with the last separator, and the name of the channel,
 * so the folders can show dimmed. A path with no folder has no folders.
 */
const splitPath = (path: string): [string | null, string] => {
  const end = path.lastIndexOf(".") + 1;
  return end === 0 ? [null, path] : [path.slice(0, end), path.slice(end)];
};

/** Orders entries by name, then by record, so equal names keep one order. */
const ENTRY_ORDER = compare.chain<ResolvedEntry>(
  compare.by(nameOf, compare.natural),
  compare.by((r) => r.key),
);

/** Returns the rule that a write breaks when it leaves a link between projects. */
const brokenRule = (err: unknown): string | null => {
  const cause = PathError.matchExact(err) ? err.error : err;
  if (GlobalLinkError.matches(cause))
    return "A global record can use only global records.";
  if (CrossedLinkError.matches(cause))
    return "A project cannot use another project's records.";
  return null;
};

/** Says that an apply of the records with names failed. */
const failureOf = (err: unknown, names: string[], spec: ChangeSpec): string => {
  if (AccessDeniedError.matches(err)) return spec.denied(names);
  if (unanswered(err)) return "No answer from the Core";
  return brokenRule(err) ?? spec.failure(names);
};

interface FooterStatus {
  variant: "error" | "loading";
  message: string;
  description?: string;
}

const UPDATING: FooterStatus = { variant: "loading", message: "Updating the records" };

/** Matches the checks and the selector triggers of the picks, in document order. */
const PICK_CONTROLS = `.${CSS.BE("impact", "pick")} :is(input, button)`;

/** The mark of a record that blocked a delete. */
const USES = "Uses the channel";
/** STOPS names the stop of a running task that a pick deletes, before the delete. */
const STOPS = "A running task stops first.";
/** STAYS_STOPPED names the stop of a running task that a pick drops a channel from. */
const STAYS_STOPPED = "A running task stops and stays stopped.";

/** The note of each pick that stops a running task. */
const TASK_NOTES: Partial<Record<impact.Effect, string>> = {
  drop: STAYS_STOPPED,
  delete: STOPS,
};

/** The short label of each note, which its record shows. */
const NOTE_LABELS: Record<impact.Note, string> = {
  bare_rebind: "Bare name",
  unparsed: "Text has errors",
};

const NOTE_ORDER: impact.Note[] = ["bare_rebind", "unparsed"];

/** Returns what note means for its record, under a change named by noun. */
const noteTextOf = (note: impact.Note, noun: string): string => {
  switch (note) {
    case "bare_rebind":
      return (
        "The text names a channel without its folder, so its next compile can bind " +
        "another channel with that handle."
      );
    case "unparsed":
      return `The text does not parse, so the ${noun} edits it word by word. Check it after the ${noun}.`;
  }
};

/** Says why the record of a pick control blocks, or what else its pick does. */
interface PickNotes {
  /** mark says why the record blocks, after a delete that did not pick it. */
  mark?: string;
  /** note names what the pick does besides the delete, such as a stop. */
  note?: string;
}

/** Returns the id of the text that describes the pick control of id. */
const describedByOf = (id: string, { mark, note }: PickNotes): string | undefined =>
  mark != null ? `${id}-mark` : note != null ? `${id}-note` : undefined;

interface PickFrameProps extends PickNotes {
  /** id is the id of the pick control, which the notes take their ids from. */
  id: string;
  children: ReactNode;
}

/**
 * Lays out a pick control after its mark and note. The notes are hidden from a screen
 * reader, which reads them once, as the control's description.
 */
const PickFrame = ({ id, mark, note, children }: PickFrameProps): ReactElement => (
  <Flex.Box x align="center" gap="small" className={CSS.BE("impact", "pick")}>
    {mark != null && (
      <Text.Text
        id={`${id}-mark`}
        level="small"
        aria-hidden
        className={CSS.BE("impact", "error")}
      >
        {mark}
      </Text.Text>
    )}
    {note != null && (
      <Text.Text id={`${id}-note`} level="small" color={9} aria-hidden>
        {note}
      </Text.Text>
    )}
    {children}
  </Flex.Box>
);

interface CheckProps extends PickNotes {
  label: string;
  /** nameID is the id of the text that names the record, read before the label. */
  nameID?: string;
  picked: boolean;
  indeterminate?: boolean;
  disabled: boolean;
  onChange: (picked: boolean) => void;
}

const Check = ({
  label,
  nameID,
  picked,
  indeterminate,
  disabled,
  onChange,
  ...notes
}: CheckProps): ReactElement => {
  const id = useId();
  return (
    <PickFrame id={id} {...notes}>
      <Flex.Box x align="center" gap="small" className={CSS.BE("impact", "control")}>
        <Input.Checkbox
          id={id}
          className={CSS.BE("impact", "box")}
          aria-labelledby={nameID == null ? `${id}-label` : `${nameID} ${id}-label`}
          aria-describedby={describedByOf(id, notes)}
          value={picked}
          indeterminate={indeterminate}
          disabled={disabled}
          onChange={onChange}
        />
        <Text.Text
          el="label"
          id={`${id}-label`}
          htmlFor={id}
          level="small"
          aria-hidden
          className={CSS.cls(CSS.BE("impact", "label"), disabled && CSS.M("disabled"))}
        >
          {label}
        </Text.Text>
      </Flex.Box>
    </PickFrame>
  );
};

/** The name of each pick that a selector offers. */
const CHOICE_NAMES = {
  cancel: "Blocks the delete",
  drop: "Remove from task",
  delete: "Delete task",
} as const satisfies Partial<Record<impact.Effect, string>>;

type Choice = keyof typeof CHOICE_NAMES;

const CHOICE_ORDER: Choice[] = ["cancel", "drop", "delete"];

const CHOICE_ICONS: Record<Choice, Icon.ReactElement> = {
  cancel: <Icon.Lock />,
  drop: <Icon.Disconnect />,
  delete: <Icon.Delete />,
};

const choiceDescriptionOf = (choice: Choice, plural: boolean): string => {
  switch (choice) {
    case "cancel":
      return "Nothing is deleted.";
    case "drop":
      return plural
        ? "The task stays without each entry that uses a deleted channel."
        : "The task stays without each entry that uses the channel.";
    case "delete":
      return "The task is deleted too.";
  }
};

interface ChoiceSelectProps extends PickNotes {
  /** name names the record, read before the pick. */
  name: string;
  choices: impact.Effect[];
  value: impact.Effect;
  plural: boolean;
  disabled: boolean;
  onChange: (effect: impact.Effect) => void;
}

/** A selector for the pick of a record that offers a choice besides delete. */
const ChoiceSelect = ({
  name,
  choices,
  value,
  plural,
  disabled,
  onChange,
  ...notes
}: ChoiceSelectProps): ReactElement => {
  const id = useId();
  return (
    <PickFrame id={id} {...notes}>
      <Select.Simple<impact.Effect>
        className={CSS.BE("impact", "control")}
        value={value}
        onChange={onChange}
        resourceName="pick"
        allowNone={false}
        searchHidden
        variant="floating"
        disabled={disabled}
        triggerProps={{
          id,
          size: "small",
          // The trigger's name is this label, then the name of the pick.
          "aria-label": name,
          "aria-describedby": describedByOf(id, notes),
        }}
      >
        {CHOICE_ORDER.filter((c) => choices.includes(c)).map((c) => (
          <Select.Item<impact.Effect>
            key={c}
            itemKey={c}
            label={CHOICE_NAMES[c]}
            textValue={CHOICE_NAMES[c]}
          >
            {CHOICE_ICONS[c]}
            {CHOICE_NAMES[c]}
            <Select.ItemDescription>
              {choiceDescriptionOf(c, plural)}
            </Select.ItemDescription>
          </Select.Item>
        ))}
      </Select.Simple>
    </PickFrame>
  );
};

interface EntryProps {
  resolved: ResolvedEntry;
  /** toggle is the check of the change, which the entry shows when it switches it. */
  toggle?: Toggle;
  index: number;
  translate?: number;
  /** pick is the user's pick for the entry, cancel when there is none. */
  pick: impact.Effect;
  unpicked: boolean;
  plural: boolean;
  disabled: boolean;
  onPick: (keys: string[], effect: impact.Effect) => void;
}

/**
 * Returns the path of a channel as one span of text, with its folders dimmed. A text
 * element lays out each child apart and centers a lone element with no children, as it
 * does an icon.
 */
const pathText = (path: string): ReactElement => {
  const [folders, name] = splitPath(path);
  return (
    <span>
      {folders != null && (
        <span className={CSS.BE("impact", "folders")}>{folders}</span>
      )}
      {name}
    </span>
  );
};

const Entry = ({
  resolved: { key, entry, resource: res, fresh },
  toggle,
  index,
  translate,
  pick,
  unpicked,
  plural,
  disabled,
  onPick,
}: EntryProps): ReactElement => {
  const id = useId();
  const Item = Tree.useItems()[entry.record.type] ?? Tree.DefaultItem;
  const TypeIcon = TYPE_ICONS[entry.record.type];
  const name = nameOf({ entry, resource: res });
  const treeIcon = res == null ? undefined : Item.icon(res);
  const icon = treeIcon ?? (TypeIcon == null ? null : <TypeIcon />);
  const mark = unpicked ? USES : undefined;
  const note = entry.record.type === "task" ? TASK_NOTES[pick] : undefined;
  let control: ReactNode = null;
  if (entry.effect === "restrict")
    control = isPickable(entry) ? (
      <ChoiceSelect
        name={name}
        choices={entry.choices}
        value={pick}
        plural={plural}
        mark={mark}
        note={note}
        disabled={disabled}
        onChange={(effect) => onPick([key], effect)}
      />
    ) : (
      unpicked && (
        <Text.Text level="small" className={CSS.BE("impact", "error")}>
          {USES}
        </Text.Text>
      )
    );
  else if (toggle != null && toggles(toggle, entry))
    control = (
      <Check
        label={toggle.label}
        nameID={`${id}-name`}
        picked={pickedEffectOf(entry, pick) === toggle.checked}
        disabled={disabled}
        onChange={(v) =>
          onPick([key], pickFor(entry, v ? toggle.checked : toggle.cleared))
        }
      />
    );
  const notes = NOTE_ORDER.filter((n) => entry.notes.includes(n));
  return (
    <List.Item<string>
      itemKey={key}
      index={index}
      translate={translate}
      className={CSS.BE("impact", "entry")}
      align="center"
      gap="medium"
    >
      <span className={CSS.BE("impact", "icon")}>{icon}</span>
      <Text.Text
        id={`${id}-name`}
        overflow="fade"
        grow
        variant={res == null && entry.path == null ? "numeric" : undefined}
      >
        {res == null && entry.path != null ? pathText(entry.path) : name}
      </Text.Text>
      {notes.length > 0 && (
        <Text.Text level="small" color={9} className={CSS.BE("impact", "notes")}>
          {notes.map((n) => NOTE_LABELS[n]).join(", ")}
        </Text.Text>
      )}
      {fresh && <Badge.Badge status="warning">New</Badge.Badge>}
      {control}
    </List.Item>
  );
};

interface GroupProps {
  title: string;
  /** notes say what the group's effect and its records' notes mean, one per line. */
  notes: string[];
  entries: ResolvedEntry[];
  picks: Picks;
  unpicked: Set<string>;
  initiallyOpen: boolean;
  /** pickable is true for the records that block the delete, which the user picks. */
  pickable: boolean;
  plural: boolean;
  onPick: (keys: string[], effect: impact.Effect) => void;
  /** onPickAll picks delete on the records of keys, or puts back their picks. */
  onPickAll: (keys: string[], picked: boolean) => void;
  /** disabled locks every check of the group. */
  disabled: boolean;
  /** toggle is the check of the change, on each entry that it switches. */
  toggle?: Toggle;
}

const Group = ({
  title,
  notes,
  entries,
  picks,
  unpicked,
  initiallyOpen,
  pickable,
  plural,
  onPick,
  onPickAll,
  disabled,
  toggle,
}: GroupProps): ReactElement => {
  const [open, setOpen] = useState(initiallyOpen);
  const byKey = new Map(entries.map((e) => [e.key, e]));
  const { data, getItem } = List.useStaticData<string, record.Keyed<string>>({
    data: entries,
  });
  const checkable = pickable
    ? entries.filter((e) => e.entry.choices.includes("delete"))
    : [];
  const pickCount = checkable.length;
  const pickedCount = checkable.filter((e) => picks[e.key] === "delete").length;
  const scrolls = entries.length > DISPLAY_ITEMS;
  const choices = pickable && entries.some((e) => isPickable(e.entry));
  const toggled = entries.filter((e) => toggles(toggle, e.entry));
  const checkedCount =
    toggle == null
      ? 0
      : toggled.filter(
          ({ key, entry }) =>
            pickedEffectOf(entry, picks[key] ?? "cancel") === toggle.checked,
        ).length;
  // Each toggled entry of a group shows in the group of its default, so one pick fits
  // them all.
  const pickAll = (effect: impact.Effect): void => {
    if (toggled.length === 0) return;
    onPick(
      toggled.map(({ key }) => key),
      pickFor(toggled[0].entry, effect),
    );
  };
  return (
    <section
      className={CSS.cls(CSS.BE("impact", "group"), choices && CSS.M("choices"))}
      aria-label={title}
    >
      <Header.Group
        size="large"
        open={open}
        onOpenChange={setOpen}
        className={CSS.BE("impact", "heading")}
      >
        {title}
        <Text.Text level="tiny" color={9}>
          {entries.length}
        </Text.Text>
      </Header.Group>
      {open && pickable && pickCount > 1 && (
        <Flex.Box
          x
          align="center"
          justify="end"
          gap="small"
          className={CSS.BE("impact", "all")}
        >
          <Check
            label="Delete all too"
            picked={pickedCount === pickCount}
            indeterminate={pickedCount > 0 && pickedCount < pickCount}
            disabled={disabled}
            onChange={(v) =>
              onPickAll(
                checkable.map((e) => e.key),
                v,
              )
            }
          />
        </Flex.Box>
      )}
      {open && toggle != null && toggled.length > 1 && (
        <Flex.Box
          x
          align="center"
          justify="end"
          gap="small"
          className={CSS.BE("impact", "all")}
        >
          <Check
            label={`${toggle.label} all`}
            picked={checkedCount === toggled.length}
            indeterminate={checkedCount > 0 && checkedCount < toggled.length}
            disabled={disabled}
            onChange={(v) => pickAll(v ? toggle.checked : toggle.cleared)}
          />
        </Flex.Box>
      )}
      {open && (
        <List.Frame<string, record.Keyed<string>>
          data={data}
          getItem={getItem}
          itemHeight={ITEM_HEIGHT}
          virtual
        >
          <List.Scroll
            displayItems={DISPLAY_ITEMS}
            className={CSS.BE("impact", "scroll")}
            {...(scrolls && {
              tabIndex: 0,
              role: "region",
              "aria-label": `${title}, ${entries.length} records`,
            })}
          >
            <List.Items<string>>
              {({ key, index, translate }) => (
                <Entry
                  key={key}
                  resolved={byKey.get(key) as ResolvedEntry}
                  toggle={toggle}
                  index={index}
                  translate={translate}
                  pick={picks[key] ?? "cancel"}
                  unpicked={unpicked.has(key)}
                  plural={plural}
                  disabled={disabled}
                  onPick={onPick}
                />
              )}
            </List.Items>
          </List.Scroll>
        </List.Frame>
      )}
      {open &&
        notes.map((note) => (
          <Text.Text
            key={note}
            level="small"
            color={9}
            className={CSS.BE("impact", "note")}
          >
            {note}
          </Text.Text>
        ))}
    </section>
  );
};

interface EntriesProps extends Pick<
  GroupProps,
  "picks" | "unpicked" | "onPick" | "onPickAll" | "disabled"
> {
  view: View;
  spec: ChangeSpec;
  plural: boolean;
}

const Entries = ({ view, spec, plural, ...rest }: EntriesProps): ReactElement => {
  const many = view.plan.entries.length > MANY_ENTRIES;
  const { toggle } = spec;
  // An entry that the toggle switches stays in the group of its default whatever its
  // pick, so a check does not move it.
  const groupOf = (e: impact.Entry): impact.Effect =>
    toggles(toggle, e) ? (e.default ?? e.effect) : e.effect;
  const countOf = (effect: impact.Effect): number =>
    view.plan.entries.filter((e) => groupOf(e) === effect).length;
  const toggledOf = (effect: impact.Effect): number =>
    view.plan.entries.filter((e) => groupOf(e) === effect && toggles(toggle, e)).length;
  const pathlessOf = (effect: impact.Effect): number =>
    view.plan.entries.filter((e) => groupOf(e) === effect && e.path == null).length;
  const groups = spec.groups(plural, countOf, toggledOf, pathlessOf);
  const first = groups.find(({ effect }) => countOf(effect) > 0);
  return (
    <Flex.Box y gap="small" className={CSS.BE("impact", "entries")}>
      {groups.map(({ effect, title, note }) => {
        const members = view.plan.entries.filter((e) => groupOf(e) === effect);
        const notes = NOTE_ORDER.filter((n) =>
          members.some((e) => e.notes.includes(n)),
        );
        const lines = [
          ...(note == null ? [] : [note]),
          ...notes.map((n) => `${NOTE_LABELS[n]}: ${noteTextOf(n, spec.noun)}`),
        ];
        const entries = members
          .map((entry) => ({
            key: recordKey(entry),
            entry,
            resource: view.resources.get(recordKey(entry)),
            fresh: view.fresh.has(recordKey(entry)),
          }))
          .toSorted(ENTRY_ORDER);
        if (entries.length === 0) return null;
        const initiallyOpen = !many || effect === first?.effect;
        return (
          <Group
            key={effect}
            title={title}
            notes={lines}
            entries={entries}
            pickable={effect === "restrict"}
            toggle={toggle}
            plural={plural}
            initiallyOpen={initiallyOpen}
            {...rest}
          />
        );
      })}
    </Flex.Box>
  );
};

/** Request is the input of a plan. */
interface Request {
  picks: Picks;
}

/** Settled is the request that a plan answered, with why the plan failed. */
interface Settled {
  request: Request;
  error: string | null;
  /** invalid is true when the Core refused the request itself, so a retry fails too. */
  invalid: boolean;
}

/** Selection is what the user picked, and the plan request that the picks make. */
interface Selection {
  picks: Picks;
  /** saved holds the picks that "Delete all too" replaced, for its uncheck. */
  saved: Picks;
  /**
   * request is the input of the plan to show. Only a pick, a retry, or a refused token
   * sets it, so a plan that drops picks plans nothing more.
   */
  request: Request;
}

type SelectionAction =
  /** pick sets the pick of each record of keys, and cancel clears it. */
  | { type: "pick"; keys: string[]; effect: impact.Effect }
  /**
   * pickAll picks delete on each record of keys and saves the pick that it replaces, or
   * restores the saved picks.
   */
  | { type: "pickAll"; keys: string[]; picked: boolean }
  /** keep drops each pick that no entry of its record in the plan offers. */
  | { type: "keep"; plan: impact.Plan }
  /** request plans again with the current picks. */
  | { type: "request" };

const INITIAL_SELECTION: Selection = { picks: {}, saved: {}, request: { picks: {} } };

const updateSelection = (s: Selection, action: SelectionAction): Selection => {
  switch (action.type) {
    case "pick": {
      const picks = { ...s.picks };
      const saved = { ...s.saved };
      for (const key of action.keys) {
        if (action.effect === "cancel") delete picks[key];
        else picks[key] = action.effect;
        delete saved[key];
      }
      return { ...s, picks, saved, request: { picks } };
    }
    case "pickAll": {
      const picks = { ...s.picks };
      const saved = { ...s.saved };
      for (const key of action.keys)
        if (action.picked) {
          const prior = picks[key];
          if (prior != null && prior !== "delete") saved[key] = prior;
          picks[key] = "delete";
        } else {
          const prior = saved[key];
          if (prior == null) delete picks[key];
          else picks[key] = prior;
          delete saved[key];
        }
      return { ...s, picks, saved, request: { picks } };
    }
    case "keep": {
      const choices = choicesOf(action.plan);
      const offered = ([key, effect]: [string, impact.Effect]): boolean =>
        choices.get(key)?.has(effect) === true;
      const kept = Object.entries(s.picks).filter(offered);
      const keptSaved = Object.entries(s.saved).filter(offered);
      if (
        kept.length === Object.keys(s.picks).length &&
        keptSaved.length === Object.keys(s.saved).length
      )
        return s;
      return {
        ...s,
        picks: Object.fromEntries(kept),
        saved: Object.fromEntries(keptSaved),
      };
    }
    case "request":
      return { ...s, request: { picks: s.picks } };
  }
};

/** Returns whether the plan changes no record but the one that it edits. */
export const touchesNothing = (plan: impact.Plan): boolean =>
  plan.entries.length === 0 && plan.kept === 0;

const Dialog = ({
  change,
  names,
  to,
  onRefused,
  close,
}: Modals.ContentProps<DialogParams, impact.Plan>): ReactElement => {
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const spec = specOf(change);
  const [selection, dispatch] = useReducer(updateSelection, INITIAL_SELECTION);
  const { picks, request } = selection;
  // shownPlan is the plan that the user saw when the Core refused a stale token, which
  // the next plan marks its new entries against.
  const shownPlan = useRef<impact.Plan | null>(null);
  const [view, setView] = useState<View | null>(null);
  const [settled, setSettled] = useState<Settled | null>(null);
  // A plan runs until one answers the current request, which each pick, retry, and
  // refused token replaces.
  const answered = settled != null && settled.request === request;
  const planning = !answered;
  const planError = answered ? settled.error : null;
  const invalid = answered && settled.invalid;
  const [changed, setChanged] = useState(false);
  const [unpicked, setUnpicked] = useState<Set<string>>(() => new Set());
  const [applying, setApplying] = useState(false);
  const [footer, setFooter] = useState<FooterStatus | null>(null);
  const frameRef = useRef<HTMLDivElement>(null);
  const focused = useRef(false);
  const titleID = useId();
  // The checks lock while an apply runs, which takes the focus from a focused check. It
  // goes back once the apply ends.
  const refocus = useRef<HTMLElement | null>(null);
  useLayoutEffect(() => {
    if (applying) return;
    refocus.current?.focus();
    refocus.current = null;
  }, [applying]);
  // done holds the applied plan once the apply succeeds. A dialog that showed a
  // spinner, for the first plan or for a slow unseen apply, stays for that spinner's
  // minimum before it closes, so it never flashes.
  const [done, setDone] = useState<impact.Plan | null>(null);
  const busy = applying || done != null;
  Modals.useBusy(busy);
  // unseen is true while a first plan that touches nothing applies with no dialog. The
  // dialog shows only when that apply is slow or fails.
  const [unseen, setUnseen] = useState(false);
  const firstPlan = useRef(true);
  const unseenSlow = useSpinner(unseen && done == null);
  const listing = useSpinner(view == null && planError == null);
  useEffect(() => {
    if (done != null && !unseenSlow && !listing) close(done);
  }, [done, unseenSlow, listing, close]);
  // The modal stays pending until the first plan arrives or the spinner shows, so a
  // plan inside the spinner delay opens the dialog at its final size, and a change that
  // touches nothing draws no modal at all. Once shown, it stays shown, also while a
  // retry plans again.
  const ready = (view != null && !unseen) || planError != null || listing || unseenSlow;
  const [opened, setOpened] = useState(false);
  if (ready && !opened) setOpened(true);
  const drawn = Modals.usePending(!opened);
  const updating = useSpinner(planning && view != null);
  const plural = names.length > 1;
  // After the Core refused a stale plan, the text names the records as they are now.
  const heading = view?.heading;
  const named = heading?.names ?? names;
  const destination = heading == null ? to : heading.to;

  const apply = async (v: View) => {
    if (client == null) return;
    // Each pick but cancel clears its entry as a blocker, and cancel leaves no pick.
    const blockers = v.plan.entries.filter(
      (e) => e.effect === "restrict" && picks[recordKey(e)] == null,
    );
    if (blockers.length > 0) {
      setUnpicked(new Set(blockers.map(recordKey)));
      setFooter({
        variant: "error",
        message: blockedOf(blockers.length, spec),
        description: blockedNextOf(blockers.length),
      });
      return;
    }
    refocus.current =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;
    // The stack reads the dialog as busy before the request leaves, so an Escape or a
    // click cannot close the dialog while the change lands. An apply from the plan
    // effect runs outside an event, where React would commit the state later.
    flushSync(() => setApplying(true));
    setFooter(null);
    let applied: impact.Plan | null = null;
    let failure: unknown = null;
    try {
      applied = await client.impact.apply(change, {
        token: v.plan.token,
        picks: picksOf(picks),
      });
    } catch (e) {
      failure = e;
    }
    setApplying(false);
    if (applied != null) {
      for (const e of v.plan.entries)
        if (e.record.type === "task" && picks[recordKey(e)] === "drop")
          addStatus({
            variant: "success",
            name: nameOf({ entry: e, resource: v.resources.get(recordKey(e)) }),
            message: "Updated task",
            description:
              "Removed each entry that used a deleted channel. Start the task to use the change.",
          });
      setDone(applied);
      return;
    }
    if (!(failure instanceof PlanChangedError) && onRefused?.(failure) === true) {
      close();
      return;
    }
    setUnseen(false);
    if (!(failure instanceof PlanChangedError)) {
      setFooter({
        variant: "error",
        message: failureOf(failure, named, spec),
        description: reasonOf(failure, "apply", spec),
      });
      return;
    }
    // The Core refused a stale token. The plan effect loads the current plan once, with
    // its own failure text and Try again, and marks what is new against this plan.
    shownPlan.current = v.plan;
    setChanged(true);
    dispatch({ type: "keep", plan: impact.planOf(failure) });
    dispatch({ type: "request" });
  };

  useAsyncEffect(
    async (signal) => {
      if (client == null) return;
      let next: View | null = null;
      let failure: unknown = null;
      const shown = shownPlan.current;
      const onScreen = view?.plan ?? null;
      const current = heading ?? { names, to };
      let against: impact.Plan | null = null;
      try {
        const planned = withoutParts(
          await client.impact.plan(change, { picks: picksOf(request.picks) }),
        );
        against = againstOf(planned, request.picks, shown, onScreen);
        next = await createView(client, change, planned, against, current);
      } catch (e) {
        failure = e;
      }
      if (signal.aborted) return;
      if (next == null && onRefused?.(failure) === true) {
        close();
        return;
      }
      // Only the first plan can apply with no dialog. A retry after it failed waits for
      // a press, since the dialog already shows.
      const first = firstPlan.current;
      firstPlan.current = false;
      if (next == null) {
        setSettled({
          request,
          error: reasonOf(failure, "plan", spec),
          invalid: repeats(failure),
        });
        return;
      }
      shownPlan.current = null;
      const planned = next;
      setSettled({ request, error: null, invalid: false });
      if (against != null) setChanged(true);
      dispatch({ type: "keep", plan: planned.plan });
      setView((prev) => {
        if (prev == null || against != null) return planned;
        return { ...planned, fresh: prev.fresh, heading: prev.heading };
      });
      if (first && spec.applyEmpty && touchesNothing(planned.plan)) {
        setUnseen(true);
        await apply(planned);
      }
    },
    [client, change, request],
  );

  // The retry button unmounts, so focus moves to the modal's native dialog instead of
  // the page.
  const handleRetry = () => {
    frameRef.current?.closest("dialog")?.focus();
    dispatch({ type: "request" });
  };

  // A pick clears the marks that a blocked delete left on its records.
  const clearMarks = (keys: string[]) => {
    setUnpicked((prev) => {
      const next = new Set(prev);
      for (const key of keys) next.delete(key);
      return next;
    });
    setFooter(null);
  };

  const handlePick = (keys: string[], effect: impact.Effect) => {
    clearMarks(keys);
    dispatch({ type: "pick", keys, effect });
  };

  const handlePickAll = (keys: string[], picked: boolean) => {
    clearMarks(keys);
    dispatch({ type: "pickAll", keys, picked });
  };

  // A held spinner hides a failure until it ends, so the two never show together. A
  // failure shows where its spinner showed: the first plan's in the body, in place of
  // the list, and a later plan's in the footer, under the list it would update.
  const failure = listing || updating ? null : planError;
  const listFailed = failure != null && view == null;
  const shown = listing || listFailed ? null : view;
  const plan = shown?.plan;
  const status = updating ? UPDATING : footer;
  // Once the first records show, focus goes to the first pick control when a record
  // holds the change. Otherwise it stays on the dialog, so Enter never deletes, and a
  // Space never clears a pick that the change makes by default, such as a reconnect.
  useEffect(() => {
    if (focused.current || !drawn || shown == null) return;
    focused.current = true;
    if (!shown.plan.entries.some(({ effect }) => effect === "restrict")) return;
    frameRef.current?.querySelector<HTMLElement>(PICK_CONTROLS)?.focus();
  }, [drawn, shown]);
  const empty = plan != null && touchesNothing(plan);
  const changes = plan != null && plan.entries.some(({ effect }) => effect !== "keep");

  return (
    <Modal.Frame ref={frameRef} className={CSS.B("impact")} aria-labelledby={titleID}>
      <Modal.Header icon={spec.icon} closeDisabled={busy}>
        {spec.breadcrumb}
      </Modal.Header>
      <Modal.Body gap="medium" className={CSS.BE("impact", "body")}>
        {changed && (
          <Note.Note variant="warning" role="alert">
            <Text.Text level="small">
              These records changed. Check them again.
            </Text.Text>
          </Note.Note>
        )}
        <Text.Text level="h3" weight={450} id={titleID}>
          {spec.message(named, toOf(change, destination))}
        </Text.Text>
        <Text.Text weight={450}>
          {spec.description(named, empty, changes, change, plan?.follow)}
        </Text.Text>
        {listing && (
          <Status.Summary
            variant="loading"
            message={`Listing the records that this ${spec.noun} touches`}
          />
        )}
        {listFailed && (
          <Flex.Box
            y
            align="start"
            gap="medium"
            role="alert"
            className={CSS.BE("impact", "failure")}
          >
            <Status.Summary
              variant="error"
              message={
                invalid
                  ? spec.failure(names)
                  : `Failed to list the records that this ${spec.noun} touches`
              }
              description={failure}
              center={false}
            />
            {!invalid && (
              <Button.Button variant="outlined" onClick={handleRetry}>
                <Icon.Refresh />
                Try again
              </Button.Button>
            )}
          </Flex.Box>
        )}
        {shown != null && !empty && (
          <Entries
            view={shown}
            spec={spec}
            plural={plural}
            picks={picks}
            unpicked={unpicked}
            onPick={handlePick}
            onPickAll={handlePickAll}
            disabled={busy}
          />
        )}
        {plan != null && plan.kept > 0 && (
          <Text.Text level="small" color={9}>
            {spec.kept(plan.kept, plural)}
          </Text.Text>
        )}
      </Modal.Body>
      <Modal.Footer>
        {/* A live region stays mounted, so a screen reader reads each status. */}
        <Nav.Bar.Start role="status" className={CSS.BE("impact", "status")}>
          {failure != null && !listFailed ? (
            <Status.Summary variant="error" description={failure} center={false}>
              Failed to update the records
              {!invalid && (
                <Button.Button
                  variant="text"
                  size="tiny"
                  className={CSS.BE("impact", "retry")}
                  onClick={handleRetry}
                >
                  Try again
                </Button.Button>
              )}
            </Status.Summary>
          ) : (
            status != null && (
              <Status.Summary
                variant={status.variant}
                message={status.message}
                description={status.description}
                center={false}
              />
            )
          )}
        </Nav.Bar.Start>
        <Nav.Bar.End x align="center">
          <Button.Button
            variant="outlined"
            shortcut={Shortcut.CANCEL_COMMAND}
            disabled={busy}
            onClick={() => close()}
          >
            Cancel
          </Button.Button>
          <Button.Button
            variant="filled"
            status={busy ? "loading" : spec.destructive ? "error" : undefined}
            disabled={shown == null || failure != null || planning || updating}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
            onClick={() => {
              if (view != null) void apply(view);
            }}
          >
            {spec.verb}
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

/**
 * Opens a dialog that plans a change, shows every record that it touches, takes the
 * user's picks, and applies it. A change other than a channel delete applies with no
 * dialog when its first plan touches nothing. Resolves the applied plan once the change
 * applies, or null when the user cancels it or onRefused takes the error.
 */
export const useDialog = Modals.createPrompt<impact.Plan, DialogParams>(Dialog);
