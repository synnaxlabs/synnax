// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/mqtt/task/Form.css";

import { channel, DisconnectedError, mqtt } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Channel, Synnax } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";

import { Broker } from "@/feature/mqtt/broker";
import { SparkplugNodeFields } from "@/feature/mqtt/task/SparkplugTagFields";
import { SparkplugTypeField } from "@/feature/mqtt/task/SparkplugTypeField";
import {
  deployEdgeConfigZ,
  EDGE_SCHEMAS,
  type EdgeSchemas,
  type EdgeTag,
} from "@/feature/mqtt/task/types";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<EdgeSchemas>>();

const Properties = () => (
  <>
    <Broker.Select />
    <SparkplugNodeFields path={root.config} />
    <Flex.Box x grow>
      <Task.Fields.Numeric
        path={root.config.authority}
        label="Authority"
        helpText="The control authority of the writes that commands make"
        inputProps={AUTHORITY_INPUT_PROPS}
      />
    </Flex.Box>
    <Task.FolderField />
  </>
);

const AUTHORITY_INPUT_PROPS = {
  bounds: { lower: 0, upper: 255 },
  integer: true,
} as const;

const SelectChannel = (p: Channel.SelectSingleProps) => (
  <Channel.SelectSingle {...p} location="bottom" />
);

const renderSelectChannel = Component.renderProp(SelectChannel);

const TagListItem = (props: Task.ChannelListItemProps) => {
  const { itemKey } = props;
  const path = root.config.tags[itemKey];
  const tag = PForm.useFieldValue(path);
  const { command } = tag;
  const { failure } = Task.useChannelRead(tag.channel);
  const { set } = PForm.useContext();
  const commandName = deriveCommandChannelName(tag);
  const commandPath = deep.variant(path.command, "type", "channel").channel;
  const handleCommandPick = (key: channel.Key) =>
    set(
      path.command,
      key === 0
        ? { type: "create", name: commandName }
        : { type: "channel", channel: key },
    );
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();

  const handleChannelChange = (key: channel.Key, { get, set }: PForm.ContextValue) => {
    if (get(path.name).value !== "") return;
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const ch = await client.channels.retrieve(key);
      set(path.name, ch.name);
    }, "Failed to name the tag");
  };

  return (
    <Select.Item {...props} justify="between" align="center" x>
      <PForm.Field
        path={path.channel}
        showLabel={false}
        showHelpText={false}
        onChange={handleChannelChange}
        {...(failure != null && { status: "error", helpText: failure })}
      >
        {renderSelectChannel}
      </PForm.Field>
      <PForm.TextField
        path={path.name}
        showLabel={false}
        showHelpText={false}
        inputProps={NAME_INPUT_PROPS}
        grow
      />
      <SparkplugTypeField
        path={path.tagType}
        showLabel={false}
        showHelpText={false}
        className={CSS.B("field-data-type")}
      />
      <Flex.Box
        x
        align="center"
        grow
        justify="end"
        className={CSS.BE("mqtt-tag", "command")}
      >
        {command.type === "none" ? (
          <Text.Text level="small" color={9}>
            No command channel
          </Text.Text>
        ) : (
          <>
            <Task.ChannelName
              channel={command.type === "channel" ? command.channel : 0}
              path={commandPath}
              namePath={
                command.type === "create"
                  ? deep.variant(path.command, "type", "create").name
                  : undefined
              }
              skipped={tag.disabled}
              id={Task.getChannelNameID(itemKey, "cmd")}
            />
            <Task.ChannelSelectButton
              path={commandPath}
              fieldPath={path.command}
              onPick={handleCommandPick}
              aria-label="Command channel"
            />
          </>
        )}
        <Task.EnabledCheckbox path={path.disabled} />
      </Flex.Box>
    </Select.Item>
  );
};

const NAME_INPUT_PROPS = { "aria-label": "Tag name" } as const;

const listItem = Component.renderProp(TagListItem);

const isWritable = ({ command }: EdgeTag): boolean => command.type !== "none";

const NO_COMMAND: mqtt.EdgeCommand = { type: "none" };

const deriveCommandChannelName = ({ name }: EdgeTag): string =>
  channel.escapeInvalidName(`${name}_cmd`);

const ContextMenuItem = ({
  channels,
  keys,
  target,
}: Task.ContextMenuItemProps<EdgeTag>) => {
  const handleError = Status.useErrorHandler();
  const { set } = PForm.useContext();
  const canCreate = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
  const canRename = Access.useUpdateGranted(channel.TYPE_RESOURCE_ID);
  const withoutCommands = channels.filter((tag) => !isWritable(tag));
  const withCommands = channels.filter(isWritable);

  const handleAdd = () =>
    handleError(async () => {
      if (withoutCommands.some(({ name }) => name === ""))
        throw new Error("Name the tag before adding a command channel");
      withoutCommands.forEach((tag) =>
        set(root.config.tags[tag.key].command, {
          type: "create",
          name: deriveCommandChannelName(tag),
        }),
      );
    }, "Failed to add command channel");

  const handleRemove = () =>
    withCommands.forEach(({ key }) => set(root.config.tags[key].command, NO_COMMAND));

  const handleRename = () => Text.edit(Task.getChannelNameID(keys[0], "cmd"), target);

  return (
    <>
      {canCreate && withoutCommands.length > 0 && (
        <Menu.Item itemKey="addCommandChannel" onClick={handleAdd}>
          <Icon.Add />
          Add command channel
        </Menu.Item>
      )}
      {withCommands.length > 0 && (
        <Menu.Item itemKey="removeCommandChannel" onClick={handleRemove}>
          <Icon.Close />
          Remove command channel
        </Menu.Item>
      )}
      {canRename && keys.length === 1 && withCommands.length === 1 && (
        <ContextMenu.RenameItem onClick={handleRename} />
      )}
      <Menu.Divider />
    </>
  );
};

const contextMenuItems = Component.renderProp(ContextMenuItem);

const createTag = (tags: EdgeTag[]): EdgeTag => ({
  ...mqtt.edgeTagZ.parse({}),
  ...(tags.length > 0 && { tagType: tags[tags.length - 1].tagType }),
});

const HEADER = <Task.Views.Header title="Tags" />;

const EMPTY_CONTENT = <Empty.Action message="No tags in task" />;

/** Names a tag by its name, or by its row while it has none. */
const ROW_ERRORS: Task.RowErrors<EdgeTag> = {
  rowName: ({ name }, i) => (name === "" ? `Row ${i + 1}` : name),
  fields: {
    channel: "channel",
    name: "name",
    tagType: "type",
    command: "command channel",
    "command.channel": "command channel",
    "command.name": "command name",
  },
  channelFields: ["channel", "command.channel"],
};

const Content = () => (
  <Task.Views.List<EdgeTag>
    path={root.config.tags}
    header={HEADER}
    emptyContent={EMPTY_CONTENT}
    addLabel="Add tag"
    createChannel={createTag}
    listItem={listItem}
    contextMenuItems={contextMenuItems}
    rowErrors={ROW_ERRORS}
  />
);

const Form = Broker.wrapTaskForm(Content);

export const Edge = Task.wrapForm({
  Properties,
  Form,
  schemas: EDGE_SCHEMAS,
  deployConfigZ: deployEdgeConfigZ,
  type: "mqtt_sparkplug_edge",
});
