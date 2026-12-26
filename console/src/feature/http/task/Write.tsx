// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/http/task/Form.css";

import { channel, DisconnectedError, http, icd } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { useExclusiveCallback } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { ICD as PICD, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { deep, type http as xhttp, id, payload, unique } from "@synnaxlabs/x";
import { type Dispatch, type SetStateAction, useRef, useState } from "react";

import { Curl } from "@/feature/http/curl";
import { Server } from "@/feature/http/server";
import { DEFAULT_WRITE_NAME } from "@/feature/http/task/create";
import { EndpointItem, EndpointLabel } from "@/feature/http/task/EndpointLabel";
import { heldOf, type Line, messageName, toCurl } from "@/feature/http/task/request";
import { RequestFields } from "@/feature/http/task/RequestFields";
import {
  deployWriteConfigZ,
  WRITE_SCHEMAS,
  WRITE_TYPE,
  type WriteEndpoint,
  type WriteSchemas,
} from "@/feature/http/task/types";
import { CSS } from "@/platform/css";
import type { Device as PlatformDevice } from "@/platform/device";
import { Empty } from "@/platform/empty";
import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<WriteSchemas>>();

const Properties = () => <Server.Select />;

const WRITE_METHODS: readonly xhttp.Method[] = ["POST", "PUT", "PATCH"];

/** The method and path of a new endpoint. */
const NEW_LINE: Line = { method: "POST", path: "" };

/** An endpoint whose request body is a message of an ICD. */
interface ICDEndpoint extends WriteEndpoint {
  icd: icd.Key;
  message: icd.WriteMessage;
}

const sendsICD = (ep: WriteEndpoint): ep is ICDEndpoint =>
  ep.icd != null && ep.message != null;

const icdPath = (key: string) => root.config.endpoints[key] as deep.Path<ICDEndpoint>;

/** @returns the request that an endpoint sends, from the messages of its ICD. */
const sentOf = (messages: ICD.Messages, ep: WriteEndpoint): Server.Request =>
  Server.requestOf(heldOf(messages, ep.icd, ep.message), ep.message?.bindings);

/**
 * Keys and names the command channels of fields of an endpoint, as deploying does. The
 * address holds the method and path of its request, so each endpoint on the server
 * that sends there shares the channel.
 */
const namingOf = (
  device: string,
  ep: WriteEndpoint,
  messages: ICD.Messages,
): ICD.Write.ChannelNaming => {
  const { method, path } = sentOf(messages, ep);
  const prefix = channel.escapeInvalidName(device) + channel.escapeInvalidName(path);
  return {
    address: Server.writeAddress(method, path),
    name: (field) => ICD.Write.commandName(prefix, field),
  };
};

/** @returns the endpoints of a task that send ICD messages, as deploying keys them. */
const commandTargets = (
  server: string,
  endpoints: WriteEndpoint[],
  messages: ICD.Messages,
): ICD.Write.CommandTarget[] =>
  endpoints
    .filter(sendsICD)
    .map((ep) => ({ ...ep, naming: namingOf(server, ep, messages) }));

/** Reads the endpoints of the other write tasks on a server. */
const othersParams = (server: string): ICD.Write.OthersParams<http.WriteConfig> => ({
  config: WRITE_SCHEMAS.config,
  icdsOf: ({ endpoints }) => endpoints.flatMap(({ icd: key }) => key ?? []),
  targetsOf: ({ endpoints }, messages) => commandTargets(server, endpoints, messages),
});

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

const TargetItem = (props: Tree.ItemRenderProps<string>) => {
  const path = root.config.endpoints[props.itemKey];
  const icdKey = PForm.useFieldValue(path.icd, { optional: true });
  const message = PForm.useFieldValue(path.message, { optional: true });
  return (
    <EndpointItem
      {...props}
      path={path}
      icdKey={icdKey ?? undefined}
      request={message ?? undefined}
    >
      <MessageMark itemKey={props.itemKey} />
    </EndpointItem>
  );
};

/**
 * @returns a function that gives a picked message of an ICD the HTTP request of a new
 * endpoint when it has none, through the open form of the ICD or else on the Core, so
 * that an endpoint can send it.
 */
const useGiveRequest = (): ((icdKey: icd.Key, message: icd.Message) => void) => {
  const client = PSynnax.use();
  const formats = ICD.useFormats();
  const handleError = Status.useErrorHandler();
  return (icdKey, message) => {
    if (message.http != null) return;
    const path = PICD.formPath.messages[message.key].http;
    const value = icd.httpRequestZ.parse(NEW_LINE);
    const form = formats.get(icdKey);
    if (form != null) return form.set(path, value);
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      await client.icds.dispatch(icdKey, [
        icd.set({ path: String(path).split("."), value }),
      ]);
    }, "Failed to give the message an HTTP request");
  };
};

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
  const giveRequest = useGiveRequest();
  const handleFormatChange = (icdKey: icd.Key, picked: icd.Message) =>
    pick(icdKey, picked, (sent) => {
      set(path, { ...ep, icd: icdKey, message: sent });
      giveRequest(icdKey, picked);
    });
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
      <ICD.MessageError message={message} written />
      <ICD.Write.ChannelError path={path.message.bindings} message={message} />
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
  const giveRequest = useGiveRequest();
  const handleFormatChange = (icdKey: icd.Key, picked: icd.Message) =>
    pick(icdKey, picked, (sent) => {
      set(path, { ...ep, icd: icdKey, message: sent });
      giveRequest(icdKey, picked);
    });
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

interface RequestSectionProps {
  epKey: string;
  server: http.server.Server;
}

/**
 * The request of an endpoint that sends a message. A new method, path, or path
 * parameter value gives each field a new command channel, as the address of the
 * channels changes.
 */
const RequestSection = ({ epKey, server }: RequestSectionProps) => {
  const path = icdPath(epKey);
  const ctx = PForm.useContext();
  const icdKey = PForm.useFieldValue(path.icd);
  const handleAddressChange = () =>
    ctx.set(path.message, ICD.Write.unbind(ctx.get(path.message).value));
  return (
    <PForm.Section title="Request">
      <RequestFields
        server={server}
        icdKey={icdKey}
        path={path.message}
        methods={WRITE_METHODS}
        idempotent
        onAddressChange={handleAddressChange}
      />
    </PForm.Section>
  );
};

interface EndpointDetailsProps extends DetailsProps {
  server: http.server.Server;
}

const EndpointDetails = ({ epKey, server, onAddField }: EndpointDetailsProps) => {
  const path = root.config.endpoints[epKey];
  const sends = sendsICD(PForm.useFieldValue(path));
  return (
    <Flex.Box y grow empty className={CSS.B("endpoint-details")}>
      <PForm.Sections className={CSS.B("endpoint-form")}>
        {sends ? (
          <>
            <RequestSection epKey={epKey} server={server} />
            <MessageDetails epKey={epKey} onAddField={onAddField} />
          </>
        ) : (
          <MessagePick epKey={epKey} />
        )}
      </PForm.Sections>
    </Flex.Box>
  );
};

interface EndpointsProps {
  device: http.server.Server;
  selected: string[];
  onSelect: Dispatch<SetStateAction<string[]>>;
  expanded: string[];
  onExpand: Dispatch<SetStateAction<string[]>>;
}

/** The endpoints of the task as a tree, beside the details of the selected item. */
const Endpoints = ({
  device,
  selected,
  onSelect,
  expanded,
  onExpand,
}: EndpointsProps) => {
  const client = PSynnax.use();
  const ctx = PForm.useContext();
  const handleError = Status.useErrorHandler();
  const formats = ICD.useFormats();
  const messages = ICD.useMessages();
  const list = PForm.useFieldListUtils(root.config.endpoints);
  const endpoints = PForm.useFieldValue(root.config.endpoints);
  const sending = endpoints.filter(sendsICD);
  const addDisabledReason = ICD.useAddDisabledReason(sending);
  const treeRef = useRef<HTMLDivElement>(null);
  const commandChannelsOf = ICD.Write.useCommandChannels();
  const stored = Server.storedWrites(device);
  const others = ICD.Write.useOthers(device.key, othersParams(device.name));
  const specs = commandChannelsOf(
    commandTargets(device.name, endpoints, messages),
    stored,
    others,
  );
  const plans = Task.useCommandChannelPlans(stored, specs);
  const messageOf = (ep: WriteEndpoint): ICD.Write.TargetMessage | null => {
    if (!sendsICD(ep)) return null;
    const naming = namingOf(device.name, ep, messages);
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
      title: <EndpointLabel icdKey={ep.icd} request={ep.message} />,
      details: (
        <EndpointDetails
          key={ep.key}
          epKey={ep.key}
          server={device}
          onAddField={onAddField}
        />
      ),
    }),
    duplicate,
    selected,
    onSelect,
    expanded,
    onExpand,
    copyMenuItems: (key) => {
      const ep = ctx.get(root.config.endpoints[key]).value;
      const message = heldOf(messages, ep.icd, ep.message);
      if (message == null) return null;
      const request = toCurl(message, ep.message?.bindings);
      return <Curl.CopyMenuItem server={device} request={request} />;
    },
  });

  /**
   * Adds an endpoint that sends a new POST request message with no fields, in the ICD
   * of the most endpoints, or in a new ICD named after the task when no endpoint sends
   * one.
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
      messages: [
        {
          name: messageName(NEW_LINE),
          fields: [],
          http: icd.httpRequestZ.parse(NEW_LINE),
        },
      ],
    });
    const added = { ...ep, icd: key, message: ICD.Write.create(message) };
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
    </Task.Views.Panes>
  );
};

const Content = ({
  device,
}: PlatformDevice.TaskFormContentProps<http.server.Server>) => {
  const endpoints = PForm.useFieldValue(root.config.endpoints);
  const [selected, setSelected] = useState<string[]>([]);
  const [expanded, setExpanded] = useState<string[]>(() =>
    ICD.Write.expandedOf(endpoints),
  );
  const icds = endpoints.filter(sendsICD).map((ep) => ep.icd);
  return (
    <ICD.WithFormats icdKeys={icds}>
      <Endpoints
        device={device}
        selected={selected}
        onSelect={setSelected}
        expanded={expanded}
        onExpand={setExpanded}
      />
    </ICD.WithFormats>
  );
};

/** The endpoints of the task, each with the message of an ICD that it sends. */
const Form = Server.wrapTaskForm(Content);

/** @returns the command channel of each channel binding of the enabled endpoints. */
const writeBindings = (
  endpoints: WriteEndpoint[],
  messages: ICD.Messages,
): Server.WriteBinding[] =>
  endpoints.flatMap((ep) =>
    ep.disabled || ep.message == null
      ? []
      : ep.message.bindings.flatMap((b) =>
          b.type === "channel" && b.channel !== 0
            ? [{ request: sentOf(messages, ep), channel: b.channel, field: b.field }]
            : [],
        ),
  );

/**
 * Gives each channel binding of an enabled endpoint a command channel, and stores the
 * bindings on the server.
 */
const onConfigure: Task.OnConfigure<WriteSchemas["config"]> = async (
  client,
  config,
  _,
  task,
) => {
  if (config.device == null) throw new Error("Select a server for the task");
  const server = await client.http.servers.retrieve({ key: config.device });
  const messages = await ICD.retrieveMessages(
    client,
    config.endpoints.filter(sendsICD).map(({ icd: key }) => key),
  );
  try {
    await ICD.Write.configureChannels(
      client,
      Server.storedWrites(server),
      commandTargets(server.name, config.endpoints, messages),
      await ICD.Write.retrieveOthers(
        client,
        { type: WRITE_TYPE, task, device: server.key },
        othersParams(server.name),
      ),
    );
  } finally {
    await Server.bind(client, server, [], writeBindings(config.endpoints, messages));
  }
  return [config, server.rack];
};

const useRedeployTooltip = () => {
  const endpoints = PForm.useFieldValue(root.config.endpoints);
  return ICD.useRedeployTooltip(
    endpoints.filter(sendsICD).map(({ icd }) => icd),
    { deploysDevice: true },
  );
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
