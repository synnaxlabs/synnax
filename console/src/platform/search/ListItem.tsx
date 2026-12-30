// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { group, resource, status, task } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Group } from "@synnaxlabs/pluto";
import { search } from "@synnaxlabs/x";
import type { FC, ReactElement, ReactNode } from "react";

import { Connection } from "@/platform/connection";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import { Detail } from "@/platform/search/Pane";

export interface ListItemProps extends Omit<Palette.ListItemProps, "onSelect"> {}

export interface PartProps {
  /** The highlighted result. */
  item: resource.Resource;
}

/**
 * The search results of one resource type. The row carries the pane and the menu of its
 * type as properties, which the search list renders for the highlighted result.
 */
export interface ListItem extends FC<ListItemProps> {
  /** The details of the result, then a {@link Palette.ActionBar} at its foot. */
  Pane: FC<PartProps>;
  /** The one menu of the type, with the palette actions first. */
  ContextMenu: FC<PartProps>;
}

export interface ListItems extends Partial<Record<resource.Type, ListItem>> {}

export interface RowProps extends ListItemProps {
  name: string;
  icon: ReactNode;
  /** Runs what Enter and a click do. */
  onSelect: () => void;
  /**
   * The folders the result sits in, which follow the name so two results of one name
   * differ. They give way with the name, before the facts do.
   */
  folder?: ReactNode;
  /**
   * The description of the result. When the search matches it and not the name, the
   * line shows it from shortly before the first matched word, so the line tells why
   * the result matched.
   */
  description?: string;
  /** The facts that tell results of the type apart, after the name. */
  children?: ReactNode;
}

const CONTEXT_WORDS = 2;

// Starts a few words before the first match, so the match shows with its context.
const describeMatch = (
  name: string,
  description: string,
  term: string,
): string | null => {
  if (Text.firstMatch(name, term) !== -1) return null;
  const words = search.words(description, term);
  const at = words.findIndex(({ matched }) => matched > 0);
  if (at === -1) return null;
  if (at <= CONTEXT_WORDS) return description;
  return `\u2026${description.slice(words[at - CONTEXT_WORDS].index)}`;
};

/**
 * A result: its icon, its name with matched words marked, its folders, the matched part
 * of its description, and its facts.
 */
export const Row = ({
  name,
  icon,
  onSelect,
  folder,
  description,
  children,
  ...rest
}: RowProps): ReactElement => {
  const term = Palette.useTerm();
  const matched =
    term == null || description == null ? null : describeMatch(name, description, term);
  return (
    <Palette.ListItem {...rest} gap="medium" justify="start" onSelect={onSelect}>
      <Text.Text weight={450} gap="medium" className={CSS.BE("palette", "name")}>
        <span className={CSS.BE("palette", "icon")}>{icon}</span>
        <Text.Text el="span" weight={450} highlight={term} overflow="fade">
          {name}
        </Text.Text>
        {folder}
      </Text.Text>
      {matched != null && (
        <Text.Text
          level="small"
          color={9}
          highlight={term}
          overflow="fade"
          className={CSS.BE("palette", "description")}
        >
          {matched}
        </Text.Text>
      )}
      {children != null && (
        <Flex.Box x align="center" justify="end" gap="medium" grow={matched == null}>
          {children}
        </Flex.Box>
      )}
    </Palette.ListItem>
  );
};

type Summary = Pick<status.Status, "variant" | "message">;

const summaryOf = (s: task.Payload["status"]): Summary | null => {
  if (s == null) return null;
  if (s.variant === "error") return { variant: "error", message: "Error" };
  if (s.variant === "warning") return { variant: "warning", message: "Warning" };
  if (s.variant === "loading") return { variant: "loading", message: s.message };
  if (s.details.running) return { variant: "success", message: "Running" };
  return null;
};

export interface TaskSummaryProps {
  status: task.Payload["status"];
}

/**
 * The state a person scans a list of tasks for: running, or something wrong. A task
 * that is stopped or not deployed shows nothing.
 */
export const TaskSummary = ({ status: s }: TaskSummaryProps): ReactElement | null => {
  const known = Connection.useKnownStatus(s ?? undefined);
  const last = summaryOf(s);
  const summary = last == null || known == null || known === s ? last : known;
  if (summary == null) return null;
  return (
    <Status.Summary level="small" variant={summary.variant} message={summary.message} />
  );
};

export interface ContentProps extends ListItemProps {
  item: resource.Resource;
  onSelect: () => void;
}

export interface CreateListItemParams {
  /** The icon of the row when the type gives no Content. */
  icon?: Icon.ReactElement;
  /** Returns what Enter and a click on a result do. Defaults to opening it in a tab. */
  useOnSelect?: () => (item: resource.Resource) => void;
  /** Draws the row of a type whose results differ in more than their names. */
  Content?: FC<ContentProps>;
  Pane: FC<PartProps>;
  ContextMenu: FC<PartProps>;
}

const DEFAULT_ICON = <Icon.Resources />;

export const createListItem = ({
  icon = DEFAULT_ICON,
  useOnSelect = Panel.useOpenResource,
  Content,
  Pane,
  ContextMenu,
}: CreateListItemParams): ListItem => {
  const DefaultContent = ({ item, ...rest }: ContentProps): ReactElement => (
    <Row {...rest} name={item.name} icon={icon} />
  );
  const RowContent = Content ?? DefaultContent;
  const Component = (props: ListItemProps): ReactElement | null => {
    const item = List.useItem<string, resource.Resource>(props.itemKey);
    const onSelect = useOnSelect();
    if (item == null) return null;
    return <RowContent {...props} item={item} onSelect={() => onSelect(item)} />;
  };
  const listItem = Component as ListItem;
  listItem.Pane = Pane;
  listItem.ContextMenu = ContextMenu;
  return listItem;
};

/**
 * Returns the Enter and Cmd+Enter actions of a result: what a click does, and an open
 * beside the focused tab.
 * @param onSelect - What a click on the result does.
 * @param label - Names what a click does. Defaults to "Open".
 */
export const useOpenActions = (
  item: resource.Resource,
  onSelect: (item: resource.Resource) => void,
  label: string = "Open",
): Palette.Action[] => {
  const openBeside = Panel.useOpenBeside();
  return [
    { slot: "enter", label, onClick: () => onSelect(item) },
    { slot: "beside", label: "Open beside", onClick: () => openBeside(item.id) },
  ];
};

/** A rename that the palette saves once the user names the result. */
export interface Rename<K> {
  update: (params: { key: K; name: string }) => void;
}

/**
 * Returns the Cmd+E action of a result: it asks for a new name, then saves it.
 * @param typeName - Names the type in the title of the rename modal.
 * @param parseKey - Converts the key of the resource to the key the rename takes.
 * @returns null when the user may not rename the result.
 */
export const useRenameAction = <K,>(
  item: resource.Resource,
  { update }: Rename<K>,
  typeName: string,
  parseKey: (key: string) => K,
): Palette.Action | null => {
  const prompt = Modals.useRename();
  const canUpdate = Access.useUpdateGranted(item.id);
  if (!canUpdate) return null;
  const handleClick = async () => {
    const name = await prompt({
      initialValue: item.name,
      title: `${typeName}.Rename`,
      icon: <Icon.Rename />,
    });
    if (name != null && name !== item.name)
      update({ key: parseKey(item.id.key), name });
  };
  return { slot: "rename", label: "Rename", onClick: () => void handleClick() };
};

interface FolderProps {
  group: group.Key;
}

/** The folders above a result, joined as the path of a channel joins them. */
const Folder = ({ group: key }: FolderProps): ReactElement | null => {
  const { data } = Group.useResultAncestors({ keys: [key] });
  if (data == null) return null;
  const groups = new Map(data.map((g) => [g.key, g]));
  const names: string[] = [];
  for (
    let g = groups.get(key);
    g != null;
    g = g.parent == null ? undefined : groups.get(g.parent.key)
  )
    names.unshift(g.name);
  return (
    <Text.Text
      level="small"
      color={9}
      overflow="fade"
      className={CSS.BE("palette", "folder")}
    >
      {names.join("/")}
    </Text.Text>
  );
};

export interface CreatePanelListItemParams {
  icon: Icon.ReactElement;
  /** Names the type in the pane and in the rename modal, such as "Line plot". */
  typeName: string;
  useRename: () => Rename<string>;
  /** Returns the folder that holds the resource, or undefined for one at the top. */
  useGroup: (key: string) => group.Key | null | undefined;
  /** Shows what sets one resource of the type apart from another. */
  Fields: FC<{ resourceKey: string }>;
  /** The context menu of the type. The palette actions go first in it. */
  ContextMenu: FC<{ keys: string[]; primaryMenuItems: ReactNode }>;
}

/**
 * Creates the result of a type that opens in a panel. Its actions open the resource,
 * open it beside the focused tab, and rename it.
 */
export const createPanelListItem = ({
  icon,
  typeName,
  useRename,
  useGroup,
  Fields,
  ContextMenu: Menu,
}: CreatePanelListItemParams): ListItem => {
  const Content = ({ item, ...rest }: ContentProps): ReactElement => {
    const group = useGroup(item.id.key);
    return (
      <Row
        {...rest}
        name={item.name}
        icon={icon}
        folder={group == null ? null : <Folder group={group} />}
      />
    );
  };
  const useActions = (item: resource.Resource): Palette.Action[] => {
    const open = Panel.useOpenResource();
    const [enter, beside] = useOpenActions(item, open);
    const rename = useRenameAction(item, useRename(), typeName, String);
    return [enter, beside, rename].filter((a) => a != null);
  };
  const Pane = ({ item }: PartProps): ReactElement => {
    const actions = useActions(item);
    return (
      <>
        <Detail icon={icon} title={item.name} aside={typeName}>
          <Fields resourceKey={item.id.key} />
        </Detail>
        <Palette.ActionBar actions={actions} />
      </>
    );
  };
  const ContextMenu = ({ item }: PartProps): ReactElement => {
    const actions = useActions(item);
    return (
      <Menu
        keys={[item.id.key]}
        primaryMenuItems={<Palette.ActionItems actions={actions} />}
      />
    );
  };
  return createListItem({ Content, icon, Pane, ContextMenu });
};
