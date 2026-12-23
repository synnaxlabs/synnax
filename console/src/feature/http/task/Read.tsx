// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/http/task/Form.css";

import {
  channel,
  DisconnectedError,
  type enumeration,
  http,
  icd,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { useExclusiveCallback } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { ICD as PICD, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { deep, type http as xhttp, payload, uuid } from "@synnaxlabs/x";
import {
  type Dispatch,
  type FC,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  type RefObject,
  type SetStateAction,
  useRef,
  useState,
} from "react";

import { Server } from "@/feature/http/server";
import { type Additions, type Source, useAddData } from "@/feature/http/task/AddData";
import { DEFAULT_READ_NAME } from "@/feature/http/task/create";
import { EndpointItem, EndpointLabel } from "@/feature/http/task/EndpointLabel";
import {
  createRequest,
  endpointName,
  heldOf,
  httpOf,
  isRequest,
  replyName,
} from "@/feature/http/task/request";
import { RequestFields } from "@/feature/http/task/RequestFields";
import {
  deployReadConfigZ,
  READ_SCHEMAS,
  type ReadEndpoint,
  type ReadSchemas,
} from "@/feature/http/task/types";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<ReadSchemas>>();

const RATE_INPUT_PROPS = {
  endContent: "Hz",
  unit: "Hz",
  className: CSS.B("rate-input"),
} as const;

const Properties = () => (
  <>
    <Server.Select />
    <Flex.Box x grow wrap>
      <PForm.NumericField
        path={root.config.rate}
        label="Rate"
        inputProps={RATE_INPUT_PROPS}
      />
      <Task.Fields.NaNFill />
    </Flex.Box>
  </>
);

/** @returns the prefix of the channel names that deploying creates for a path. */
const endpointPrefix = (deviceName: string, path: string): string =>
  channel.escapeInvalidName(deviceName) + channel.escapeInvalidName(path);

const READ_METHODS: readonly xhttp.Method[] = ["GET", "POST"];

/** A new request sends text, as createRequest makes it. */
const REQUEST_FORMATS: readonly payload.Format[] = ["text"];

const REQUEST_CREATE_TEXTS = { text: "New request" };

/**
 * @returns whether an endpoint can send a message: a request with a read method and a
 * reply to read. A write task's request is a command, which a read must never poll.
 */
const sendable = (message: icd.Message): boolean =>
  isRequest(message) &&
  READ_METHODS.includes(httpOf(message).method) &&
  message.replies.length > 0;

/** @returns whether an endpoint can read a message: any message but a request. */
const readable = (message: icd.Message): boolean => !isRequest(message);

interface RequestSectionProps extends PropsWithChildren {
  /** The key of the endpoint. */
  endpoint: string;
  actions?: ReactNode;
  /** Makes the endpoint send a request message of any ICD, and read its replies. */
  onRequestChange: (
    icdKey: icd.Key,
    request: icd.Message,
    messages: icd.Message[],
  ) => void;
  /** Makes the endpoint send a new request message in its ICD. */
  onRequestCreate: () => void;
  disabled: boolean;
  /** The key of each message that the task made. */
  made: RefObject<Set<string>>;
}

/**
 * The request that an endpoint sends, which a user picks from the requests of every
 * ICD. Children follow the path and body.
 */
const RequestSection: FC<RequestSectionProps> = ({
  endpoint,
  actions,
  onRequestChange,
  onRequestCreate,
  disabled,
  made,
  children,
}) => {
  const ctx = PForm.useContext();
  const isPreview = Task.useIsPreview();
  const path = root.config.endpoints[endpoint];
  const icdKey = PForm.useFieldValue(path.icd, { optional: true });
  const request = PForm.useFieldValue(path.request, { optional: true });
  const statuses = PForm.useStatuses(path.request);
  const status = ICD.Write.statusOf(statuses, deep.present(path.request));
  const shared = () => {
    const all = ctx.get(root.config.endpoints).value;
    const sent = all.find(({ key }) => key === endpoint)?.request?.message;
    return (
      sent != null &&
      all.some((ep) => ep.key !== endpoint && ep.request?.message === sent)
    );
  };
  return (
    <PForm.Section title="Request" actions={actions}>
      <ICD.MessageFormatField
        label="Request"
        icdKey={icdKey ?? undefined}
        message={request?.message}
        onChange={onRequestChange}
        formats={REQUEST_FORMATS}
        accepts={sendable}
        onCreate={onRequestCreate}
        createTexts={REQUEST_CREATE_TEXTS}
        helpText={status?.message}
        status={status?.variant}
        disabled={disabled}
        preview={isPreview}
      />
      {icdKey != null && request != null ? (
        <RequestFields
          icdKey={icdKey}
          path={deep.present(path.request)}
          methods={READ_METHODS}
          body
          shared={shared}
          made={made}
        >
          {children}
        </RequestFields>
      ) : (
        children
      )}
    </PForm.Section>
  );
};

/** An endpoint that reads the messages of an ICD. */
interface ICDEndpoint extends ReadEndpoint {
  icd: icd.Key;
}

const readsICD = (ep: ReadEndpoint): ep is ICDEndpoint => ep.icd != null;

/**
 * @returns the path of an endpoint that reads an ICD. Nothing checks it at run time.
 */
const icdPath = (key: string) => root.config.endpoints[key] as deep.Path<ICDEndpoint>;

/** @returns the request message of an endpoint in messages. */
const requestMessage = (
  messages: ICD.Messages,
  ep: ReadEndpoint,
): icd.Message | undefined => heldOf(messages, ep.icd, ep.request);

/** @returns the request that an endpoint sends, as the server keys its channels. */
const sentOf = (messages: ICD.Messages, ep: ReadEndpoint): Server.Request =>
  Server.requestOf(requestMessage(messages, ep), ep.request?.bindings);

/** Gives the key of the request that each endpoint sends. */
type RequestKeyOf = (ep: ReadEndpoint) => string;

/** @returns a function that keys the request of an endpoint, from messages. */
const requestKeyOf =
  (messages: ICD.Messages): RequestKeyOf =>
  (ep) =>
    Server.requestKey(sentOf(messages, ep));

/** @returns where the server stores the channels of the messages of an endpoint. */
const storedSource = (
  requestKey: RequestKeyOf,
  ep: ICDEndpoint,
): ICD.Stored.Source => ({
  key: requestKey(ep),
  messages: ep.messages,
});

/** @returns each endpoint with the request that it sends, for Server.storedOf. */
const storedEndpoints = (
  messages: ICD.Messages,
  endpoints: ReadEndpoint[],
): Server.StoredEndpoint[] =>
  endpoints.map((ep) => ({ request: sentOf(messages, ep), messages: ep.messages }));

/**
 * @returns whether ep stores and reuses the channels of message: no endpoint before it
 * in endpoints reads message with the request of ep.
 */
const ownsStored = (
  requestKey: RequestKeyOf,
  endpoints: ReadEndpoint[],
  ep: ICDEndpoint,
  message: icd.MessageKey,
): boolean =>
  endpoints.find(
    (other) =>
      requestKey(other) === requestKey(ep) &&
      other.messages.some((read) => read.message === message),
  )?.key === ep.key;

/**
 * @returns stored without the channels of messages that other endpoints with the
 * request of ep read, which the server stores beside the channels of ep. It keeps a
 * message that ep reads only when ep owns its channels.
 */
const storedFor = (
  requestKey: RequestKeyOf,
  stored: Record<string, Task.ReadChannelProps>,
  endpoints: ReadEndpoint[],
  ep: ICDEndpoint,
): Record<string, Task.ReadChannelProps> => {
  const request = requestKey(ep);
  const owned = new Set(
    ep.messages
      .filter(({ message }) => ownsStored(requestKey, endpoints, ep, message))
      .map(({ message }) => ICD.Stored.key(request, message)),
  );
  const others = new Set(
    endpoints
      .filter((other) => other.key !== ep.key && requestKey(other) === request)
      .flatMap(({ messages }) =>
        messages.map(({ message }) => ICD.Stored.key(request, message)),
      )
      .filter((at) => !owned.has(at)),
  );
  return Object.fromEntries(Object.entries(stored).filter(([at]) => !others.has(at)));
};

/** @returns the name of the ICD of a task named name. */
const icdName = (name: string): string =>
  name.trim() === "" ? DEFAULT_READ_NAME : name;

/** @returns the prefix of the channel names of the messages of an endpoint. */
const usePrefix = (deviceName: string, path: deep.Path<ICDEndpoint>): string => {
  const icdKey = PForm.useFieldValue(path.icd);
  const write = PForm.useFieldValue(path.request, { optional: true });
  const message = ICD.useMessage(icdKey, write?.message ?? "");
  const { path: sent } = Server.requestOf(message ?? undefined, write?.bindings);
  return endpointPrefix(deviceName, sent);
};

const MessageMark = ({ itemKey }: { itemKey: string }) => {
  const path = icdPath(itemKey);
  const icdKey = PForm.useFieldValue(path.icd, { optional: true });
  const messages = PForm.useFieldValue(path.messages, { optional: true });
  if (icdKey == null || messages == null) return null;
  return (
    <ICD.MessageMark
      icdKey={icdKey}
      messages={messages.map(({ message }) => message)}
    />
  );
};

const SourceItem = (props: Tree.ItemRenderProps<string>) => {
  const path = root.config.endpoints[props.itemKey];
  const icdKey = PForm.useFieldValue(path.icd, { optional: true });
  const request = PForm.useFieldValue(path.request, { optional: true });
  return (
    <EndpointItem
      {...props}
      path={path}
      icdKey={icdKey ?? undefined}
      request={request ?? undefined}
    >
      <MessageMark itemKey={props.itemKey} />
    </EndpointItem>
  );
};

/** @returns the props that the panels of a message of an endpoint share. */
const useMessageProps = (
  device: http.server.Server,
  path: deep.Path<ICDEndpoint>,
  read: number,
): Omit<ICD.MessageSectionsProps, "format"> => {
  const prefix = usePrefix(device.name, path);
  return {
    path,
    read,
    prefix,
    sourceLabel: "Request time",
  };
};

interface MessagePanelProps {
  path: deep.Path<ICDEndpoint>;
  /** The index of the message in the endpoint's reads. */
  read: number;
  format: ICD.FormatForm;
  device: http.server.Server;
}

const MessageSections = ({ device, path, read, format }: MessagePanelProps) => {
  const props = useMessageProps(device, path, read);
  return <ICD.MessageSections {...props} format={format} />;
};

interface MessageDetailsProps extends MessagePanelProps {
  onAddField: () => void;
  bindDisabled: boolean;
}

const MessageDetails = ({
  device,
  path,
  read,
  format,
  onAddField,
  bindDisabled,
}: MessageDetailsProps) => {
  const props = useMessageProps(device, path, read);
  return (
    <ICD.MessageDetails
      {...props}
      format={format}
      matchTitle="Responses"
      anyLabel="Any response"
      onAddField={onAddField}
      addFieldDisabled={bindDisabled}
    />
  );
};

interface FieldDetailsProps extends MessagePanelProps {
  field: ICD.TreeField;
}

const FieldDetails = ({ device, ...rest }: FieldDetailsProps) => {
  const prefix = usePrefix(device.name, rest.path);
  return <ICD.FieldDetails {...rest} prefix={prefix} />;
};

interface EndpointDetailsProps {
  /** The key of the endpoint. */
  endpoint: string;
  /** The open form of the ICD of the endpoint. Absent when the endpoint reads none. */
  format?: ICD.FormatForm;
  device: http.server.Server;
  /** Adds a field to the message of an endpoint that reads one. */
  onAddField: () => void;
  /** Adds a message to the endpoint, for responses that its messages do not cover. */
  onAddMessage: () => void;
  /** Makes the endpoint send a request message of any ICD, and read its replies. */
  onRequestChange: RequestSectionProps["onRequestChange"];
  /** Makes the endpoint send a new request message in its ICD. */
  onRequestCreate: () => void;
  /** The key of each message that the task made. */
  made: RefObject<Set<string>>;
  /** Adds fields from the response of the endpoint, when it reads an ICD. */
  onAddData: () => void;
  /** Reads a message of an ICD instead of the one message that the endpoint reads. */
  onFormatChange: (icdKey: icd.Key, message: icd.Message) => void;
  /** Makes the endpoint read a new message of the format with no fields. */
  onFormatCreate: (format: payload.Format) => void;
  bindDisabled: boolean;
}

/**
 * The request of an endpoint. An endpoint that reads one message also shows its
 * timestamp, which each message of an endpoint that reads several shows on its own.
 */
const EndpointDetails: FC<EndpointDetailsProps> = ({
  endpoint,
  format,
  device,
  onAddField,
  onAddMessage,
  onRequestChange,
  onRequestCreate,
  made,
  onAddData,
  onFormatChange,
  onFormatCreate,
  bindDisabled,
}) => {
  const isPreview = Task.useIsPreview();
  const path = root.config.endpoints[endpoint];
  const reads = PForm.useFieldValue(path.messages);
  const icdKey = PForm.useFieldValue(path.icd);
  const request = PForm.useFieldValue(path.request, { optional: true });
  const encoding = PForm.useFieldValue(
    PICD.formPath.messages[reads.length === 1 ? reads[0].message : ""].payload.format,
    { optional: true, ctx: format },
  );
  return (
    <Flex.Box y grow empty className={CSS.B("endpoint-details")}>
      <PForm.Sections className={CSS.B("endpoint-form")}>
        <RequestSection
          endpoint={endpoint}
          onRequestChange={onRequestChange}
          onRequestCreate={onRequestCreate}
          disabled={bindDisabled}
          made={made}
          actions={
            !isPreview && (
              <>
                {encoding != null && (
                  <ICD.AddField onClick={onAddField} disabled={bindDisabled} />
                )}
                <Button.Button variant="text" size="small" onClick={onAddMessage}>
                  <Icon.Add />
                  Add message
                </Button.Button>
                {icdKey != null && (
                  <Button.Button
                    variant="text"
                    size="small"
                    onClick={onAddData}
                    disabled={bindDisabled}
                  >
                    <Icon.Add />
                    Add data
                  </Button.Button>
                )}
              </>
            )
          }
        >
          {reads.length === 1 && (
            <ICD.MessageFormatField
              icdKey={icdKey}
              message={reads[0].message}
              onChange={onFormatChange}
              formats={payload.FORMATS}
              accepts={readable}
              onCreate={onFormatCreate}
              within={request == null ? undefined : icdKey}
              usesHidden
              disabled={bindDisabled}
              preview={isPreview}
            />
          )}
        </RequestSection>
        {format != null && reads.length === 1 && (
          <MessageSections
            path={icdPath(endpoint)}
            read={0}
            format={format}
            device={device}
          />
        )}
      </PForm.Sections>
    </Flex.Box>
  );
};

interface EndpointsProps {
  device: http.server.Server;
  /** The key of each selected tree item. */
  selected: string[];
  onSelect: Dispatch<SetStateAction<string[]>>;
  expanded: string[];
  onExpand: Dispatch<SetStateAction<string[]>>;
  /** The key of each message that the task made. */
  made: RefObject<Set<string>>;
}

/** The endpoints of the task as a tree, beside the details of the selected item. */
const Endpoints: FC<EndpointsProps> = ({
  device,
  selected,
  onSelect,
  expanded,
  onExpand,
  made,
}) => {
  const client = PSynnax.use();
  const ctx = PForm.useContext();
  const handleError = Status.useErrorHandler();
  const formats = ICD.useFormats();
  const messages = ICD.useMessages();
  const requestKey = requestKeyOf(messages);
  const { push } = PForm.useFieldList(root.config.endpoints);
  const endpoints = PForm.useFieldValue(root.config.endpoints);
  const stored = Server.storedOf(device, storedEndpoints(messages, endpoints));
  const { channels: storedChannels, bindDisabled } = ICD.Stored.useChannels(stored);
  const treeRef = useRef<HTMLDivElement>(null);

  /**
   * @returns the bindings of fields that a read of an endpoint starts to read. Each
   * field reuses the channel that the server stores for its pointer, unless an endpoint
   * reads it, another endpoint owns its message, or it no longer exists or fits the
   * field. An endpoint that reads one message also reuses the channels of its earlier
   * messages, so a new message format keeps its channels.
   */
  const bindingsOf = (key: string, read: number, fields: ICD.Field[]) => {
    const ep = ctx.get(icdPath(key)).value;
    const all = ctx.get(root.config.endpoints).value;
    const held = storedFor(requestKey, stored, all, ep);
    const source = storedSource(requestKey, ep);
    const channels =
      ep.messages.length === 1
        ? ICD.Stored.channels(held, source, ep.messages[0].message)
        : (ICD.Stored.of(held, source, read)?.channels ?? {});
    return ICD.Stored.bindingsOf(
      channels,
      fields,
      ICD.writtenChannels(all),
      storedChannels,
    );
  };

  const {
    tree,
    handleSelect,
    contextMenu,
    renderItem,
    current,
    addField,
    addMessage,
    setMessages,
    setNewMessage,
  } = ICD.Tree.use({
    sources: root.config.endpoints,
    sourceOf: (ep) => (readsICD(ep) ? ep : null),
    pathOf: icdPath,
    SourceItem,
    tareable: true,
    bindDisabled,
    bindingOf: (key, read, field) => bindingsOf(key, read, [field])[0],
    messageName: (key, held) => {
      const { request } = ctx.get(root.config.endpoints[key]).value;
      const sent = held.find((m) => m.key === request?.message);
      return ICD.availableName(replyName(httpOf(sent)), held);
    },
    made,
    selected,
    onSelect,
    expanded,
    onExpand,
    treeRef,
  });

  /**
   * @returns ep sending a new request message and reading a new message that answers
   * it, each with no fields, in the ICD that the most endpoints read, or in a new ICD
   * named after the task when no endpoint reads one. The request goes before its reply.
   */
  const withMessage = async (ep: ReadEndpoint): Promise<ICDEndpoint> => {
    if (client == null) throw new DisconnectedError();
    const home = ICD.mostRead(ctx.get(root.config.endpoints).value.filter(readsICD));
    const format =
      home == null ? null : { key: home, form: ICD.formatOf(formats, home) };
    const held = format?.form.value().messages ?? [];
    const line = httpOf(undefined);
    const reply: icd.Message = {
      key: uuid.create(),
      name: ICD.availableName(replyName(line), held),
      payload: ICD.createPayload("json"),
      replies: [],
    };
    const request = createRequest(line, [...held, reply], [reply.key]);
    let icdKey: icd.Key;
    if (format == null) {
      const name = icdName(ctx.get(root.name).value);
      icdKey = (await client.icds.create({ name, messages: [request, reply] })).key;
    } else {
      icdKey = format.key;
      format.form.batch(() => {
        format.form.insert(PICD.formPath.messages, request, held.at(-1)?.key);
        format.form.insert(PICD.formPath.messages, reply, request.key);
      });
    }
    made.current.add(request.key);
    made.current.add(reply.key);
    return {
      ...ep,
      icd: icdKey,
      request: { message: request.key, bindings: [] },
      messages: [icd.readMessageZ.parse({ message: reply.key })],
    };
  };

  /**
   * Adds each message that an endpoint reads to the replies of its request message,
   * as the Core requires of each message that an endpoint reads.
   */
  const joinReplies = (key: string) => {
    const ep = ctx.get(root.config.endpoints[key]).value;
    if (ep.icd == null || ep.request == null) return;
    const form = formats.get(ep.icd);
    const request = form?.value().messages.find((m) => m.key === ep.request?.message);
    if (form == null || request == null) return;
    const missing = ep.messages
      .map(({ message }) => message)
      .filter((message) => !request.replies.includes(message));
    if (missing.length === 0) return;
    form.set(PICD.formPath.messages[request.key].replies, [
      ...request.replies,
      ...missing,
    ]);
  };

  // Adds run one at a time, so a second click cannot make a second ICD.
  const runExclusive = useExclusiveCallback(
    async (add: () => Promise<void>) => await add(),
  );
  const runAdd = (add: () => Promise<void>, message: string) =>
    handleError(async () => await runExclusive(add), message);

  const handleAdd = () =>
    runAdd(async () => {
      const ep = await withMessage(http.readEndpointZ.parse({}));
      push(ep);
      onSelect([ep.key]);
      tree.expand(ep.key);
      treeRef.current?.focus();
    }, "Failed to add endpoint");
  const isPreview = Task.useIsPreview();

  const handleAddMessage = (key: string) => {
    const path = root.config.endpoints[key];
    const ep = ctx.get(path).value;
    if (readsICD(ep)) {
      addMessage(key);
      joinReplies(key);
      return;
    }
    runAdd(async () => ctx.set(path, await withMessage(ep)), "Failed to add message");
  };

  /**
   * Removes the request message of an endpoint from its ICD when the task made it and
   * no other endpoint sends it.
   */
  const leaveRequest = (ep: ReadEndpoint) => {
    const left = ep.request?.message;
    if (ep.icd == null || left == null || !made.current.has(left)) return;
    const all = ctx.get(root.config.endpoints).value;
    if (all.some((e) => e.key !== ep.key && e.request?.message === left)) return;
    made.current.delete(left);
    ICD.removeMessage(ICD.formatOf(formats, ep.icd), left);
  };

  /**
   * Makes an endpoint that reads an ICD send a new request message, which each message
   * that the endpoint reads answers. The request goes before the first message that the
   * endpoint reads. The request that the endpoint sent leaves its ICD as leaveRequest
   * says.
   */
  const handleNewRequest = (key: string) => {
    const path = root.config.endpoints[key];
    const ep = ctx.get(path).value;
    if (!readsICD(ep)) return;
    leaveRequest(ep);
    const format = ICD.formatOf(formats, ep.icd);
    const held = format.value().messages;
    const replies = ep.messages.map(({ message }) => message);
    const request = createRequest(httpOf(undefined), held, replies);
    const first = held.findIndex(({ key: k }) => replies.includes(k));
    // An absent key puts the request first.
    const after = first < 0 ? held.at(-1)?.key : held[first - 1]?.key;
    format.insert(PICD.formPath.messages, request, after);
    made.current.add(request.key);
    ctx.set(path.request, { message: request.key, bindings: [] });
  };

  /**
   * Makes an endpoint send a request message of any ICD, and read each reply of it.
   * The request that the endpoint sent leaves its ICD as leaveRequest says, and each
   * message that it stops reading as setMessages says.
   */
  const setRequest = (
    key: string,
    icdKey: icd.Key,
    picked: icd.Message,
    messages: icd.Message[],
  ) => {
    const path = root.config.endpoints[key];
    const ep = ctx.get(path).value;
    if (ep.icd === icdKey && ep.request?.message === picked.key) return;
    // The open form of the ICD holds edits that the Core may not hold yet.
    const held = formats.get(icdKey)?.value().messages ?? messages;
    const request = held.find(({ key: k }) => k === picked.key) ?? picked;
    const replies = request.replies.flatMap(
      (reply) => held.find(({ key: k }) => k === reply) ?? [],
    );
    leaveRequest(ep);
    ctx.batch(() => {
      // The request comes first, so each read reuses the channels it stores.
      ctx.set(path.request, ICD.Write.request(request));
      setMessages(key, icdKey, replies);
    });
  };

  const addData = useAddData();

  /**
   * @returns each endpoint that reads an ICD and sends a request, with the JSON
   * messages that it reads.
   */
  const addDataSources = (): Source[] =>
    ctx
      .get(root.config.endpoints)
      .value.filter(readsICD)
      .flatMap((ep) => {
        const message = requestMessage(ICD.messagesOf(formats), ep);
        if (message == null || ep.request == null) return [];
        return [{ key: ep.key, message, request: ep.request, messages: readsOf(ep) }];
      });

  /** @returns the JSON messages that an endpoint reads, in the order of its reads. */
  const readsOf = (ep: ICDEndpoint): Source["messages"] =>
    ep.messages.flatMap(({ message, time, bindings }, read) => {
      const held = ICD.heldMessage(formats, ep.icd, message);
      if (held?.payload.format !== "json") return [];
      const bound = new Set(bindings.map(({ field }) => field));
      const pointers = held.payload.fields
        .filter(({ key }) => key === time || bound.has(key))
        .map(({ pointer }) => pointer);
      return [{ read, name: held.name, match: held.payload.match, pointers }];
    });

  /**
   * Appends the picked fields of each endpoint to the message of its read, and reads
   * each picked pointer. One request first creates the enumerations that the appended
   * fields link. A pointer that the message holds by then is not appended, and the read
   * reads the held field.
   */
  const addPicks = async (additions: Additions) => {
    if (client == null) throw new DisconnectedError();
    const all = ctx.get(root.config.endpoints).value;
    const picks = [...additions].flatMap(([key, { read, fields: inferred, index }]) => {
      const ep = all.find((e) => e.key === key);
      if (ep == null || !readsICD(ep)) return [];
      const names = ICD.fieldNames(inferred.map(({ pointer }) => pointer));
      const created = inferred.map((f, i) => ICD.createReadField(f, names[i]));
      const fields = created.map(({ field }) => field);
      const enumerations = created.flatMap(({ enumeration }) => enumeration ?? []);
      const { message } = ep.messages[read];
      return [{ key, read, index, icd: ep.icd, message, fields, enumerations }];
    });
    const unnamed = new Map<enumeration.Key, ICD.UnnamedEnumeration>(
      picks.flatMap(({ enumerations }) => enumerations.map((e) => [e.key, e])),
    );
    // Each plan sees the fields that the plans before it append to its message.
    const planned = new Map<icd.MessageKey, icd.Message>();
    const named = picks.flatMap(({ icd: icdKey, message, fields }) => {
      const held = planned.get(message) ?? ICD.heldMessage(formats, icdKey, message);
      if (held?.payload.format !== "json") return [];
      const appended = ICD.appendFields(ICD.actionInserter([]), held, fields);
      const payload = {
        ...held.payload,
        fields: [...held.payload.fields, ...appended],
      };
      planned.set(message, { ...held, payload });
      const { name } = ICD.formatOf(formats, icdKey).value();
      return ICD.nameEnumerations(name, appended, unnamed);
    });
    if (named.length > 0) await client.enumerations.create(named);
    // The form can change while the enumerations save, so each pick reads it again.
    ctx.batch(() => {
      for (const { key, read, icd: icdKey, message, fields, index } of picks) {
        const held = ICD.heldMessage(formats, icdKey, message);
        if (held == null) continue;
        const format = ICD.formatOf(formats, icdKey);
        const appended: icd.JSONField[] = [];
        format.batch(() => appended.push(...ICD.appendFields(format, held, fields)));
        const now = [...ICD.jsonFields(held), ...appended];
        const path = icdPath(key).messages[read];
        const prior = ctx.get(path).value;
        const reading = new Set(prior.bindings.map(({ field }) => field));
        const picked = new Set(fields.map(({ pointer }) => pointer));
        const added = now.filter(
          ({ key: k, pointer }) => picked.has(pointer) && !reading.has(k),
        );
        const time = now.find(({ pointer }) => pointer === index)?.key ?? prior.time;
        const toBind =
          prior.bindings.length > 0
            ? added.filter((f) => f.key !== time)
            : ICD.fieldsToBind(added, time);
        ctx.set(path, {
          ...prior,
          time,
          bindings: [...prior.bindings, ...bindingsOf(key, read, toBind)],
        });
        tree.expand(key);
      }
    });
  };

  const handleAddData = (key: string) =>
    runAdd(async () => {
      const additions = await addData({
        device,
        sources: addDataSources(),
        initial: key,
      });
      if (additions != null) await addPicks(additions);
    }, "Failed to add data");

  const ep =
    current == null ? undefined : endpoints.find(({ key }) => key === current.source);
  const format = ep != null && readsICD(ep) ? formats.get(ep.icd) : undefined;
  let details = null;
  let title = null;
  let detailsPath: deep.Target<unknown> | null = null;
  if (ep != null && format != null && current?.kind === "field") {
    const read = icdPath(ep.key).messages[current.read];
    const i = ep.messages[current.read].bindings.findIndex(
      ({ field }) => field === current.field.key,
    );
    detailsPath = i < 0 ? read : read.bindings[i];
    title = (
      <Text.Text level="p" weight={500} overflow="fade">
        {current.field.name}
      </Text.Text>
    );
    details = (
      <FieldDetails
        key={selected[0]}
        path={icdPath(ep.key)}
        read={current.read}
        field={current.field}
        format={format}
        device={device}
      />
    );
  } else if (ep != null && format != null && current?.kind === "message") {
    detailsPath = icdPath(ep.key).messages[current.read];
    title = <ICD.MessageLabel path={icdPath(ep.key)} read={current.read} />;
    details = (
      <MessageDetails
        key={selected[0]}
        path={icdPath(ep.key)}
        read={current.read}
        format={format}
        device={device}
        onAddField={() => addField(ep.key, current.read)}
        bindDisabled={bindDisabled}
      />
    );
  } else if (ep != null) {
    detailsPath = root.config.endpoints[ep.key];
    title = <EndpointLabel icdKey={ep.icd} request={ep.request} />;
    details = (
      <EndpointDetails
        key={ep.key}
        endpoint={ep.key}
        format={format}
        device={device}
        onAddField={() => addField(ep.key, 0)}
        onAddMessage={() => handleAddMessage(ep.key)}
        onRequestChange={(icdKey, request, messages) =>
          setRequest(ep.key, icdKey, request, messages)
        }
        onRequestCreate={() => handleNewRequest(ep.key)}
        made={made}
        onAddData={() => handleAddData(ep.key)}
        onFormatChange={(icdKey, message) => {
          setMessages(ep.key, icdKey, [message]);
          joinReplies(ep.key);
        }}
        onFormatCreate={(format) => {
          setNewMessage(ep.key, format);
          joinReplies(ep.key);
        }}
        bindDisabled={bindDisabled}
      />
    );
  }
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
        >
          {renderItem}
        </Task.Views.TreeList>
      }
      detailsPath={detailsPath}
      title={title ?? undefined}
    >
      {details ?? (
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

/** A message that an endpoint reads. */
type BoundMessage = ICD.BoundMessage<ICDEndpoint>;

/**
 * @returns the channels that stored holds for b, or undefined when an earlier endpoint
 * of endpoints owns them.
 */
const storedPropsOf = (
  requestKey: RequestKeyOf,
  stored: Record<string, Task.ReadChannelProps>,
  endpoints: ReadEndpoint[],
  b: BoundMessage,
): Task.ReadChannelProps | undefined =>
  ownsStored(requestKey, endpoints, b.source, b.source.messages[b.read].message)
    ? ICD.Stored.of(stored, storedSource(requestKey, b.source), b.read)
    : undefined;

/**
 * Plans the channels of each message of endpoints in bound, in deploy order with one
 * planner. A message plans with the channels that earlier ones keep, so it leaves a
 * stored channel that another binding writes.
 */
const planMessages = (
  planner: Task.Planner,
  server: http.server.Server,
  endpoints: ReadEndpoint[],
  bound: BoundMessage[],
  messages: ICD.Messages,
): ICD.MessagePlan[] => {
  const stored = Server.storedOf(server, storedEndpoints(messages, endpoints));
  const requestKey = requestKeyOf(messages);
  return ICD.planMessages(
    planner,
    bound,
    ICD.writtenChannels(endpoints),
    (b) => endpointPrefix(server.name, sentOf(messages, b.source).path),
    (b) => storedPropsOf(requestKey, stored, endpoints, b),
  );
};

interface MessagePlansProps extends PropsWithChildren {
  device: http.server.Server;
}

/**
 * Plans the channels of every message that the task reads, together and as deploying
 * plans them, for the tree and the panes.
 */
const MessagePlans = ({ device, children }: MessagePlansProps): ReactElement => {
  const endpoints = PForm.useFieldValue(root.config.endpoints);
  const messages = ICD.useMessages();
  const bound = endpoints
    .filter(readsICD)
    .filter(({ disabled }) => !disabled)
    .flatMap((source) =>
      source.messages.flatMap((read, r): BoundMessage[] => {
        const message = ICD.messageOf(messages, source, r);
        if (message == null) return [];
        const fields = ICD.readFields<ICD.Field>(message.payload.fields, read);
        return [{ source, read: r, message, fields }];
      }),
    );
  const stored = Server.storedOf(device, storedEndpoints(messages, endpoints));
  const requestKey = requestKeyOf(messages);
  const sources = bound.map((b) => ({
    key: b.source.key,
    position: b.read,
    read: b.source.messages[b.read],
    message: b.message,
    prefix: endpointPrefix(device.name, sentOf(messages, b.source).path),
    props: storedPropsOf(requestKey, stored, endpoints, b),
  }));
  const plans = Task.useChannelPlans(sources, (planner) =>
    planMessages(planner, device, endpoints, bound, messages),
  );
  const reads = bound.map(({ source, read }, i): ICD.PlannedRead => ({
    path: icdPath(source.key),
    read,
    plan: plans[i],
  }));
  return <ICD.Plans plans={reads}>{children}</ICD.Plans>;
};

const Content = ({ device }: { device: http.server.Server }) => {
  const endpoints = PForm.useFieldValue(root.config.endpoints);
  const [selected, setSelected] = useState<string[]>([]);
  const [expanded, setExpanded] = useState<string[]>(() =>
    ICD.Tree.initialExpanded(endpoints),
  );
  const made = useRef(new Set<string>());
  const reading = endpoints.filter(readsICD);
  const body = (
    <MessagePlans device={device}>
      <Endpoints
        device={device}
        selected={selected}
        onSelect={setSelected}
        expanded={expanded}
        onExpand={setExpanded}
        made={made}
      />
    </MessagePlans>
  );
  return (
    <ICD.WithFormats icdKeys={reading.map((ep) => ep.icd)}>{body}</ICD.WithFormats>
  );
};

/** The endpoints of the task, each with the messages of its ICD that it reads. */
const Form = Server.wrapTaskForm(Content);

/** @returns the channel of each field with a pointer that a message binds. */
const readBindings = (
  messages: ICD.Messages,
  { source, read, fields }: BoundMessage,
): Server.ReadBinding[] =>
  source.messages[read].bindings.flatMap(({ field, channel }) => {
    const f = fields.find(({ key }) => key === field);
    if (channel === 0 || f == null || !("pointer" in f)) return [];
    return [{ request: sentOf(messages, source), pointer: f.pointer, channel }];
  });

/**
 * Gives each field that an enabled endpoint reads a channel, binds it, and stores the
 * bindings on the server.
 */
const onConfigure: Task.OnConfigure<ReadSchemas["config"]> = async (client, config) => {
  if (config.device == null) throw new Error("Select a server for the task");
  const server = await client.http.servers.retrieve({ key: config.device });
  const reading = config.endpoints.filter(readsICD);
  const enabled = reading.filter(({ disabled }) => !disabled);
  // A disabled endpoint keys the channels it owns by its request too.
  const messages = await ICD.retrieveMessages(
    client,
    reading.map((ep) => ep.icd),
  );
  // Every format is checked before any channel is created.
  const bound = enabled.flatMap((ep) =>
    ep.messages.map((_, read) =>
      ICD.boundMessage(messages, ep, read, endpointName(sentOf(messages, ep))),
    ),
  );
  // A deploy that fails partway keeps the channels it made for the next one.
  try {
    const plans = await Task.planChannels(client, (planner) =>
      planMessages(planner, server, config.endpoints, bound, messages),
    );
    for (const [i, b] of bound.entries()) await ICD.applyMessage(client, b, plans[i]);
  } finally {
    await Server.bind(
      client,
      server,
      bound.flatMap((b) => readBindings(messages, b)),
      [],
    );
  }
  return [config, server.rack];
};

const useRedeployTooltip = () => {
  const endpoints = PForm.useFieldValue(root.config.endpoints);
  return ICD.useRedeployTooltip(
    endpoints.filter(readsICD).map(({ icd }) => icd),
    { deploysDevice: true },
  );
};

export const Read = Task.wrapForm({
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  type: "http_read",
  onConfigure,
  useRedeployTooltip,
});
