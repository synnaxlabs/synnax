// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/task/views/Tree.css";

import type { channel } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import type { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree } from "@synnaxlabs/lyra/tree";
import { Channel } from "@synnaxlabs/pluto";
import { type deep, primitive, type record } from "@synnaxlabs/x";
import type { ReactElement, ReactNode, Ref } from "react";

import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import {
  isMissing,
  Message,
  MISSING_DESCRIPTIONS,
  NEW_DESCRIPTION,
  STATE_MESSAGES,
  StateIcon,
} from "@/platform/task/ChannelState";
import { useIsPreview } from "@/platform/task/useIsPreview";

export interface ChannelIconProps {
  /** The form path of the channel, which is 0 or absent until deploying creates it. */
  channel: deep.Target<channel.Key>;
  /** Deploying the task skips the channel. */
  skipped: boolean;
  /** Deploying the task replaces the channel with a new one. */
  replaced?: boolean;
  /** The stored channel that deploying keeps when the form has none, or 0. */
  stored?: channel.Key;
}

/** Marks a tree item whose channel deploying creates, or whose channel is gone. */
export const ChannelIcon = ({
  channel,
  skipped,
  replaced = false,
  stored = 0,
}: ChannelIconProps): ReactElement | null => {
  // A path through a union variant that the form does not hold has no channel.
  const own = Form.useFieldValue(channel, { optional: true });
  const key = primitive.isNonZero(own) ? own : stored;
  const result = Channel.useResultName(primitive.isNonZero(key) ? { key } : null);
  if (replaced || !primitive.isNonZero(key))
    return skipped ? null : (
      <Message
        variant="info"
        message={STATE_MESSAGES.new}
        description={NEW_DESCRIPTION}
      >
        <StateIcon state="new" />
      </Message>
    );
  if (!isMissing(result)) return null;
  return (
    <Message
      variant="warning"
      message={STATE_MESSAGES.missing}
      description={MISSING_DESCRIPTIONS[skipped ? "skips" : "creates"]}
    >
      <StateIcon state="missing" />
    </Message>
  );
};

export interface TreeErrorProps {
  message: string;
  description: string;
}

/** Marks a tree item with an error, which its tooltip explains. */
export const TreeError = ({ message, description }: TreeErrorProps): ReactElement => (
  <Message variant="error" message={message} description={description}>
    <Status.Indicator variant="error" role="img" aria-label={message}>
      <Icon.Warning />
    </Status.Indicator>
  </Message>
);

export interface TreeGroupItemProps extends Tree.ItemRenderProps<string> {
  /** Names the group. */
  label: ReactNode;
  /**
   * The form path of the channel of a leaf: a group with no fields, read whole into
   * one channel.
   */
  channel?: deep.Target<channel.Key>;
  /** Shows the group as switched off. */
  off?: boolean;
  /** Trails the label, such as an add button and an enabled checkbox. */
  children?: ReactNode;
}

/** A group of a task tree, such as an endpoint, with its fields beneath. */
export const TreeGroupItem = ({
  label,
  channel,
  off = false,
  children,
  ...props
}: TreeGroupItemProps): ReactElement => (
  <Tree.Item
    {...props}
    className={CSS.cls(
      CSS.B("group-item"),
      channel != null && CSS.M("leaf"),
      off && CSS.M("off"),
    )}
  >
    <Flex.Box x align="center" gap="small" className={CSS.BE("group-item", "label")}>
      {label}
    </Flex.Box>
    {channel != null && <ChannelIcon channel={channel} skipped={off} />}
    {children}
  </Tree.Item>
);

export interface TreeFieldItemProps extends Tree.ItemRenderProps<string> {
  /** Names the field. */
  label: string;
  /** Stands in, in gray, for an empty label. */
  emptyLabel: string;
  /** The form path of the field's channel, or null when the field has none. */
  channel: deep.Target<channel.Key> | null;
  /** Shows the field as switched off: its label is struck through. */
  off: boolean;
  /** Deploying the task skips the channel. */
  skipped: boolean;
  /** Deploying the task replaces the channel with a new one. */
  replaced?: boolean;
  /** The stored channel that deploying keeps when the form has none, or 0. */
  stored?: channel.Key;
  /** Trails the label, such as an enabled checkbox. */
  children?: ReactNode;
}

/** A field of a task tree, read into one channel. */
export const TreeFieldItem = ({
  label,
  emptyLabel,
  channel,
  off,
  skipped,
  replaced,
  stored,
  children,
  ...props
}: TreeFieldItemProps): ReactElement => (
  <Tree.Item {...props} className={CSS.cls(CSS.B("field-item"), off && CSS.M("off"))}>
    <Text.Text
      level="small"
      weight={500}
      color={label === "" ? 8 : 10}
      overflow="fade"
      className={CSS.B("field-pointer")}
    >
      {label === "" ? emptyLabel : label}
    </Text.Text>
    {channel != null && (
      <ChannelIcon
        channel={channel}
        skipped={skipped}
        replaced={replaced}
        stored={stored}
      />
    )}
    {children}
  </Tree.Item>
);

export interface TreeListProps extends Tree.UseReturn<string> {
  /** The tree, which takes focus for its items. */
  ref?: Ref<HTMLDivElement>;
  onSelect: Tree.TreeProps<string, record.Keyed<string>>["onSelect"];
  /** The menu of a right click on the selected items. */
  menu: Component.RenderProp<Menu.ContextMenuMenuProps>;
  /** Fills the tree while it holds nothing: "No endpoints". */
  emptyMessage: string;
  /** Labels the add button under the tree: "Add endpoint". */
  addLabel: string;
  onAdd: () => void;
  addDisabled?: boolean;
  /** Set, turns off the add button and says why. */
  addDisabledReason?: string;
  children: Component.RenderProp<Tree.ItemRenderProps<string>>;
}

const ITEM_HEIGHT = 36;

/**
 * The list column of a task tree: the tree, its right-click menu, and an add button
 * under it outside preview.
 */
export const TreeList = ({
  menu,
  emptyMessage,
  addLabel,
  onAdd,
  addDisabled = false,
  addDisabledReason,
  children,
  ...props
}: TreeListProps): ReactElement => {
  const isPreview = useIsPreview();
  const menuProps = Menu.useContextMenu();
  return (
    <>
      <Menu.ContextMenu {...menuProps} menu={menu}>
        <Tree.Tree<string, record.Keyed<string>>
          {...props}
          itemHeight={ITEM_HEIGHT}
          className={CSS.cls(menuProps.className, CSS.B("task-tree"))}
          onContextMenu={menuProps.open}
          emptyContent={<Empty.Action message={emptyMessage} />}
          allowNone={false}
          autoSelectOnNone
        >
          {children}
        </Tree.Tree>
      </Menu.ContextMenu>
      {!isPreview && (
        <Button.CreateListItem
          size="small"
          onClick={onAdd}
          disabled={addDisabled || addDisabledReason != null}
          tooltip={addDisabledReason}
          className={CSS.BE("panes", "create")}
        >
          {addLabel}
        </Button.CreateListItem>
      )}
    </>
  );
};
