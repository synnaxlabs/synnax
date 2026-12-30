// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/opcua/task/Task.css";

import { channel, opcua, type Synnax } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import type { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Header as PHeader } from "@synnaxlabs/lyra/header";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { deep, primitive, strings, TimeSpan } from "@synnaxlabs/x";
import { type FC, useState } from "react";

import { Device } from "@/feature/opcua/device";
import { CSV } from "@/feature/opcua/task/csv";
import type { Channel } from "@/feature/opcua/task/types";
import { CSS } from "@/platform/css";
import { Device as PlatformDevice } from "@/platform/device";
import { Runtime } from "@/platform/runtime";
import { Scale } from "@/platform/scale";
import { Section } from "@/platform/section";
import { Task } from "@/platform/task";

export interface ExtraItemProps<C extends Channel> {
  path: deep.Path<C>;
}

/** @returns where an entry keeps its channel, its label, and the ID of its name. */
export interface ChannelGetter<C extends Channel> {
  (
    entry: deep.Path<C>,
    key: string,
  ): { path: deep.Target<channel.Key>; label: string; id: string };
}

/**
 * @returns the name that deploying gives a new channel of an entry, or undefined when
 * the entry and its node have no name.
 */
export interface ChannelNamer {
  (entry: Pick<Channel, "name" | "nodeName">): string | undefined;
}

/** @returns where a channel keeps its scale and saves its raw readings. */
export interface ScalingGetter<C extends Channel> {
  (channel: deep.Path<C>): Scale.Paths;
}

interface ChannelListItemProps<C extends Channel> extends Omit<
  Task.ChannelListItemProps,
  "children"
> {
  children: Component.RenderProp<ExtraItemProps<C>>;
  getChannel: ChannelGetter<C>;
  channelName: ChannelNamer;
  getScaling?: ScalingGetter<C>;
  path: deep.Path<C>;
  /** Every channel of the task. */
  channels: deep.Path<C[]>;
}

const ChannelListItem = <C extends Channel>({
  children,
  getChannel,
  channelName,
  getScaling,
  path,
  channels,
  tareable = false,
  ...rest
}: ChannelListItemProps<C>) => {
  const item = Form.useFieldValue(path);
  const fields = deep.widen<Channel>(path);
  const nodeIdState = Form.useFieldState(fields.nodeId, { optional: true });
  Form.useStatusDisplay(nodeIdState == null ? null : fields.nodeId);
  const [scaling, setScaling] = useState(false);
  const { path: channelPath, label, id } = getChannel(path, rest.itemKey);
  const channelKey = Form.useFieldValue(channelPath, { optional: true }) ?? 0;
  const defaultName = Task.usePlannedChannelName(
    channelPath,
    item == null ? "" : channelName(item),
  );
  if (item == null) return null;
  const { nodeName, nodeId } = item;
  const opcNode = nodeId.length > 0 ? nodeId : "No node selected";
  const issue = nodeIdState?.status;
  const marked = issue?.variant === "error" || issue?.variant === "warning";
  let nodeStatus: Status.Variant | undefined;
  if (marked) nodeStatus = issue?.variant;
  else if (nodeId.length === 0) nodeStatus = "warning";
  const scalePaths = getScaling?.(path);
  const paths = Scale.shows(item) ? scalePaths : undefined;
  const entry = (
    <Select.Item {...rest} justify="between" align="center" rightAligned>
      <Flex.Box
        direction="y"
        gap="small"
        className={CSS.BE("channel-name", "container")}
      >
        <Task.ChannelName
          weight={500}
          color={10}
          level="p"
          channel={channelKey}
          id={id}
          namePath={fields.name}
          defaultName={defaultName}
        />
        <Flex.Box x align="center" gap="tiny">
          <Icon.Variable color={9} />
          <Tooltip.Dialog hide={!marked}>
            {issue?.message}
            <Text.Text
              level="small"
              weight={350}
              color={9}
              status={nodeStatus}
              gap="small"
              overflow="fade"
            >
              {nodeName} {opcNode}
            </Text.Text>
          </Tooltip.Dialog>
        </Flex.Box>
      </Flex.Box>
      <Flex.Box direction="x" align="center">
        <Task.ChannelSelectButton
          path={channelPath}
          namePath={fields.name}
          rawPath={scalePaths?.rawPath}
          aria-label={label}
        />
        {children({ path })}
        {paths != null && (
          <div className={CSS.BE("opc-channel", "scale")}>
            <Scale.Toggle path={paths.path} open={scaling} onOpenChange={setScaling} />
          </div>
        )}
        {tareable && <Task.TareButton channel={channelKey} disabled={item.disabled} />}
        <Task.EnabledCheckbox path={fields.disabled} />
      </Flex.Box>
    </Select.Item>
  );
  return (
    <>
      {entry}
      {scaling && paths != null && (
        <Scale.Drawer
          {...paths}
          channels={channels}
          channel={channelKey}
          defaultName={defaultName ?? ""}
          tareable={tareable}
          skipped={item.disabled}
        />
      )}
    </>
  );
};

const root = deep.path<{
  name: string;
  config: { device: string; time?: opcua.TimeNode };
}>();

const EXPORT_LABEL = "Export channels to CSV";

const IMPORT_LABEL = "Import channels from CSV";

interface HeaderProps<C extends Channel> extends Pick<
  ChannelListProps<C>,
  "convertNodeToChannel" | "timed" | "path"
> {
  onImport: (channels: C[]) => void;
}

const Header = <C extends Channel>({
  convertNodeToChannel,
  timed,
  onImport,
  path,
}: HeaderProps<C>) => {
  const ctx = Form.useContext();
  const isPreview = Task.useIsPreview();
  const download = Runtime.useDownload();
  const handleError = Status.useErrorHandler();
  const getChannels = () => ctx.get(path).value;
  const getTime = () =>
    timed ? ctx.get(root.config.time, { optional: true })?.value : undefined;
  const handleExport = () =>
    handleError(
      async () =>
        await download({
          open: async () =>
            Runtime.toStream(
              new TextEncoder().encode(
                CSV.encode(getChannels(), { timed, time: getTime() }),
              ),
            ),
          name: `${ctx.get(root.name).value}_channels`,
          extension: "csv",
        }),
      "Failed to export channels",
    );
  const handleImport = () =>
    handleError(async () => {
      const file = await Runtime.pickFiles({ title: IMPORT_LABEL, extension: "csv" });
      if (file == null) return;
      const text = new TextDecoder().decode(await Runtime.toBytes(await file.read()));
      const { channels, time } = CSV.decode(text, {
        existing: getChannels(),
        convert: convertNodeToChannel,
        timed,
        time: getTime(),
      });
      ctx.batch(() => {
        onImport(channels);
        if (time != null) ctx.set(root.config.time, time);
      });
    }, "Failed to import channels");
  return (
    <Section.Header className={CSS.B("opc-task-header")}>
      <PHeader.Title weight={500} color={10} level="p">
        Channels
      </PHeader.Title>
      <PHeader.Actions>
        {!isPreview && (
          <Button.Button
            onClick={handleImport}
            tooltip={IMPORT_LABEL}
            aria-label={IMPORT_LABEL}
            size="medium"
            variant="text"
          >
            <Icon.Import />
          </Button.Button>
        )}
        <Button.Button
          onClick={handleExport}
          tooltip={EXPORT_LABEL}
          aria-label={EXPORT_LABEL}
          size="medium"
          variant="text"
        >
          <Icon.Export />
        </Button.Button>
      </PHeader.Actions>
    </Section.Header>
  );
};

const EmptyContent = () => (
  <Flex.Box center>
    <Text.Text status="disabled" className={CSS.B("opc-task-empty-text")}>
      No channels added. Drag a variable{" "}
      <Icon.Variable className={CSS.B("opc-task-variable-icon")} /> or a folder from the
      browser to add channels to the task.
    </Text.Text>
  </Flex.Box>
);

const VARIABLE_NODE_CLASS = "Variable";
const OBJECT_NODE_CLASS = "Object";

const isVariable = ({ data }: Device.HaulItem): boolean =>
  data.nodeClass === VARIABLE_NODE_CLASS;

const isFolder = ({ data }: Device.HaulItem): boolean =>
  data.nodeClass === OBJECT_NODE_CLASS;

const SEARCH_TIMEOUT = TimeSpan.seconds(30);

const SEARCH_LIMIT_NOTE =
  "The search stopped at a limit before it found every variable. Drag folders further down to add the rest.";

const NOUNS = { device: "server", found: "variable", source: "folder" };

const NAMING_NOTE =
  "Each channel takes its name from the folder and the path to the variable.";

interface Search {
  nodes: Device.ScannedNode[];
  truncated: boolean;
  skipped: string[];
}

/** @returns the variables under the folders, named from the folder and their path. */
const findVariables = async (
  client: Synnax,
  target: Device.Target,
  folders: Device.ScannedNode[],
): Promise<Search> => {
  const search: Search = { nodes: [], truncated: false, skipped: [] };
  const args = Device.targetArgs(target);
  // The Driver runs one scan command at a time, so a search sent before the last one
  // ends would spend its timeout in the queue.
  for (const folder of folders) {
    const { channels, truncated, skipped } = await Device.executeScanCommand(
      client,
      target.rack,
      {
        type: Device.BROWSE_VARIABLES_COMMAND_TYPE,
        args: { ...args, node_id: folder.nodeId },
        schema: Device.browseVariablesResponseZ,
        timeout: SEARCH_TIMEOUT,
      },
    );
    channels.forEach(({ path, ...node }) =>
      search.nodes.push({ ...node, name: [folder.name, ...path].join("_") }),
    );
    search.truncated ||= truncated;
    search.skipped.push(...skipped);
  }
  return search;
};

const deployName = ({ name, nodeName }: Channel): string =>
  channel.escapeInvalidName(primitive.isNonZero(name) ? name : nodeName, true);

// The Core accepts two channels with one name, so a new channel gets a number at the
// end of its node name when the task already has the name.
const withFreeName = <C extends Channel>(ch: C, names: Set<string>): C => {
  let free = ch;
  for (let i = 2; names.has(deployName(free)); i++)
    free = { ...ch, nodeName: `${ch.nodeName}_${i}` };
  return free;
};

/** @returns why the found variables are not every variable, if they are not. */
const describeMissing = ({ truncated, skipped }: Search): string | undefined => {
  const notes: string[] = [];
  if (truncated) notes.push(SEARCH_LIMIT_NOTE);
  const count = skipped.length;
  if (count > 0)
    notes.push(
      `Some variables are missing from ${strings.count(count, "object")}. First reason: ${skipped[0]}`,
    );
  return notes.length === 0 ? undefined : notes.join(" ");
};

interface ChannelListProps<C extends Channel> extends Pick<
  Task.ChannelListProps<C>,
  "contextMenuItems" | "path" | "tareable"
> {
  children: Component.RenderProp<ExtraItemProps<C>>;
  target: Device.Target;
  /** @returns the channel of a node, or null if the task cannot hold it. */
  convertNodeToChannel: (node: Device.ScannedNode) => C | null;
  getChannel: ChannelGetter<C>;
  channelName: ChannelNamer;
  /** Absent for a task that takes no scales. */
  getScaling?: ScalingGetter<C>;
  /** True when the task can have a time node, which adds a CSV time column. */
  timed?: boolean;
}

const ChannelList = <C extends Channel>({
  target: server,
  children,
  convertNodeToChannel,
  getChannel,
  channelName,
  getScaling,
  timed,
  ...rest
}: ChannelListProps<C>) => {
  const ctx = Form.useContext();
  const { path } = rest;
  const fieldListReturn = Form.useFieldList(path);
  const { data, push } = fieldListReturn;
  const newChannels = (nodes: Device.ScannedNode[]): C[] => {
    const channels = ctx.get(path).value;
    const held = new Set(channels.map(Device.nodeIdentity));
    const names = new Set(channels.map(deployName));
    return nodes.map(convertNodeToChannel).flatMap((ch) => {
      if (ch == null || held.has(Device.nodeIdentity(ch))) return [];
      held.add(Device.nodeIdentity(ch));
      const free = withFreeName(ch, names);
      names.add(deployName(free));
      return [free];
    });
  };
  const addFound = PlatformDevice.useAddFound({
    path,
    device: server.key,
    nouns: NOUNS,
    namingNote: NAMING_NOTE,
    newChannels,
  });
  const addFolders = (folders: Device.ScannedNode[]) =>
    addFound({
      sources: folders.map(({ name }) => name),
      search: async (client) => {
        const search = await findVariables(client, server, folders);
        return { found: search.nodes, missing: describeMissing(search) };
      },
    });
  const isOwnNode = (item: Haul.Item): item is Device.HaulItem =>
    Device.isHaulItem(item) && item.data.server === server.key;
  const canDrop = ({ items }: Haul.DraggingState): boolean =>
    items.filter(isOwnNode).some((item) => isVariable(item) || isFolder(item));
  const handleDrop = ({ items }: Haul.OnDropProps): Haul.Item[] => {
    const dropped = items.filter(isOwnNode);
    const variables = dropped.filter(isVariable);
    const folders = dropped.filter(isFolder);
    push(newChannels(variables.map(({ data }) => data)));
    if (folders.length > 0) addFolders(folders.map(({ data }) => data));
    return [...variables, ...folders];
  };

  const haulProps = Haul.useDropTarget({
    type: Device.HAUL_TYPE,
    canDrop,
    onDrop: handleDrop,
  });

  // The browser hides in preview, but a second opcua tab's browser can still source
  // drags, so the drop target goes inert too.
  const isPreview = Task.useIsPreview();

  const [selected, setSelected] = useState(data.length > 0 ? [data[0]] : []);
  const listItem = ({ key, ...p }: Task.ChannelListItemProps) => (
    <ChannelListItem<C>
      key={key}
      {...p}
      getChannel={getChannel}
      channelName={channelName}
      getScaling={getScaling}
      path={path[p.itemKey]}
      channels={path}
    >
      {children}
    </ChannelListItem>
  );
  return (
    <Task.ChannelList
      onSelect={setSelected}
      emptyContent={<EmptyContent />}
      header={
        <Header<C>
          convertNodeToChannel={convertNodeToChannel}
          timed={timed}
          onImport={push}
          path={path}
        />
      }
      selected={selected}
      listItem={listItem}
      resolve={null}
      grow
      {...rest}
      {...(isPreview ? {} : haulProps)}
      {...fieldListReturn}
    />
  );
};

export interface FormProps<C extends Channel>
  extends
    Required<
      Pick<ChannelListProps<C>, "convertNodeToChannel" | "contextMenuItems" | "path">
    >,
    Pick<ChannelListProps<C>, "timed" | "tareable" | "getScaling"> {
  children?: Component.RenderProp<ExtraItemProps<C>>;
  getChannel: ChannelGetter<C>;
  channelName: ChannelNamer;
}

interface BodyProps<C extends Channel>
  extends FormProps<C>, PlatformDevice.TaskFormContentProps<Device.Target> {}

const Body = <C extends Channel>({
  device: target,
  convertNodeToChannel,
  children = () => null,
  getChannel,
  channelName,
  getScaling,
  contextMenuItems,
  path,
  timed,
  tareable,
}: BodyProps<C>) => {
  const isPreview = Task.useIsPreview();
  return (
    <>
      {!isPreview && <Device.Browser target={target} />}
      <ChannelList<C>
        target={target}
        convertNodeToChannel={convertNodeToChannel}
        getChannel={getChannel}
        channelName={channelName}
        getScaling={getScaling}
        contextMenuItems={contextMenuItems}
        path={path}
        timed={timed}
        tareable={tareable}
      >
        {children}
      </ChannelList>
    </>
  );
};

export const createForm = <C extends Channel>(props: FormProps<C>): FC<{}> => {
  const Content = ({ device }: PlatformDevice.TaskFormContentProps<Device.Target>) => (
    <Body<C> device={device} {...props} />
  );
  Content.displayName = "OPCTaskForm";
  return PlatformDevice.wrapTaskForm({
    use: Device.useTarget,
    resourceID: opcua.server.resourceID,
    useConfigure: Device.useConfigure,
    useNoneSelected: Device.useNoneSelected,
    Content,
  });
};
