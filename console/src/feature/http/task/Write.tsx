// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/http/task/Form.css";

import { channel, DisconnectedError, http, type icd } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { useExclusiveCallback } from "@synnaxlabs/lyra/hooks";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { ICD as PICD, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { deep, type http as xhttp, id, payload, unique } from "@synnaxlabs/x";
import { type Dispatch, type SetStateAction, useRef, useState } from "react";

import { Device } from "@/feature/http/device";
import { DEFAULT_WRITE_NAME } from "@/feature/http/task/create";
import { EndpointItem, EndpointLabel } from "@/feature/http/task/EndpointLabel";
import {
  deployWriteConfigZ,
  WRITE_SCHEMAS,
  WRITE_TYPE,
  type WriteEndpoint,
  type WriteSchemas,
} from "@/feature/http/task/types";
import { CSS } from "@/platform/css";
import { Device as PlatformDevice } from "@/platform/device";
import { Empty } from "@/platform/empty";
import { Form as PlatformForm } from "@/platform/form";
import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<WriteSchemas>>();

const Properties = () => <Device.Select />;

interface MethodSelectProps {
  path: deep.Target<xhttp.Method>;
  onChange: (method: xhttp.Method) => void;
}

const MethodSelect = ({ path, onChange }: MethodSelectProps) => (
  <PForm.Field path={path} label="Method" onChange={onChange}>
    {renderMethodSelect}
  </PForm.Field>
);

const SelectMethod = (p: Select.ButtonsProps<xhttp.Method>) => (
  <Select.Buttons<xhttp.Method> {...p}>
    <Select.Item<xhttp.Method> itemKey="POST">POST</Select.Item>
    <Select.Item<xhttp.Method> itemKey="PUT">PUT</Select.Item>
    <Select.Item<xhttp.Method> itemKey="PATCH">PATCH</Select.Item>
  </Select.Buttons>
);

const renderMethodSelect = Component.renderProp(SelectMethod);

/** The method and path of the request of an endpoint. */
type RequestLine = Pick<WriteEndpoint, "method" | "path">;

interface RequestSectionProps {
  path: deep.Path<WriteEndpoint>;
  /** Called with each change to the method or path, before the form applies it. */
  onChange: (change: Partial<RequestLine>) => void;
}

const RequestSection = ({ path, onChange }: RequestSectionProps) => (
  <PForm.Section title="Request">
    <MethodSelect path={path.method} onChange={(method) => onChange({ method })} />
    <PForm.TextField
      path={path.path}
      label="Path"
      padHelpText={false}
      inputProps={PATH_INPUT_PROPS}
      onChange={(p) => onChange({ path: p })}
    />
    <PlatformForm.KeyValueEditor
      path={path.queryParams}
      resourceName="parameter"
      label="Query parameters"
      keyField="parameter"
      keyPlaceholder="limit"
      valuePlaceholder="100"
    />
    <PlatformForm.KeyValueEditor
      path={path.headers}
      resourceName="header"
      label="Headers"
      keyField="name"
      keyPlaceholder="Content-Type"
      valuePlaceholder="application/json"
    />
  </PForm.Section>
);

const PATH_INPUT_PROPS = { placeholder: "/api/control" } as const;

/** An endpoint whose request body is a message of an ICD. */
interface ICDEndpoint extends WriteEndpoint {
  icd: icd.Key;
  message: icd.WriteMessage;
}

const sendsICD = (ep: WriteEndpoint): ep is ICDEndpoint =>
  ep.icd != null && ep.message != null;

const icdPath = (key: string) => root.config.endpoints[key] as deep.Path<ICDEndpoint>;

/**
 * Keys and names the command channels of fields of an endpoint, as deploying does. The
 * address holds the method and path, so each endpoint on the device that sends there
 * shares the channel.
 */
const namingOf = (
  device: string,
  { method, path }: WriteEndpoint,
): ICD.Write.ChannelNaming => {
  const prefix = channel.escapeInvalidName(device) + channel.escapeInvalidName(path);
  return {
    address: `${method} ${path}`,
    name: (field) => ICD.Write.commandName(prefix, field),
  };
};

/** @returns the endpoints of a task that send ICD messages, as deploying keys them. */
const commandTargets = (
  device: string,
  endpoints: WriteEndpoint[],
): ICD.Write.CommandTarget[] =>
  endpoints.filter(sendsICD).map((ep) => ({ ...ep, naming: namingOf(device, ep) }));

/** Reads the endpoints of the other write tasks on a device. */
const othersParams = (device: string) => ({
  config: WRITE_SCHEMAS.config,
  targetsOf: ({ endpoints }: { endpoints: WriteEndpoint[] }) =>
    commandTargets(device, endpoints),
});

/** @returns the name that an endpoint gives the message it sends. */
const messageName = ({ method, path }: RequestLine): string =>
  `${method} ${path}`.trim();

/** @returns the name of the ICD of a task named name. */
const icdName = (name: string): string =>
  name.trim() === "" ? DEFAULT_WRITE_NAME : name;

const MessageMark = ({ itemKey }: { itemKey: string }) => {
  const path = icdPath(itemKey);
  const icdKey = PForm.useFieldValue(path.icd, { optional: true });
  const message = PForm.useFieldValue(path.message.message, { optional: true });
  if (icdKey == null || message == null) return null;
  return <ICD.MessageMark icdKey={icdKey} messages={[message]} written />;
};

const TargetItem = (props: Tree.ItemRenderProps<string>) => (
  <EndpointItem {...props} path={root.config.endpoints[props.itemKey]}>
    <MessageMark itemKey={props.itemKey} />
  </EndpointItem>
);

const duplicate = (ep: WriteEndpoint): WriteEndpoint => ({
  ...ep,
  key: id.create(),
  message: ep.message == null ? undefined : ICD.Write.unbind(ep.message),
});

interface DetailsProps {
  epKey: string;
  onAddField: () => void;
}

/** The message that an endpoint sends. */
const MessageDetails = ({ epKey, onAddField }: DetailsProps) => {
  const path = icdPath(epKey);
  const { set } = PForm.useContext();
  const isPreview = Task.useIsPreview();
  const ep = PForm.useFieldValue(path);
  const message = ICD.useMessage(ep.icd, ep.message.message);
  const pick = ICD.Write.usePick();
  const handleFormatChange = (icdKey: icd.Key, picked: icd.Message) =>
    pick(icdKey, picked, (sent) => set(path, { ...ep, icd: icdKey, message: sent }));
  return (
    <PForm.Section
      title="Message"
      actions={<ICD.AddField onClick={onAddField} disabled={message == null} />}
    >
      <ICD.MessageFormatField
        icdKey={ep.icd}
        message={ep.message.message}
        onChange={handleFormatChange}
        formats={payload.FORMATS}
        preview={isPreview}
      />
      <ICD.MessageWarning message={message} written />
    </PForm.Section>
  );
};

/** Picks the message of an endpoint that sends none. */
const MessagePick = ({ epKey }: { epKey: string }) => {
  const path = root.config.endpoints[epKey];
  const { set } = PForm.useContext();
  const isPreview = Task.useIsPreview();
  const ep = PForm.useFieldValue(path);
  const pick = ICD.Write.usePick();
  const handleFormatChange = (icdKey: icd.Key, picked: icd.Message) =>
    pick(icdKey, picked, (sent) => set(path, { ...ep, icd: icdKey, message: sent }));
  return (
    <PForm.Section title="Message">
      <ICD.MessageFormatField
        onChange={handleFormatChange}
        formats={payload.FORMATS}
        preview={isPreview}
      />
    </PForm.Section>
  );
};

interface EndpointDetailsProps extends DetailsProps {
  /** The key of each message that this form created. */
  created: icd.MessageKey[];
}

const EndpointDetails = ({ epKey, onAddField, created }: EndpointDetailsProps) => {
  const path = root.config.endpoints[epKey];
  const ctx = PForm.useContext();
  const formats = ICD.useFormats();
  const sends = sendsICD(PForm.useFieldValue(path));
  const handleRequestChange = (change: Partial<RequestLine>) => {
    const ep = ctx.get(path).value;
    if (!sendsICD(ep)) return;
    ctx.set(icdPath(epKey).message, ICD.Write.unbind(ep.message));
    // A message that this form created and no other endpoint sends follows its request
    // while it keeps the name that the request gave it.
    if (!created.includes(ep.message.message)) return;
    const shared = ctx
      .get(root.config.endpoints)
      .value.some(
        (other) =>
          other.key !== ep.key &&
          other.icd === ep.icd &&
          other.message?.message === ep.message.message,
      );
    if (shared) return;
    const format = ICD.formatOf(formats, ep.icd);
    const { messages } = format.value();
    const message = messages.find(({ key }) => key === ep.message.message);
    if (message == null || !ICD.namedBy(message.name, messageName(ep))) return;
    format.set(
      PICD.formPath.messages[message.key].name,
      ICD.availableName(
        messageName({ ...ep, ...change }),
        messages.filter(({ key }) => key !== message.key),
      ),
    );
  };
  return (
    <Flex.Box y grow empty className={CSS.B("endpoint-details")}>
      <PForm.Sections className={CSS.B("endpoint-form")}>
        <RequestSection path={path} onChange={handleRequestChange} />
        {sends ? (
          <MessageDetails epKey={epKey} onAddField={onAddField} />
        ) : (
          <MessagePick epKey={epKey} />
        )}
      </PForm.Sections>
    </Flex.Box>
  );
};

interface EndpointsProps {
  device: Device.Device;
  selected: string[];
  onSelect: Dispatch<SetStateAction<string[]>>;
  expanded: string[];
  onExpand: Dispatch<SetStateAction<string[]>>;
  /** The key of each message that this form created. */
  created: icd.MessageKey[];
  onCreate: Dispatch<SetStateAction<icd.MessageKey[]>>;
}

/** The endpoints of the task as a tree, beside the details of the selected item. */
const Endpoints = ({
  device,
  selected,
  onSelect,
  expanded,
  onExpand,
  created,
  onCreate,
}: EndpointsProps) => {
  const client = PSynnax.use();
  const ctx = PForm.useContext();
  const handleError = Status.useErrorHandler();
  const formats = ICD.useFormats();
  const list = PForm.useFieldListUtils(root.config.endpoints);
  const endpoints = PForm.useFieldValue(root.config.endpoints);
  const sending = endpoints.filter(sendsICD);
  const addDisabledReason = ICD.useAddDisabledReason(sending);
  const treeRef = useRef<HTMLDivElement>(null);
  const commandChannelsOf = ICD.Write.useCommandChannels();
  const others = ICD.Write.useOthers(device.key, othersParams(device.name));
  const specs = commandChannelsOf(
    commandTargets(device.name, endpoints),
    device.properties.write,
    others,
  );
  const plans = Task.useCommandChannelPlans(device.properties.write, specs);
  const messageOf = (ep: WriteEndpoint): ICD.Write.TargetMessage | null => {
    if (!sendsICD(ep)) return null;
    const naming = namingOf(device.name, ep);
    return {
      icd: ep.icd,
      message: ep.message.message,
      path: icdPath(ep.key).message,
      naming,
    };
  };
  const { tree, handleSelect, contextMenu, renderItem, pane } = ICD.Write.useTree({
    path: root.config.endpoints,
    messageOf,
    plans,
    TargetItem,
    targetPane: (ep, onAddField) => ({
      path: root.config.endpoints[ep.key],
      title: <EndpointLabel path={root.config.endpoints[ep.key]} />,
      details: (
        <EndpointDetails
          key={ep.key}
          epKey={ep.key}
          onAddField={onAddField}
          created={created}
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
   * Adds an endpoint that sends a new message with no fields, in the ICD of the most
   * endpoints, or in a new ICD named after the task when no endpoint sends one.
   */
  const add = async () => {
    if (client == null) throw new DisconnectedError();
    const ep = http.writeEndpointZ.parse({});
    const {
      icd: key,
      messages: [message],
    } = await ICD.Write.addMessages({
      client,
      formats,
      targets: sending,
      name: icdName(ctx.get(root.name).value),
      messages: [{ name: messageName(ep), fields: [] }],
    });
    const added = { ...ep, icd: key, message: ICD.Write.create(message) };
    onCreate((prev) => [...prev, message.key]);
    list.push([added]);
    onSelect([added.key]);
    onExpand((prev) => unique.unique([...prev, ...ICD.Write.expandedOf([added])]));
    treeRef.current?.focus();
  };
  // Adds run one at a time, so a second click cannot make a second ICD.
  const addExclusive = useExclusiveCallback(add);
  const handleAdd = () => handleError(addExclusive, "Failed to add endpoint");
  const isPreview = Task.useIsPreview();

  return (
    <Task.Views.Panes
      listTitle="Endpoints"
      list={
        <Task.Views.TreeList
          {...tree}
          ref={treeRef}
          onSelect={handleSelect}
          menu={contextMenu}
          emptyMessage="No endpoints"
          addLabel="Add endpoint"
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
          message="No endpoint selected"
          action={isPreview ? undefined : "Add endpoint"}
          onClick={handleAdd}
        />
      )}
      {sending.map(({ key, icd: icdKey }) => (
        <ICD.Write.Suit key={key} icdKey={icdKey} path={icdPath(key).message} />
      ))}
    </Task.Views.Panes>
  );
};

const Content = ({ device }: PlatformDevice.TaskFormContentProps<Device.Device>) => {
  const endpoints = PForm.useFieldValue(root.config.endpoints);
  const [selected, setSelected] = useState<string[]>([]);
  const [expanded, setExpanded] = useState<string[]>(() =>
    ICD.Write.expandedOf(endpoints),
  );
  const [created, setCreated] = useState<icd.MessageKey[]>([]);
  const icds = endpoints.filter(sendsICD).map((ep) => ep.icd);
  return (
    <ICD.WithFormats icdKeys={icds}>
      <Endpoints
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

/** The endpoints of the task, each with the message of an ICD that it sends. */
const Form = PlatformDevice.wrapTaskForm({
  use: Device.use,
  useConfigure: Device.useConnectModal,
  useNoneSelected: Device.useNoneSelected,
  Content,
});

/** Gives each channel binding of an enabled endpoint a command channel. */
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
      commandTargets(dev.name, config.endpoints),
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

const useRedeployTooltip = () => {
  const endpoints = PForm.useFieldValue(root.config.endpoints);
  return ICD.useRedeployTooltip(endpoints.filter(sendsICD).map(({ icd }) => icd));
};

export const Write = Task.wrapForm({
  Properties,
  Form,
  schemas: WRITE_SCHEMAS,
  deployConfigZ: deployWriteConfigZ,
  type: WRITE_TYPE,
  onConfigure,
  useRedeployTooltip,
});
