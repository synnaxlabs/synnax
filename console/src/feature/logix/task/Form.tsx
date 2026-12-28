// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/logix/task/Task.css";

import { channel, logix, query } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Form } from "@synnaxlabs/lyra/form";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import type { Select } from "@synnaxlabs/lyra/select";
import { Access, Channel as PChannel, Synnax, Telem } from "@synnaxlabs/pluto";
import { DataType, deep, primitive } from "@synnaxlabs/x";
import { createContext, type FC, type ReactElement, useContext, useState } from "react";

import { Controller } from "@/feature/logix/controller";
import {
  getBoundChannel,
  newChannelName,
  planChannels,
} from "@/feature/logix/task/configure";
import type { Side } from "@/feature/logix/task/side";
import { type Channel, tagKey } from "@/feature/logix/task/types";
import { Device } from "@/platform/device";
import { Empty } from "@/platform/empty";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

const COLUMNS: List.Column[] = [
  { name: "Tag", width: "minmax(32rem, 1.2fr)", field: true },
  { name: "Data type", width: "20rem", field: true },
];

const SCALED_COLUMNS: List.Column[] = [
  ...COLUMNS,
  { name: "Scale", width: "22rem", field: true },
];

interface FieldProps {
  path: deep.Path<Channel>;
}

const TagField = ({ path }: FieldProps): ReactElement => {
  const field = Form.useField(path.tag);
  Form.useStatusDisplay(path.tag);
  return (
    <Input.Item
      showLabel={false}
      showHelpText={false}
      status={field.status.variant}
      helpText={field.status.message}
    >
      <Input.Text
        value={field.value}
        onChange={(tag) => field.onChange(tag.trim())}
        onlyChangeOnBlur
        preview={field.preview}
        variant="shadow"
        placeholder="No tag"
        aria-label="Tag"
      />
    </Input.Item>
  );
};

const UNSUPPORTED_DATA_TYPES = DataType.ALL.filter(
  (d) => !logix.dataTypeZ.safeParse(d.toString()).success,
);

const TRIGGER_PROPS: Select.SingleTriggerProps = { variant: "shadow" };

interface DataTypeFieldProps extends FieldProps {
  /** The channel that the controller binds to the tag, or 0 for none. */
  channel: channel.Key;
}

/**
 * Picks the data type of the channel that deploying creates. Once the channel exists,
 * it shows the data type of the channel, and a pick changes the channel itself.
 */
const DataTypeField = ({ path, channel: key }: DataTypeFieldProps): ReactElement => {
  const field = Form.useField(path.dataType);
  const bound = PChannel.useResultDataType(key === 0 ? null : { key }).data;
  const { update } = PChannel.useEdit();
  const canUpdate = Access.useUpdateGranted(channel.TYPE_RESOURCE_ID);
  const handleChange = (picked: string) => {
    const dataType = logix.dataTypeZ.parse(picked);
    // A new tag gets a new channel, which takes the last pick.
    field.onChange(dataType);
    if (bound != null) update({ key, dataType });
  };
  return (
    <Telem.SelectDataType
      value={bound?.toString() ?? field.value}
      onChange={handleChange}
      disabled={bound != null && !canUpdate}
      preview={field.preview}
      hideDataTypes={UNSUPPORTED_DATA_TYPES}
      location="bottom"
      triggerProps={TRIGGER_PROPS}
    />
  );
};

/** The controller of the form, for each entry of its list. */
const ControllerContext = createContext<logix.controller.Controller | null>(null);
ControllerContext.displayName = "Logix.Task.ControllerContext";

const NO_NAMES: ReadonlyMap<string, string> = new Map();

const EMPTY_CONTENT = (
  <Empty.Action message="No channels in task. Drag a tag from the browser, or add a channel." />
);

const NOUNS = { device: "controller", found: "tag", source: "item" };

const NAMING_NOTE = "The name of each new channel comes from its tag.";

export interface CreateFormParams<C extends Channel> {
  /** The path of the channels in the task form. */
  path: deep.Path<C[]>;
  side: Side<C>;
  createChannel: (channels: C[], copy?: string) => C;
  tareable?: boolean;
  /**
   * @returns where a channel keeps its scale and saves its raw readings. Absent for a
   * task that takes no scales.
   */
  getScaling?: (channel: deep.Path<C>) => Scale.Paths;
}

/** @returns the channel list of a task, with a tag and a data type for each channel. */
export const createForm = <C extends Channel>({
  path,
  side,
  createChannel,
  tareable,
  getScaling,
}: CreateFormParams<C>): FC => {
  const ChannelListItem = ({ itemKey, ...rest }: Task.ChannelListItemProps) => {
    const entry = path[itemKey];
    const fields = deep.widen<Channel>(entry);
    const channel = Form.useFieldValue<C>(entry);
    const planned = Task.usePlannedName(channel.key);
    const controller = useContext(ControllerContext);
    const bound = controller == null ? 0 : getBoundChannel(controller, channel, side);
    const name = channel.tag === "" ? undefined : newChannelName(channel.tag, side);
    const [open, setOpen] = useState(false);
    const paths = Scale.shows(channel) ? getScaling?.(entry) : undefined;
    const { set } = Form.useContext();
    // A new channel keeps the fraction of its scaled values. The user can pick another
    // data type after.
    const handleScaled = () => {
      if (bound === 0) set(fields.dataType, "float64");
    };
    const item = (
      <Task.Views.ListChannelItem
        {...rest}
        itemKey={itemKey}
        path={entry}
        channel={side.get(channel)}
        defaultName={planned ?? name}
      >
        <List.Cell>
          <TagField path={fields} />
        </List.Cell>
        <List.Cell>
          <DataTypeField path={fields} channel={bound} />
        </List.Cell>
        {getScaling != null && (
          <List.Cell>
            {paths != null && (
              <Scale.Toggle path={paths.path} open={open} onOpenChange={setOpen} />
            )}
          </List.Cell>
        )}
      </Task.Views.ListChannelItem>
    );
    return (
      <>
        {item}
        {open && paths != null && (
          <Scale.Drawer
            {...paths}
            channels={path}
            channel={side.get(channel)}
            defaultName={
              planned ??
              (primitive.isNonZero(channel.name) ? channel.name : (name ?? ""))
            }
            tareable={tareable}
            skipped={channel.disabled}
            onScaled={handleScaled}
          />
        )}
      </>
    );
  };
  const listItem = Component.renderProp(ChannelListItem);

  const Content = ({
    device: controller,
  }: Device.TaskFormContentProps<logix.controller.Controller>): ReactElement => {
    const channels = Form.useFieldValue<C[]>(path);
    const [plan] = Task.useChannelPlans(
      [{ key: controller.key, bindings: controller[side.bindings], channels }],
      (planner) => [planChannels(planner, controller, channels, side)],
    );
    const ctx = Form.useContext();
    const client = Synnax.use();
    const { push } = Form.useFieldList(path);
    // Another task's browser can still drag here in preview, so the list takes no drop.
    const isPreview = Task.useIsPreview();
    const newChannels = (tags: Controller.TagNode[]): C[] => {
      const held = new Set(ctx.get(path).value.map(({ tag }) => tagKey(tag)));
      return tags.flatMap(({ key: tag, dataType }) => {
        if (dataType === "" || held.has(tagKey(tag))) return [];
        held.add(tagKey(tag));
        return [{ ...createChannel([]), tag, dataType }];
      });
    };
    // The Synnax channel can have another data type than the task stores for it.
    const createCopy = (channels: C[], copy?: string): C => {
      const source = Task.channelToCopy(channels, copy);
      const key = source == null ? 0 : getBoundChannel(controller, source, side);
      const bound = key === 0 ? undefined : client?.channels.watch(key).getCached();
      const created = createChannel(channels, copy);
      if (!query.isLive(bound)) return created;
      const { data } = logix.dataTypeZ.safeParse(bound.dataType.toString());
      return data == null ? created : { ...created, dataType: data };
    };
    const addFound = Device.useAddFound({
      path,
      device: controller.key,
      nouns: NOUNS,
      namingNote: NAMING_NOTE,
      newChannels,
    });
    const isOwnTag = (item: Haul.Item): item is Controller.HaulItem =>
      Controller.isHaulItem(item) && item.data.controller === controller.key;
    const canDrop = ({ items }: Haul.DraggingState): boolean => items.some(isOwnTag);
    const handleDrop = ({ items }: Haul.OnDropProps): Haul.Item[] => {
      const dropped = items.filter(isOwnTag);
      const nodes = dropped.map(({ data }) => data);
      push(newChannels(nodes.filter(Controller.isReadable)));
      const containers = nodes.filter(Controller.isContainer);
      if (containers.length > 0)
        addFound({
          sources: containers.map(({ name }) => name),
          search: async (client) =>
            await Controller.findTags(client, controller, containers),
        });
      return dropped;
    };
    const dropProps = Haul.useDropTarget({
      type: Controller.HAUL_TYPE,
      canDrop,
      onDrop: handleDrop,
    });
    const resolve = (c: C): Partial<C> | null =>
      plan == null || c.disabled ? null : side.set(plan.channels.get(c.key) ?? 0);
    return (
      <ControllerContext value={controller}>
        <Task.PlannedNames value={plan?.creates ?? NO_NAMES}>
          {!isPreview && <Controller.Browser controller={controller} />}
          <Task.Views.List
            path={path}
            createChannel={createCopy}
            contextMenuItems={Task.readChannelContextMenuItem}
            tareable={tareable}
            listItem={listItem}
            resolve={resolve}
            columns={getScaling == null ? COLUMNS : SCALED_COLUMNS}
            checkable
            emptyContent={isPreview ? undefined : EMPTY_CONTENT}
            {...(isPreview ? {} : dropProps)}
          />
        </Task.PlannedNames>
      </ControllerContext>
    );
  };
  return Device.wrapTaskForm({
    use: Controller.useConfigured,
    resourceID: logix.controller.resourceID,
    useConfigure: Controller.useConnectModal,
    useNoneSelected: Controller.useNoneSelected,
    Content,
  });
};
