// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, http, icd, type Synnax, type task } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
  holdRequests,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { array, DataType, type http as xhttp, type payload, uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { page, server } from "vitest/browser";
import type { z } from "zod";

import { HTTP } from "@/feature/http";
import { createHTTPServer } from "@/feature/http/testutil";
import { createRunningRack } from "@/platform/device/testutil";
import { ICD } from "@/platform/icd";
import {
  pickMessageFormat,
  pickNewMessage,
  retrieveNames,
  searchMessageFormats,
} from "@/platform/icd/testutil";
import {
  answerNextCommand,
  awaitEditableForm,
  awaitTare,
  clickDeploy,
  clickListButton,
  deployAndAwaitTask,
  expectRedeployTooltip,
  findDetailsButton,
  findDetailsPane,
  preloadForms,
  renderTaskFormTab,
  type RenderTaskFormTabOptions,
  reportFieldErrors,
  reportTaskRunning,
} from "@/platform/task/testutil";
import { findDialogTriggerByText, findIconButton, getLabeledInput } from "@/testutil";

// The form renders read-only until the update grant lands, and a preview field renders
// no input, so wait for it to become editable before querying fields.
const renderRead = async (options: RenderTaskFormTabOptions = {}) => {
  const rendered = await renderTaskFormTab(HTTP.Task.FORMS[HTTP.Task.READ_TYPE], {
    task: ZERO_DRAFT,
    ...options,
  });
  await awaitEditableForm();
  return rendered;
};

const addEndpoint = async (): Promise<void> => {
  await clickListButton("Add endpoint");
  await screen.findByText("Message format");
};

const createReadConfig = (
  device: string,
  endpoints: HTTP.Task.ReadEndpoint[],
): z.infer<HTTP.Task.ReadSchemas["config"]> => ({
  ...HTTP.Task.READ_SCHEMAS.config.parse({}),
  device,
  endpoints,
});

// Drafts carry no key; the created row mints its own.
const ZERO_DRAFT: task.New<HTTP.Task.ReadSchemas> = {
  name: "HTTP read task",
  type: HTTP.Task.READ_TYPE,
  config: HTTP.Task.READ_SCHEMAS.config.parse({}),
};

const createDraft = async (
  client: Synnax,
  config: z.infer<HTTP.Task.ReadSchemas["config"]>,
) => await client.tasks.create({ ...ZERO_DRAFT, config }, HTTP.Task.READ_SCHEMAS);

await preloadForms(HTTP.Task.FORMS);

const client = createTestClient();

const NO_FIELDS = "Message has no fields";

const createField = (name: string, kind: payload.Kind = "float"): icd.JSONField =>
  icd.jsonFieldZ.parse({ name, pointer: `/${name}`, type: kind });

interface EndpointParams extends Partial<
  Omit<HTTP.Task.ReadEndpoint, "request" | "messages">
> {
  /** The fields of the message that the endpoint reads, each bound to channel 0. */
  fields?: icd.JSONField[];
  /** The method of the request message. */
  method?: xhttp.Method;
  /** The path of the request message. */
  path?: string;
  /** The parameters of the request message. */
  parameters?: icd.HTTPParameter[];
  /** The values that the endpoint gives the parameters of its request. */
  values?: icd.WriteBinding[];
  /** The text of the JSON body of the request. */
  body?: string;
}

/** @returns the JSON payload that sends text, or a payload that sends no body. */
const createBody = (text: string | undefined): icd.Payload => {
  if (text == null) return icd.payloadZ.parse({ format: "text" });
  const parsed = ICD.parseTyped("json", text);
  if ("error" in parsed) throw new Error(parsed.error);
  return parsed.value;
};

/**
 * @returns an endpoint that sends a new request message and reads a new message, its
 * reply, of its fields, in a new ICD. The request is named after its method and path,
 * and the reply after the request.
 */
const createEndpoint = async ({
  fields: messageFields = [],
  method = "GET",
  path = "",
  parameters = [],
  values = [],
  body,
  ...rest
}: EndpointParams = {}): Promise<HTTP.Task.ReadEndpoint> => {
  const ep = http.readEndpointZ.parse(rest);
  const name = `${method} ${path}`.trim();
  const message: icd.Message = {
    key: uuid.create(),
    name: `${name} response`,
    payload: { format: "json", fields: messageFields },
    replies: [],
  };
  const request: icd.Message = {
    key: uuid.create(),
    name,
    payload: createBody(body),
    replies: [message.key],
    http: icd.httpRequestZ.parse({ method, path, parameters }),
  };
  const format = await client.icds.create({
    name: uniqueName("format"),
    messages: [request, message],
  });
  const bindings = messageFields.map(({ key }) =>
    icd.readBindingZ.parse({ field: key }),
  );
  return {
    ...ep,
    icd: format.key,
    request: { message: request.key, bindings: values },
    messages: [icd.readMessageZ.parse({ message: message.key, bindings })],
  };
};

/** @returns the ICD that ep reads, as the Core holds it. */
const retrieveICD = async (ep: HTTP.Task.ReadEndpoint): Promise<icd.ICD> => {
  assertDefined(ep.icd, "the endpoint reads no ICD");
  return await client.icds.retrieve(ep.icd);
};

/** Inserts message into the ICD of ep, after its other messages, and reads none. */
const insertMessage = async (
  ep: HTTP.Task.ReadEndpoint,
  message: icd.Message,
): Promise<void> => {
  const held = await retrieveICD(ep);
  await client.icds.dispatch(
    held.key,
    icd.insert({
      path: ["messages"],
      value: message,
      after: held.messages.at(-1)?.key,
    }),
  );
};

/**
 * Adds a message of fields to the ICD of ep, and reads it after the others, as a reply
 * of the request of ep.
 */
const addMessage = async (
  ep: HTTP.Task.ReadEndpoint,
  name: string,
  fields: icd.JSONField[],
  match: icd.JSONMatch = { type: "string", pointer: "/kind", value: name },
): Promise<icd.Message> => {
  const message: icd.Message = {
    key: uuid.create(),
    name,
    payload: {
      format: "json",
      match,
      fields,
    },
    replies: [],
  };
  await insertMessage(ep, message);
  const request = ep.request?.message;
  assertDefined(request, "the endpoint sends no request");
  const replies = (await retrieveICD(ep)).messages.find(
    ({ key }) => key === request,
  )?.replies;
  assertDefined(replies, "the ICD holds no request of the endpoint");
  await client.icds.dispatch(
    (await retrieveICD(ep)).key,
    icd.set({
      path: ["messages", request, "replies"],
      value: [...replies, message.key],
    }),
  );
  const bindings = fields.map(({ key }) => icd.readBindingZ.parse({ field: key }));
  ep.messages.push(icd.readMessageZ.parse({ message: message.key, bindings }));
  return message;
};

/**
 * @returns an endpoint that sends a new request message of path in the ICD of ep, which
 * the messages that ep reads answer, and reads them.
 */
const createSibling = async (
  ep: HTTP.Task.ReadEndpoint,
  key: string,
  path: string,
): Promise<HTTP.Task.ReadEndpoint> => {
  const request: icd.Message = {
    key: uuid.create(),
    name: `GET ${path}`,
    payload: icd.payloadZ.parse({ format: "text" }),
    replies: ep.messages.map(({ message }) => message),
    http: icd.httpRequestZ.parse({ path }),
  };
  await insertMessage(ep, request);
  return { ...ep, key, request: { message: request.key, bindings: [] } };
};

/** @returns the message that ep reads at read, as the Core holds it. */
const retrieveRead = async (
  ep: HTTP.Task.ReadEndpoint,
  read: number = 0,
): Promise<icd.Message> => {
  const message = (await retrieveICD(ep)).messages.find(
    ({ key }) => key === ep.messages[read].message,
  );
  assertDefined(message, "the ICD holds no message that the endpoint reads");
  return message;
};

/** @returns the request message of ep, as the Core holds it. */
const retrieveRequest = async (ep: HTTP.Task.ReadEndpoint): Promise<icd.Message> => {
  const message = (await retrieveICD(ep)).messages.find(
    ({ key }) => key === ep.request?.message,
  );
  assertDefined(message, "the ICD holds no request of the endpoint");
  return message;
};

/** Types value into the table cell named name, and commits it. */
const commitCell = (name: string, value: string) => {
  const input = screen.getByRole<HTMLInputElement>("textbox", { name });
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
};

// The form body renders against a server only. `as` is the client that renders the
// form, when not the one that saves the task.
const renderWithServer = async (
  endpoints: HTTP.Task.ReadEndpoint[] = [],
  reads: http.server.Read[] = [],
  as: Synnax = client,
) => {
  const httpServer = await createHTTPServer(client, { reads });
  const draft = await createDraft(client, createReadConfig(httpServer.key, endpoints));
  const rendered = await renderRead({ client: as, taskKey: draft.key });
  return { ...rendered, httpServer, draft };
};

/** @returns a float channel on a new index, as deploying creates one. */
const createIndexed = async (name: string): Promise<channel.Channel> => {
  const time = await client.channels.create({
    name: uniqueName(`${name}_time`),
    dataType: DataType.TIMESTAMP,
    isIndex: true,
  });
  return await client.channels.create({
    name: uniqueName(name),
    dataType: DataType.FLOAT64,
    index: time.key,
  });
};

/** @returns a read that a server stores for the pointer of a request. */
const storedRead = (
  ch: channel.Channel,
  pointer: string,
  path: string = "/data",
  method: http.server.ReadRequest["method"] = "GET",
): http.server.Read => ({
  key: String(ch.key),
  request: { method, path, query: [] },
  pointer,
  channel: ch.key,
});

const retrieveReads = async (key: string) =>
  (await client.http.servers.retrieve({ key })).reads;

/**
 * Stops and then starts reading the field named name, once its checkbox enables. Waits
 * for bindings to hold none in between.
 */
const readAgain = async (
  name: string,
  bindings: () => Promise<unknown>,
): Promise<void> => {
  fireEvent.click(
    await screen.findByRole("treeitem", { name: new RegExp(`^${name}`) }),
  );
  const box = await screen.findByRole<HTMLInputElement>("checkbox", {
    name: `Read ${name}`,
  });
  await waitFor(() => expect(box.disabled).toBe(false));
  fireEvent.click(box);
  await waitFor(async () => expect(await bindings()).toEqual([]));
  fireEvent.click(box);
};

const retrieveEndpoints = async (key: string) =>
  (await client.tasks.retrieve({ key, schemas: HTTP.Task.READ_SCHEMAS })).config
    .endpoints;

const deploy = async (container: HTMLElement, key: string) =>
  await deployAndAwaitTask(client, container, key, HTTP.Task.READ_SCHEMAS);

describe("Read", () => {
  it("should ask for a server while the task has none", async () => {
    await createHTTPServer(client);
    await renderRead();
    await screen.findByText("No device selected");
    expect(screen.queryByText("No endpoints")).toBeNull();
  });

  it("should name the ICD of each endpoint that reads one in the redeploy tooltip", async () => {
    const first = await createEndpoint({ path: "/a" });
    const second = await createEndpoint({ path: "/b" });
    const raw = http.readEndpointZ.parse({});
    const { draft } = await renderWithServer([first, raw, second]);
    const [a, b] = await retrieveNames(
      client,
      [first, second].map(({ icd: key }) => {
        assertDefined(key);
        return key;
      }),
    );
    await reportTaskRunning(client, draft, "stale");
    await expectRedeployTooltip(
      `This task, its device, or the ICDs ${a} and ${b} changed since deploy. Redeploy to apply.`,
    );
  });

  it("should name only the device in the redeploy tooltip while no endpoint reads an ICD", async () => {
    const { draft } = await renderWithServer([http.readEndpointZ.parse({})]);
    await reportTaskRunning(client, draft, "stale");
    await expectRedeployTooltip(
      "This task or its device changed since deploy. Redeploy to apply.",
    );
  });

  it("should show the empty state and add + select an endpoint", async () => {
    await renderWithServer();
    await screen.findByText("No endpoint selected");
    await screen.findByText("No endpoints");
    await addEndpoint();
    expect(screen.getAllByText("New endpoint").map(treatment)).not.toContain("code");
    await screen.findByRole("button", { name: "GET" });
    expect(screen.getByRole("button", { name: "POST" })).toBeTruthy();
    expect(screen.getByLabelText<HTMLInputElement>(/^Path/).placeholder).toBe("None");
    expect(screen.getByText("Headers")).toBeTruthy();
    expect(screen.getByText("Query parameters")).toBeTruthy();
    expect(screen.queryByText("No endpoint selected")).toBeNull();
  });

  it("should add an endpoint from the empty details pane", async () => {
    await renderWithServer();
    fireEvent.click(await findDetailsButton("Add endpoint"));
    await screen.findByText("Message format");
  });

  it("should offer no add in the empty details pane of a preview", async () => {
    const httpServer = await createHTTPServer(client);
    const draft = await createDraft(client, createReadConfig(httpServer.key, []));
    // A preview never turns editable, so the spec does not wait for that.
    await renderTaskFormTab(HTTP.Task.FORMS[HTTP.Task.READ_TYPE], {
      client,
      as: await createTestClientWithRole(client, "Viewer"),
      taskKey: draft.key,
    });
    const details = await findDetailsPane();
    await within(details).findByText("No endpoint selected");
    expect(within(details).queryByRole("button", { name: "Add endpoint" })).toBeNull();
  });

  it("should focus the tree on a new endpoint", async () => {
    await renderWithServer();
    await addEndpoint();
    const item = await screen.findByRole("treeitem", { name: /New endpoint/ });
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("tree")));
    expect(item.getAttribute("aria-selected")).toBe("true");
  });

  it("should make an ICD named after the task for the message of a new endpoint", async () => {
    const { draft } = await renderWithServer();
    await addEndpoint();
    const [ep] = await waitFor(async () => {
      const endpoints = await retrieveEndpoints(draft.key);
      expect(endpoints[0]?.icd).toBeDefined();
      return endpoints;
    });
    const icdKey = ep.icd;
    assertDefined(icdKey, "the endpoint reads no ICD");
    const format = await client.icds.retrieve(icdKey);
    expect(format.name).toBe("HTTP read task");
    expect(format.messages.map(({ name }) => name)).toEqual(["GET", "GET response"]);
    const [request, response] = format.messages;
    expect(request.http).toEqual({
      method: "GET",
      path: "",
      parameters: [],
      idempotent: false,
    });
    expect(request.replies).toEqual([response.key]);
    expect(request.payload).toEqual(icd.payloadZ.parse({ format: "text" }));
    expect(ep.request).toEqual({ message: request.key, bindings: [] });
    expect(ep.messages).toEqual([{ message: response.key, bindings: [] }]);
    expect(await client.icds.check(format)).toEqual([]);
  });

  it("should rename the request and its reply after a new method and path", async () => {
    const { draft } = await renderWithServer();
    await addEndpoint();
    fireEvent.click(await screen.findByRole("button", { name: "POST" }));
    fireEvent.change(await screen.findByLabelText(/^Path/), {
      target: { value: "/b" },
    });
    await waitFor(async () => {
      const [ep] = await retrieveEndpoints(draft.key);
      const { messages } = await retrieveICD(ep);
      expect(messages.map(({ name }) => name)).toEqual(["POST /b", "POST /b response"]);
      expect(messages[0].http).toMatchObject({ method: "POST", path: "/b" });
    });
    await screen.findByRole("treeitem", { name: /\/b/ });
  });

  it("should add the message of a later endpoint to the ICD of the first", async () => {
    const first = await createEndpoint({ key: "ep1", path: "/a" });
    const { draft } = await renderWithServer([first]);
    await screen.findByRole("treeitem", { name: /\/a/ });
    await addEndpoint();
    await waitFor(async () =>
      expect(await retrieveEndpoints(draft.key)).toHaveLength(2),
    );
    const [, added] = await retrieveEndpoints(draft.key);
    const icdKey = first.icd;
    assertDefined(icdKey, "the first endpoint reads no ICD");
    expect(added.icd).toBe(icdKey);
    await waitFor(async () =>
      expect(
        (await client.icds.retrieve(icdKey)).messages.map(({ name }) => name),
      ).toEqual(["GET /a", "GET /a response", "GET", "GET response"]),
    );
  });

  it("should number the name of a new message that the ICD already holds", async () => {
    const first = await createEndpoint({ key: "ep1" });
    const icdKey = first.icd;
    assertDefined(icdKey, "the first endpoint reads no ICD");
    const { draft } = await renderWithServer([first]);
    await screen.findByRole("treeitem", { name: /New endpoint/ });
    await addEndpoint();
    await waitFor(async () =>
      expect(await retrieveEndpoints(draft.key)).toHaveLength(2),
    );
    await waitFor(async () =>
      expect(
        (await client.icds.retrieve(icdKey)).messages.map(({ name }) => name),
      ).toEqual(["GET", "GET response", "GET 2", "GET response 2"]),
    );
  });

  it("should add a message to an endpoint from its details", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/a" });
    const icdKey = ep.icd;
    assertDefined(icdKey, "the endpoint reads no ICD");
    const { draft } = await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/a/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Add message" }));
    await waitFor(async () => {
      const { messages } = await client.icds.retrieve(icdKey);
      expect(messages.map(({ name }) => name)).toEqual([
        "GET /a",
        "GET /a response",
        "GET /a response 2",
      ]);
      const [{ messages: reads }] = await retrieveEndpoints(draft.key);
      const replies = messages.slice(1).map(({ key }) => key);
      expect(reads.map(({ message }) => message)).toEqual(replies);
      expect(messages[0].replies).toEqual(replies);
    });
  });

  it("should give a new request to an endpoint that reads an ICD and sends none", async () => {
    const reply: icd.Message = {
      key: uuid.create(),
      name: "Data",
      payload: { format: "json", fields: [] },
      replies: [],
    };
    const format = await client.icds.create({
      name: uniqueName("format"),
      messages: [reply],
    });
    const ep: HTTP.Task.ReadEndpoint = {
      ...http.readEndpointZ.parse({ key: "ep1", disabled: true }),
      icd: format.key,
      messages: [icd.readMessageZ.parse({ message: reply.key })],
    };
    const { draft } = await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /New endpoint/ }));
    await pickNewMessage("Select request", "New request");
    await waitFor(async () => {
      const { messages } = await client.icds.retrieve(format.key);
      expect(messages.map(({ name }) => name)).toEqual(["GET", "Data"]);
      expect(messages[0].http).toMatchObject({ method: "GET", path: "" });
      expect(messages[0].replies).toEqual([reply.key]);
      const [{ request }] = await retrieveEndpoints(draft.key);
      expect(request).toEqual({ message: messages[0].key, bindings: [] });
    });
    await findDialogTriggerByText("GET");
  });

  it("should send a request of another ICD, read its replies, and remove the messages the task made", async () => {
    const pressure = createField("pressure");
    const status: icd.Message = {
      key: uuid.create(),
      name: "Status",
      payload: { format: "json", fields: [pressure] },
      replies: [],
    };
    const fault: icd.Message = {
      key: uuid.create(),
      name: "Fault",
      payload: { format: "json", fields: [] },
      replies: [],
    };
    // A text message, as each request is, that no endpoint sends.
    const note: icd.Message = {
      key: uuid.create(),
      name: "Note",
      payload: icd.payloadZ.parse({ format: "text", prefix: "NOTE" }),
      replies: [],
    };
    const request: icd.Message = {
      key: uuid.create(),
      name: "GET /status",
      payload: icd.payloadZ.parse({ format: "text" }),
      replies: [status.key, fault.key],
      http: icd.httpRequestZ.parse({ path: "/status" }),
    };
    // Commands of a write task, which a read must never poll.
    const put: icd.Message = {
      key: uuid.create(),
      name: "PUT /status",
      payload: icd.payloadZ.parse({ format: "text" }),
      replies: [status.key],
      http: icd.httpRequestZ.parse({ method: "PUT", path: "/status" }),
    };
    const command: icd.Message = {
      key: uuid.create(),
      name: "POST /valve",
      payload: icd.payloadZ.parse({ format: "text" }),
      replies: [],
      http: icd.httpRequestZ.parse({ method: "POST", path: "/valve" }),
    };
    const pump = await client.icds.create({
      name: uniqueName("pump"),
      messages: [request, status, fault, note, put, command],
    });
    const { draft } = await renderWithServer();
    await addEndpoint();
    const made = await waitFor(async () => {
      const [ep] = await retrieveEndpoints(draft.key);
      if (ep?.icd == null || ep.request == null) throw new Error("no endpoint yet");
      return ep;
    });
    const dialog = await searchMessageFormats("GET", pump.name, "requests");
    // Only a message with an HTTP request is a request, whatever its format.
    expect(dialog.queryByText(status.name)).toBeNull();
    expect(dialog.queryByText(note.name)).toBeNull();
    expect(dialog.queryByText(put.name)).toBeNull();
    expect(dialog.queryByText(command.name)).toBeNull();
    fireEvent.click(await dialog.findByText(request.name));
    await waitFor(async () => {
      const [ep] = await retrieveEndpoints(draft.key);
      expect(ep.icd).toBe(pump.key);
      expect(ep.request).toEqual({ message: request.key, bindings: [] });
      expect(ep.messages.map(({ message }) => message)).toEqual([
        status.key,
        fault.key,
      ]);
      expect(ep.messages[0].bindings.map(({ field }) => field)).toEqual([pressure.key]);
      expect((await retrieveICD(made)).messages).toEqual([]);
    });
    expect((await client.icds.retrieve(pump.key)).messages).toHaveLength(6);
  });

  it("should give an endpoint a copy of the request that a duplicate of it sends, once its path changes", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/a" });
    const { draft } = await renderWithServer([ep]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /\/a/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Duplicate" }));
    await waitFor(async () =>
      expect(await retrieveEndpoints(draft.key)).toHaveLength(2),
    );
    fireEvent.change(await screen.findByLabelText(/^Path/), {
      target: { value: "/b" },
    });
    await waitFor(async () => {
      const [first, copy] = await retrieveEndpoints(draft.key);
      expect(first.request?.message).toBe(ep.request?.message);
      expect(copy.request?.message).not.toBe(ep.request?.message);
      expect((await retrieveRequest(first)).http?.path).toBe("/a");
      const sent = await retrieveRequest(copy);
      expect(sent.name).toBe("GET /b");
      expect(sent.http?.path).toBe("/b");
      expect(sent.replies).toEqual([ep.messages[0].message]);
      expect((await retrieveRead(first)).name).toBe("GET /a response");
      expect(await client.icds.check(await retrieveICD(copy))).toEqual([]);
    });
  });

  it("should give a header value to the request that a duplicate sends, with no copy", async () => {
    const token = icd.httpParameterZ.parse({ name: "X-Token", location: "header" });
    const ep = await createEndpoint({ key: "ep1", path: "/a", parameters: [token] });
    const { draft } = await renderWithServer([ep]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /\/a/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Duplicate" }));
    await waitFor(async () =>
      expect(await retrieveEndpoints(draft.key)).toHaveLength(2),
    );
    await screen.findByRole("textbox", { name: "Value 1" });
    commitCell("Value 1", "abc");
    await waitFor(async () => {
      const [first, copy] = await retrieveEndpoints(draft.key);
      expect(copy.request?.bindings.map(({ field }) => field)).toEqual([token.key]);
      expect(copy.request?.message).toBe(ep.request?.message);
      expect(first.request?.bindings).toEqual([]);
    });
    expect((await retrieveICD(ep)).messages).toHaveLength(2);
  });

  it("should put a new request in the place and name of the request that the task made", async () => {
    const { draft } = await renderWithServer();
    await addEndpoint();
    const made = await waitFor(async () => {
      const [ep] = await retrieveEndpoints(draft.key);
      if (ep?.icd == null || ep.request == null) throw new Error("no endpoint yet");
      return ep;
    });
    await pickNewMessage("GET", "New request");
    await waitFor(async () => {
      const [ep] = await retrieveEndpoints(draft.key);
      expect(ep.request?.message).not.toBe(made.request?.message);
      const { messages } = await retrieveICD(ep);
      expect(messages.map(({ name }) => name)).toEqual(["GET", "GET response"]);
      expect(ep.request?.message).toBe(messages[0].key);
      expect(messages[0].replies).toEqual([messages[1].key]);
    });
  });

  it("should keep the request that the task made while another endpoint sends it", async () => {
    const status: icd.Message = {
      key: uuid.create(),
      name: "Status",
      payload: { format: "json", fields: [] },
      replies: [],
    };
    const request: icd.Message = {
      key: uuid.create(),
      name: "GET /status",
      payload: icd.payloadZ.parse({ format: "text" }),
      replies: [status.key],
      http: icd.httpRequestZ.parse({ path: "/status" }),
    };
    const pump = await client.icds.create({
      name: uniqueName("pump"),
      messages: [request, status],
    });
    const { draft } = await renderWithServer();
    await addEndpoint();
    const made = await waitFor(async () => {
      const [ep] = await retrieveEndpoints(draft.key);
      if (ep?.icd == null || ep.request == null) throw new Error("no endpoint yet");
      return ep;
    });
    const [item] = await screen.findAllByRole("treeitem", { name: /^GET/ });
    fireEvent.contextMenu(item);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Duplicate" }));
    await waitFor(async () =>
      expect(await retrieveEndpoints(draft.key)).toHaveLength(2),
    );
    const dialog = await searchMessageFormats("GET", pump.name, "requests");
    fireEvent.click(await dialog.findByText(request.name));
    await waitFor(async () => {
      const [first, copy] = await retrieveEndpoints(draft.key);
      expect(copy.request?.message).toBe(request.key);
      expect(first.request?.message).toBe(made.request?.message);
      const { messages } = await retrieveICD(first);
      expect(messages.map(({ name }) => name)).toEqual(["GET", "GET response"]);
    });
  });

  it("should keep the reads of each reply that an endpoint still reads when it picks another request of its ICD", async () => {
    const pressure = createField("pressure");
    const temperature = createField("temperature");
    const status: icd.Message = {
      key: uuid.create(),
      name: "Status",
      payload: { format: "json", fields: [pressure, temperature] },
      replies: [],
    };
    const fault: icd.Message = {
      key: uuid.create(),
      name: "Fault",
      payload: { format: "json", fields: [] },
      replies: [],
    };
    const createRequest = (method: xhttp.Method, replies: string[]): icd.Message => ({
      key: uuid.create(),
      name: `${method} /status`,
      payload: icd.payloadZ.parse({ format: "text" }),
      replies,
      http: icd.httpRequestZ.parse({ method, path: "/status" }),
    });
    const get = createRequest("GET", [status.key]);
    const post = createRequest("POST", [status.key, fault.key]);
    const pump = await client.icds.create({
      name: uniqueName("pump"),
      messages: [get, post, status, fault],
    });
    const ep: HTTP.Task.ReadEndpoint = {
      ...http.readEndpointZ.parse({ key: "ep1" }),
      icd: pump.key,
      request: { message: get.key, bindings: [] },
      messages: [
        icd.readMessageZ.parse({
          message: status.key,
          bindings: [icd.readBindingZ.parse({ field: pressure.key })],
        }),
      ],
    };
    const { draft } = await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/status/ }));
    const dialog = await searchMessageFormats(get.name, pump.name, "requests");
    fireEvent.click(await dialog.findByText(post.name));
    await waitFor(async () => {
      const [saved] = await retrieveEndpoints(draft.key);
      expect(saved.request?.message).toBe(post.key);
      expect(saved.messages.map(({ message }) => message)).toEqual([
        status.key,
        fault.key,
      ]);
      expect(saved.messages[0].bindings.map(({ field }) => field)).toEqual([
        pressure.key,
      ]);
    });
  });

  it("should show the Core's status of the request of an endpoint on its request field", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/a" });
    const { draft } = await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/a/ }));
    await findDialogTriggerByText("GET /a");
    const message = "The ICD holds no request with this key";
    await reportFieldErrors(client, draft.key, [
      { path: "endpoints.0.request.message", message },
    ]);
    expect(await screen.findByText(message)).toBeTruthy();
  });

  it("should name the ICD of an endpoint once, under its request", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/a" });
    const { name } = await retrieveICD(ep);
    await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/a/ }));
    await findDialogTriggerByText("GET /a response");
    await screen.findByRole("button", { name: `${name} · Used by 1 task` });
    expect(screen.getAllByRole("button", { name: /· Used by/ })).toHaveLength(1);
  });

  it("should add a message from the context menu of an endpoint", async () => {
    const { draft } = await renderWithServer([
      await createEndpoint({ key: "ep1", path: "/a" }),
    ]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /\/a/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Add message" }));
    await screen.findByRole("treeitem", { name: /^GET \/a response 2/ });
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0].messages).toHaveLength(2),
    );
  });

  it("should read a new message in a new ICD for an endpoint that reads none", async () => {
    const { draft } = await renderWithServer([
      http.readEndpointZ.parse({ key: "ep1" }),
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /New endpoint/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Add message" }));
    const [ep] = await waitFor(async () => {
      const endpoints = await retrieveEndpoints(draft.key);
      expect(endpoints[0].icd).toBeDefined();
      return endpoints;
    });
    const icdKey = ep.icd;
    assertDefined(icdKey, "the endpoint reads no ICD");
    const format = await client.icds.retrieve(icdKey);
    expect(format.name).toBe("HTTP read task");
    expect(format.messages.map(({ name }) => name)).toEqual(["GET", "GET response"]);
    expect(ep.request?.message).toBe(format.messages[0].key);
    expect(ep.messages).toEqual([{ message: format.messages[1].key, bindings: [] }]);
  });

  it("should add a field to the message of an endpoint and read it", async () => {
    const { draft } = await renderWithServer([
      await createEndpoint({ key: "ep1", path: "/data", fields: [createField("v")] }),
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
    await screen.findByDisplayValue("Field 2");
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0].messages[0].bindings).toHaveLength(
        2,
      ),
    );
  });

  it("should add a field to an endpoint whose message is binary", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/data" });
    const icdKey = ep.icd;
    assertDefined(icdKey, "the endpoint reads no ICD");
    const { draft } = await renderWithServer([ep]);
    await client.icds.dispatch(
      icdKey,
      icd.set({
        path: ["messages", ep.messages[0].message, "payload"],
        value: { format: "binary", fields: [] },
      }),
    );
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
    await screen.findByLabelText("Start bit");
    await waitFor(async () =>
      expect((await retrieveRead(ep)).payload.fields).toMatchObject([
        { kind: "unsigned", startBit: 0, bitLength: 8 },
      ]),
    );
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0].messages[0].bindings).toHaveLength(
        1,
      ),
    );
  });

  it("should mark an endpoint until its message has a field", async () => {
    await renderWithServer([await createEndpoint({ key: "ep1", path: "/data" })]);
    const item = await screen.findByRole("treeitem", { name: /\/data/ });
    await within(item).findByRole("img", { name: NO_FIELDS });
    fireEvent.click(item);
    fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
    await waitFor(() =>
      expect(within(item).queryByRole("img", { name: NO_FIELDS })).toBeNull(),
    );
  });

  it("should mark a later message with no fields and its endpoint", async () => {
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [createField("v")],
    });
    await addMessage(ep, "status", []);
    await renderWithServer([ep]);
    const message = await screen.findByRole("treeitem", { name: /^status/ });
    await within(message).findByRole("img", { name: NO_FIELDS });
    // The endpoint comes before the item of its first message, which shares its name.
    const [endpoint] = screen.getAllByRole("treeitem", { name: /GET \/data/ });
    within(endpoint).getByRole("img", { name: NO_FIELDS });
  });

  it("should read another message of the ICD of the endpoint as a reply of its request", async () => {
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [createField("temperature")],
    });
    const pressure = createField("pressure");
    const mode = createField("mode", "string");
    const message: icd.Message = {
      key: uuid.create(),
      name: uniqueName("status"),
      payload: { format: "json", fields: [pressure, mode] },
      replies: [],
    };
    await insertMessage(ep, message);
    const { name } = await retrieveICD(ep);
    const { draft } = await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    await pickMessageFormat("GET /data response", message.name, name);
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0]).toMatchObject({
        icd: ep.icd,
        messages: [
          {
            message: message.key,
            bindings: [
              { field: pressure.key, channel: 0 },
              { field: mode.key, channel: 0 },
            ],
          },
        ],
      }),
    );
    await waitFor(async () =>
      expect((await retrieveRequest(ep)).replies).toContain(message.key),
    );
    await screen.findByRole("treeitem", { name: /^pressure/ });
    await screen.findByRole("treeitem", { name: /^mode/ });
  });

  it("should list only the messages of the ICD of an endpoint that sends a request", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/data" });
    const term = uniqueName("status");
    const own: icd.Message = {
      key: uuid.create(),
      name: `${term} own`,
      payload: { format: "json", fields: [] },
      replies: [],
    };
    await insertMessage(ep, own);
    await client.icds.create({
      name: uniqueName("pump"),
      messages: [{ ...own, key: uuid.create(), name: `${term} other` }],
    });
    await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    // A search lists every message of each ICD that matches, so the reply of the
    // endpoint shows beside own, and the dialog never shows only matches. An endpoint
    // reads no request, so the field does not list the request of the endpoint.
    fireEvent.click(await findDialogTriggerByText("GET /data response"));
    const dialogs = await screen.findAllByRole("dialog");
    const dialog = within(dialogs[dialogs.length - 1]);
    fireEvent.change(await dialog.findByPlaceholderText("Search message formats..."), {
      target: { value: term },
    });
    await dialog.findByText(own.name);
    dialog.getByText("GET /data response");
    expect(dialog.queryByText(`${term} other`)).toBeNull();
    expect(dialog.queryByText("GET /data")).toBeNull();
  });

  it("should reveal the request body field when the method switches to POST", async () => {
    await renderWithServer();
    await addEndpoint();
    const post = await screen.findByRole("button", { name: "POST" });
    expect(screen.queryByLabelText(/^Body/)).toBeNull();
    fireEvent.click(post);
    await screen.findByLabelText(/^Body/);
    fireEvent.click(screen.getByRole("button", { name: "GET" }));
    await waitFor(() => expect(screen.queryByLabelText(/^Body/)).toBeNull());
  });

  it("should disable and enable an endpoint through the context menu", async () => {
    const { draft } = await renderWithServer([
      await createEndpoint({ key: "ep1", path: "/data", fields: [createField("v")] }),
    ]);
    const item = () => screen.findByRole("treeitem", { name: /\/data/ });
    fireEvent.contextMenu(await item());
    fireEvent.click(await screen.findByText("Disable"));
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0].disabled).toBe(true),
    );
    fireEvent.contextMenu(await item());
    fireEvent.click(await screen.findByText("Enable"));
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0].disabled).toBe(false),
    );
  });

  it("should remove an endpoint through the context menu", async () => {
    const { draft } = await renderWithServer([
      await createEndpoint({ key: "ep1", path: "/a" }),
      await createEndpoint({ key: "ep2", path: "/b" }),
    ]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /\/a/ }));
    fireEvent.click(await screen.findByText("Remove"));
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key)).map(({ key }) => key)).toEqual([
        "ep2",
      ]),
    );
  });

  it("should offer Reload Console from the endpoint context menu", async () => {
    await renderWithServer([await createEndpoint({ key: "ep1", path: "/api/v1" })]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /\/api\/v1/ }));
    expect(await screen.findByText("Reload Console")).toBeTruthy();
  });

  it("should toggle the NaN fill switch", async () => {
    await renderRead();
    const toggle = getLabeledInput("NaN fill");
    expect(toggle.checked).toBe(false);
    fireEvent.click(toggle);
    expect(toggle.checked).toBe(true);
  });

  it("should tare a float field from its button while the task runs", async () => {
    const float = await client.channels.create({
      name: uniqueName("tare"),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [createField("value")],
    });
    ep.messages[0].bindings[0].channel = float.key;
    const httpServer = await createHTTPServer(client);
    const draft = await createDraft(client, createReadConfig(httpServer.key, [ep]));
    await reportTaskRunning(client, draft);
    const args = await awaitTare(client, draft.key, async () => {
      const { container } = await renderRead({ client, taskKey: draft.key });
      fireEvent.click(await findIconButton(container, "tare"));
    });
    expect(args).toEqual({ keys: [float.key] });
  });

  it("should open each endpoint of a saved task with the fields it reads", async () => {
    await renderWithServer([
      await createEndpoint({
        key: "ep1",
        path: "/plant",
        fields: [createField("temperature"), createField("pressure")],
      }),
      await createEndpoint({
        key: "ep2",
        path: "/status",
        fields: [createField("mode")],
      }),
    ]);
    await screen.findByRole("treeitem", { name: /\/plant/ });
    await screen.findByRole("treeitem", { name: /\/status/ });
    const tree = screen.getByRole("tree");
    for (const name of ["temperature", "pressure", "mode"])
      expect(within(tree).getByText(name)).toBeTruthy();
  });

  it("should read a field again with the channel that the server stores for it", async () => {
    const ch = await createIndexed("temperature");
    const temperature = createField("temperature");
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [temperature],
    });
    const { draft } = await renderWithServer([ep], [storedRead(ch, "/temperature")]);
    const bindings = async () =>
      (await retrieveEndpoints(draft.key))[0].messages[0].bindings;
    await readAgain("temperature", bindings);
    await waitFor(async () =>
      expect(await bindings()).toEqual([{ field: temperature.key, channel: ch.key }]),
    );
  });

  it("should show the message formats 480px wide and cut a long name", async () => {
    const { width, height } = server.config.browser.viewport;
    onTestFinished(async () => await page.viewport(width, height));
    await page.viewport(1280, 800);
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [createField("v")],
    });
    const place = "the main feed pump on the north skid of plant 2";
    const long = `${uniqueName("status")} of ${place}`;
    await insertMessage(ep, {
      key: uuid.create(),
      name: long,
      payload: { format: "json", fields: [createField("pressure")] },
      replies: [],
    });
    const { name: icdName } = await retrieveICD(ep);
    await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    const dialog = await searchMessageFormats("GET /data response", icdName);
    const name = await dialog.findByText(long);
    const box = screen.getAllByRole("dialog").at(-1)?.getBoundingClientRect();
    expect(box?.width).toBeGreaterThanOrEqual(480);
    expect(getComputedStyle(name).whiteSpace).toBe("nowrap");
    expect(name.scrollWidth).toBeGreaterThan(name.clientWidth);
  });

  it("should read a new message in the ICD of the endpoint", async () => {
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [createField("temperature")],
    });
    const icdKey = ep.icd;
    assertDefined(icdKey, "the endpoint reads no ICD");
    const { draft } = await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    await pickNewMessage("GET /data response", "New JSON message");
    await waitFor(async () => {
      const [read] = await retrieveEndpoints(draft.key);
      const { messages } = await client.icds.retrieve({ key: icdKey });
      expect(messages).toHaveLength(3);
      expect(messages[2].payload).toEqual({ format: "json", fields: [] });
      expect(read.messages).toMatchObject([{ message: messages[2].key, bindings: [] }]);
      expect(messages[0].replies).toContain(messages[2].key);
    });
  });

  it("should keep the stored channel of a pointer when the message format changes", async () => {
    const ch = await createIndexed("temperature");
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [createField("temperature")],
    });
    const next = createField("temperature");
    const message: icd.Message = {
      key: uuid.create(),
      name: uniqueName("status"),
      payload: { format: "json", fields: [next] },
      replies: [],
    };
    await insertMessage(ep, message);
    const { name: icdName } = await retrieveICD(ep);
    const { draft } = await renderWithServer([ep], [storedRead(ch, "/temperature")]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    await pickMessageFormat("GET /data response", message.name, icdName);
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0].messages).toEqual([
        {
          message: message.key,
          bindings: [{ field: next.key, channel: ch.key }],
        },
      ]),
    );
  });

  it("should not reuse a stored channel that another endpoint reads", async () => {
    const ch = await createIndexed("temperature");
    const temperature = createField("temperature");
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [temperature],
    });
    const other = await createEndpoint({
      key: "ep2",
      path: "/other",
      fields: [createField("reading")],
    });
    other.messages[0].bindings[0].channel = ch.key;
    const { draft } = await renderWithServer(
      [ep, other],
      [storedRead(ch, "/temperature")],
    );
    const bindings = async () =>
      (await retrieveEndpoints(draft.key))[0].messages[0].bindings;
    await readAgain("temperature", bindings);
    await waitFor(async () =>
      expect(await bindings()).toEqual([{ field: temperature.key, channel: 0 }]),
    );
  });

  it("should not reuse a stored channel of another endpoint with the same path", async () => {
    const ch = await createIndexed("temperature");
    const other = await createEndpoint({
      key: "ep1",
      method: "POST",
      path: "/query",
      disabled: true,
      fields: [
        icd.jsonFieldZ.parse({
          name: "reading",
          pointer: "/temperature",
          type: "float",
        }),
      ],
    });
    other.messages[0].bindings[0].channel = ch.key;
    const temperature = createField("temperature");
    const ep = await createEndpoint({
      key: "ep2",
      method: "POST",
      path: "/query",
      fields: [temperature],
    });
    const { draft } = await renderWithServer(
      [other, ep],
      [storedRead(ch, "/temperature", "/query", "POST")],
    );
    const bindings = async () =>
      (await retrieveEndpoints(draft.key))[1].messages[0].bindings;
    await readAgain("temperature", bindings);
    await waitFor(async () =>
      expect(await bindings()).toEqual([{ field: temperature.key, channel: 0 }]),
    );
  });

  it("should keep the channel of the first endpoint that reads a path and message", async () => {
    const temperature = createField("temperature");
    const first = await createEndpoint({
      key: "ep1",
      method: "POST",
      path: "/query",
      fields: [temperature],
    });
    const later: HTTP.Task.ReadEndpoint = {
      ...http.readEndpointZ.parse({ key: "ep2" }),
      icd: first.icd,
      request: first.request,
      messages: [
        icd.readMessageZ.parse({
          message: first.messages[0].message,
          bindings: [icd.readBindingZ.parse({ field: temperature.key })],
        }),
      ],
    };
    const { container, draft, httpServer } = await renderWithServer([first, later]);
    await screen.findAllByRole("treeitem", { name: /\/query/ });
    const created = await deploy(container, draft.key);
    const [kept, other] = created.config.endpoints.map(
      ({ messages }) => messages[0].bindings[0].channel,
    );
    expect(kept).not.toBe(other);
    const reads = await retrieveReads(httpServer.key);
    expect(reads.map(({ channel }) => channel)).toEqual([kept]);
    const channelOf = async () =>
      (await retrieveEndpoints(draft.key))[0].messages[0].bindings[0]?.channel;
    const [item] = await screen.findAllByRole("treeitem", { name: /^temperature/ });
    fireEvent.click(item);
    const box = await within(item).findByRole<HTMLInputElement>("checkbox", {
      name: "Read temperature",
    });
    await waitFor(() => expect(box.disabled).toBe(false));
    fireEvent.click(box);
    await waitFor(async () => expect(await channelOf()).toBeUndefined());
    fireEvent.click(box);
    await waitFor(async () => expect(await channelOf()).toBe(kept));
  });

  it("should not reuse a stored channel that the field does not convert to", async () => {
    const ch = await createIndexed("mode");
    const mode = createField("mode", "string");
    const ep = await createEndpoint({ key: "ep1", path: "/data", fields: [mode] });
    const { draft } = await renderWithServer([ep], [storedRead(ch, "/mode")]);
    const bindings = async () =>
      (await retrieveEndpoints(draft.key))[0].messages[0].bindings;
    await readAgain("mode", bindings);
    await waitFor(async () =>
      expect(await bindings()).toEqual([{ field: mode.key, channel: 0 }]),
    );
  });

  it("should wait for the data types of the stored channels before it binds", async () => {
    const ch = await createIndexed("temperature");
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [createField("temperature")],
    });
    // A new client has no channels cached, so the form fetches the stored one.
    const viewer = createTestClient();
    await viewer.connect();
    const { release } = holdRequests(viewer, "/channel/retrieve");
    await renderWithServer([ep], [storedRead(ch, "/temperature")], viewer);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    const addField = await screen.findByRole("button", { name: "Add field" });
    const format = await findDialogTriggerByText("GET /data response");
    const read = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: "Read temperature",
    });
    expect(addField.getAttribute("aria-disabled")).toBe("true");
    expect(format.getAttribute("aria-disabled")).toBe("true");
    expect(read.disabled).toBe(true);
    release();
    await waitFor(() => {
      expect(addField.getAttribute("aria-disabled")).toBeNull();
      expect(format.getAttribute("aria-disabled")).toBeNull();
      expect(read.disabled).toBe(false);
    });
  });
  it("should create and bind the channel of each field on deploy", async () => {
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [createField("v")],
    });
    const { container, draft, httpServer } = await renderWithServer([ep]);
    await screen.findByRole("treeitem", { name: /\/data/ });
    const created = await deploy(container, draft.key);
    const [{ messages }] = created.config.endpoints;
    const [binding] = messages[0].bindings;
    expect(binding.channel).not.toBe(0);
    const ch = await client.channels.retrieve(binding.channel);
    expect(ch.name).toBe(`${channel.escapeInvalidName(httpServer.name)}_data_v`);
    expect(await retrieveReads(httpServer.key)).toEqual([storedRead(ch, "/v")]);
  });

  it("should give the old time field a data channel with no index when it reads again", async () => {
    const createTime = (name: string) =>
      icd.jsonFieldZ.parse({
        name,
        pointer: `/${name}`,
        type: "timestamp",
        timeFormat: "unix_ms",
      });
    const sent = createTime("sent_at");
    const logged = createTime("logged_at");
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [createField("temperature"), sent, logged],
    });
    const { container, draft, httpServer } = await renderWithServer([ep]);
    const retrieveMessage = async () =>
      (await retrieveEndpoints(draft.key))[0].messages[0];
    const retrieveChannel = async (field: string) => {
      const { bindings } = await retrieveMessage();
      const key = bindings.find((b) => b.field === field)?.channel ?? 0;
      return await client.channels.retrieve(key);
    };
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Payload value" }));
    await waitFor(async () => expect((await retrieveMessage()).time).toBe(sent.key));
    await deploy(container, draft.key);
    fireEvent.click(await findDialogTriggerByText("sent_at"));
    const dialogs = await screen.findAllByRole("dialog");
    fireEvent.click(within(dialogs[dialogs.length - 1]).getByText("logged_at"));
    await waitFor(async () => expect((await retrieveMessage()).time).toBe(logged.key));
    await deploy(container, draft.key);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Read sent_at" }));
    await waitFor(async () =>
      expect((await retrieveMessage()).bindings).toContainEqual(
        expect.objectContaining({ field: sent.key }),
      ),
    );
    await deploy(container, draft.key);
    const read = await retrieveChannel(sent.key);
    expect([read.isIndex, read.index]).toEqual([false, 0]);
    const reads = await retrieveReads(httpServer.key);
    const held = await client.channels.retrieve(reads.map((r) => r.channel));
    expect(held.every((c) => c.index === 0)).toBe(true);
    fireEvent.click(await screen.findByRole("button", { name: "Request time" }));
    await waitFor(async () => expect((await retrieveMessage()).time).toBeUndefined());
    await deploy(container, draft.key);
    expect((await retrieveChannel(sent.key)).key).toBe(read.key);
  });

  it("should name the channels of a later message after the endpoint and store them on the server", async () => {
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [createField("v")],
    });
    await addMessage(ep, "status", [createField("w")]);
    const { container, draft, httpServer } = await renderWithServer([ep]);
    await screen.findAllByRole("treeitem", { name: /\/data/ });
    const created = await deploy(container, draft.key);
    const [, later] = created.config.endpoints[0].messages;
    const ch = await client.channels.retrieve(later.bindings[0].channel);
    expect(ch.name).toBe(`${channel.escapeInvalidName(httpServer.name)}_data_w`);
    expect(await retrieveReads(httpServer.key)).toContainEqual(storedRead(ch, "/w"));
  });
  it("should add the kind of a later message to a channel name that another message takes", async () => {
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [createField("v")],
    });
    await addMessage(ep, "code", [createField("code"), createField("v")], {
      type: "present",
      pointer: "/code",
    });
    const { container, draft, httpServer } = await renderWithServer([ep]);
    await screen.findAllByRole("treeitem", { name: /\/data/ });
    const created = await deploy(container, draft.key);
    const [first, later] = created.config.endpoints[0].messages;
    const names = await client.channels.retrieve(
      [...first.bindings, ...later.bindings].map(({ channel }) => channel),
    );
    const prefix = `${channel.escapeInvalidName(httpServer.name)}_data`;
    expect(names.map(({ name }) => name)).toEqual([
      `${prefix}_v`,
      `${prefix}_code`,
      `${prefix}_code_v`,
    ]);
  });

  it("should preview a numbered name for a new channel of a text field whose name is taken", async () => {
    const level = createField("level");
    const ep = await createEndpoint({ path: "/data", fields: [level] });
    assertDefined(ep.icd, "the endpoint reads no ICD");
    await client.icds.dispatch(
      ep.icd,
      icd.set({
        path: ["messages", ep.messages[0].message, "payload"],
        value: icd.textPayloadZ.parse({
          format: "text",
          fields: [
            icd.textFieldZ.parse({
              key: level.key,
              name: "level",
              encoding: "delimited",
              position: 1,
            }),
          ],
        }),
      }),
    );
    const httpServer = await createHTTPServer(client);
    await client.channels.create({
      name: `${httpServer.name}_data_level`,
      dataType: DataType.FLOAT64,
      virtual: true,
    });
    const draft = await createDraft(client, createReadConfig(httpServer.key, [ep]));
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await screen.findByRole("treeitem", { name: /^level/ }));
    await screen.findByDisplayValue(`${httpServer.name}_data_level_2`);
  });

  it("should deploy a new channel for a field whose stored channel a disabled endpoint binds", async () => {
    const ch = await createIndexed("temperature");
    const other = await createEndpoint({
      key: "ep1",
      method: "POST",
      path: "/query",
      disabled: true,
      fields: [createField("temperature")],
    });
    other.messages[0].bindings[0].channel = ch.key;
    const ep = await createEndpoint({
      key: "ep2",
      method: "POST",
      path: "/query",
      fields: [createField("temperature")],
    });
    const { container, draft, httpServer } = await renderWithServer(
      [other, ep],
      [storedRead(ch, "/temperature", "/query", "POST")],
    );
    await screen.findAllByRole("treeitem", { name: /\/query/ });
    const created = await deploy(container, draft.key);
    const bound = created.config.endpoints[1].messages[0].bindings[0].channel;
    expect(bound).not.toBe(0);
    expect(bound).not.toBe(ch.key);
    const reads = await retrieveReads(httpServer.key);
    expect(reads.map(({ channel }) => channel)).toEqual([bound]);
  });
  it("should keep the channels of an earlier message when a later one fails", async () => {
    const kept = await createIndexed("kept");
    const original = client.channels.create.bind(client.channels);
    // A new channel of the later message fails.
    const create = vi
      .spyOn(client.channels, "create")
      .mockImplementation(async (channels, options) => {
        if (array.toArray(channels).some(({ name }) => name.endsWith("_w")))
          throw new Error("connection lost");
        return await original(channels, options);
      });
    onTestFinished(() => create.mockRestore());
    const u = createField("u");
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      fields: [u, createField("v")],
    });
    ep.messages[0].bindings[0].channel = kept.key;
    const z = createField("z");
    await addMessage(ep, "failing", [z, createField("w")]);
    const { container, httpServer } = await renderWithServer(
      [ep],
      [storedRead(kept, "/u")],
    );
    await screen.findAllByRole("treeitem", { name: /\/data/ });
    await clickDeploy(container);
    const v = await waitFor(async () => {
      const read = (await retrieveReads(httpServer.key)).find(
        ({ pointer }) => pointer === "/v",
      );
      expect(read?.channel).toBeGreaterThan(0);
      return read?.channel ?? 0;
    });
    const ch = await client.channels.retrieve(v);
    expect(ch.name).toBe(`${channel.escapeInvalidName(httpServer.name)}_data_v`);
  });

  it("should name an endpoint with an empty path as a new endpoint when its message is gone", async () => {
    const ep = await createEndpoint({ key: "ep1", fields: [createField("v")] });
    assertDefined(ep.icd, "the endpoint reads no ICD");
    const httpServer = await createHTTPServer(client);
    const draft = await createDraft(client, createReadConfig(httpServer.key, [ep]));
    await client.icds.dispatch(
      ep.icd,
      icd.remove({ path: ["messages"], key: ep.messages[0].message }),
    );
    const statuses: Status.NotificationSpec[] = [];
    const { container } = await renderRead({
      taskKey: draft.key,
      onStatuses: (next) => {
        statuses.length = 0;
        statuses.push(...next);
      },
    });
    await screen.findByRole("treeitem", { name: /New endpoint/ });
    await clickDeploy(container);
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          message: "Failed to start task",
          description: "The message of new GET endpoint is missing",
        }),
      ),
    );
  });

  it.each(["3", "7"])(
    "should name the endpoint with unit %s in a deploy status by the path that its path parameter fills",
    async (value) => {
      const unit = icd.httpParameterZ.parse({ name: "unit", location: "path" });
      const bind = (v: string): icd.WriteBinding[] => [
        { type: "value", field: unit.key, value: { type: "string", value: v } },
      ];
      const three = await createEndpoint({
        key: "ep1",
        path: "/units/{unit}/readings",
        parameters: [unit],
        values: bind("3"),
        fields: [createField("v")],
        disabled: value !== "3",
      });
      assertDefined(three.icd, "the endpoint reads no ICD");
      assertDefined(three.request, "the endpoint sends no request");
      const seven = {
        ...three,
        key: "ep2",
        disabled: value !== "7",
        request: { ...three.request, bindings: bind("7") },
      };
      const httpServer = await createHTTPServer(client);
      const draft = await createDraft(
        client,
        createReadConfig(httpServer.key, [three, seven]),
      );
      await client.icds.dispatch(
        three.icd,
        icd.remove({ path: ["messages"], key: three.messages[0].message }),
      );
      const statuses: Status.NotificationSpec[] = [];
      const { container } = await renderRead({
        taskKey: draft.key,
        onStatuses: (next) => {
          statuses.length = 0;
          statuses.push(...next);
        },
      });
      await screen.findByRole("treeitem", { name: /\/units\/7\/readings/ });
      await clickDeploy(container);
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({
            message: "Failed to start task",
            description: `The message of endpoint GET /units/${value}/readings is missing`,
          }),
        ),
      );
    },
  );

  it("should skip a disabled endpoint on deploy", async () => {
    const ep = await createEndpoint({
      key: "ep1",
      path: "/data",
      disabled: true,
      fields: [createField("v")],
    });
    const { container, draft } = await renderWithServer([ep]);
    await screen.findByRole("treeitem", { name: /\/data/ });
    const created = await deploy(container, draft.key);
    expect(created.config.endpoints[0].messages[0].bindings[0].channel).toBe(0);
  });

  it("should drop a request body left over from POST when the method switches to GET", async () => {
    const switched = await createEndpoint({
      key: "ep1",
      path: "/switched",
      method: "POST",
      body: '{"query": "latest"}',
      fields: [createField("temperature")],
    });
    const kept = await createEndpoint({
      key: "ep2",
      path: "/kept",
      method: "POST",
      body: '{"query": "kept"}',
      fields: [createField("pressure")],
    });
    await renderWithServer([switched, kept]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/switched/ }));
    await screen.findByDisplayValue('{"query":"latest"}');
    fireEvent.click(screen.getByRole("button", { name: "GET" }));
    await waitFor(() =>
      expect(screen.queryByDisplayValue('{"query":"latest"}')).toBeNull(),
    );
    await waitFor(async () =>
      expect((await retrieveRequest(switched)).payload.fields).toEqual([]),
    );
    expect((await retrieveRequest(kept)).payload.fields).toMatchObject([
      { pointer: "/query", default: "kept" },
    ]);
  });

  it("should make a typed query parameter an open parameter of the request and bind its value", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/data" });
    const { draft } = await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Add parameter" }));
    commitCell("Parameter 1", "limit");
    commitCell("Value 1", "10");
    await waitFor(async () => {
      const [parameter] = (await retrieveRequest(ep)).http?.parameters ?? [];
      expect(parameter).toMatchObject({ name: "limit", location: "query" });
      expect(parameter.default).toBeUndefined();
      const [saved] = await retrieveEndpoints(draft.key);
      expect(saved.request?.bindings).toEqual([
        { type: "value", field: parameter.key, value: { type: "string", value: "10" } },
      ]);
    });
  });

  it("should save a second task that sends a request whose header another task typed", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/data" });
    const { httpServer } = await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Add header" }));
    commitCell("Name 1", "X-Key");
    commitCell("Value 1", "abc");
    await waitFor(async () => {
      const [parameter] = (await retrieveRequest(ep)).http?.parameters ?? [];
      expect(parameter).toMatchObject({ name: "X-Key", location: "header" });
      expect(parameter.default).toBeUndefined();
    });
    const other = await createDraft(
      client,
      createReadConfig(httpServer.key, [{ ...ep, key: "ep2" }]),
    );
    const [saved] = await retrieveEndpoints(other.key);
    expect(saved.request).toEqual({ message: ep.request?.message, bindings: [] });
  });

  it("should not mark a header with no value and no default", async () => {
    const token = icd.httpParameterZ.parse({ name: "X-Token", location: "header" });
    await renderWithServer([
      await createEndpoint({ key: "ep1", path: "/data", parameters: [token] }),
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    const value = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Value 1",
    });
    expect(value.placeholder).toBe("Not sent");
    expect(screen.queryByText(ICD.needsValue("X-Token"))).toBeNull();
  });

  it("should show that a query parameter sends an empty value that the endpoint binds", async () => {
    const flag = icd.httpParameterZ.parse({ name: "flag", location: "query" });
    await renderWithServer([
      await createEndpoint({
        key: "ep1",
        path: "/data",
        parameters: [flag],
        values: [
          { type: "value", field: flag.key, value: { type: "string", value: "" } },
        ],
      }),
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    const value = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Value 1",
    });
    expect(value.value).toBe("");
    expect(value.placeholder).toBe("Empty");
  });

  it("should keep an empty query value that the endpoint binds when another query value changes", async () => {
    const page = icd.httpParameterZ.parse({ name: "page", location: "query" });
    const flag = icd.httpParameterZ.parse({ name: "flag", location: "query" });
    const bind = (field: string, value: string): icd.WriteBinding => ({
      type: "value",
      field,
      value: { type: "string", value },
    });
    const { draft } = await renderWithServer([
      await createEndpoint({
        key: "ep1",
        path: "/data",
        parameters: [page, flag],
        values: [bind(page.key, "1"), bind(flag.key, "")],
      }),
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    const value = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Value 2",
    });
    expect(value.placeholder).toBe("Empty");
    commitCell("Value 1", "2");
    await waitFor(async () => {
      const [saved] = await retrieveEndpoints(draft.key);
      expect(saved.request?.bindings).toEqual([
        bind(page.key, "2"),
        bind(flag.key, ""),
      ]);
    });
    expect(
      screen.getByRole<HTMLInputElement>("textbox", { name: "Value 2" }).placeholder,
    ).toBe("Empty");
  });

  /**
   * Opens an endpoint at /{site}/units/{unit}, where site has the default north and
   * the endpoint binds the required unit to 3.
   */
  const openSiteAndUnit = async () => {
    const site = icd.httpParameterZ.parse({
      name: "site",
      location: "path",
      default: "north",
    });
    const unit = icd.httpParameterZ.parse({ name: "unit", location: "path" });
    await renderWithServer([
      await createEndpoint({
        key: "ep1",
        path: "/{site}/units/{unit}",
        parameters: [site, unit],
        values: [
          { type: "value", field: unit.key, value: { type: "string", value: "3" } },
        ],
      }),
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/north\/units\/3/ }));
  };

  it("should show the default of a path parameter as its placeholder, and no placeholder for a required one", async () => {
    await openSiteAndUnit();
    const required = await screen.findByLabelText<HTMLInputElement>(/^unit/);
    expect(required.value).toBe("3");
    expect(required.placeholder).toBe("");
    expect(screen.getByLabelText<HTMLInputElement>(/^site/).placeholder).toBe("north");
  });

  it("should mark the label of a path parameter with no default as required, and not one with a default", async () => {
    await openSiteAndUnit();
    expect(await screen.findByRole("textbox", { name: "unit *" })).toBeTruthy();
    expect(screen.getByRole("textbox", { name: "site" })).toBeTruthy();
    expect(screen.queryByRole("textbox", { name: "site *" })).toBeNull();
  });

  it("should show the default of a header while the endpoint gives it no value", async () => {
    const accept = icd.httpParameterZ.parse({
      name: "Accept",
      location: "header",
      default: "text/csv",
    });
    await renderWithServer([
      await createEndpoint({ key: "ep1", path: "/data", parameters: [accept] }),
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    const value = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Value 1",
    });
    expect(value.value).toBe("");
    expect(value.placeholder).toBe("text/csv");
  });

  it("should name each endpoint that sends one request by the path that its path parameter fills", async () => {
    const unit = icd.httpParameterZ.parse({ name: "unit", location: "path" });
    const bind = (value: string): icd.WriteBinding[] => [
      { type: "value", field: unit.key, value: { type: "string", value } },
    ];
    const first = await createEndpoint({
      key: "ep1",
      path: "/units/{unit}/readings",
      parameters: [unit],
      values: bind("3"),
    });
    assertDefined(first.request, "the endpoint sends no request");
    const second = {
      ...first,
      key: "ep2",
      request: { ...first.request, bindings: bind("7") },
    };
    await renderWithServer([first, second]);
    expect(
      await screen.findByRole("treeitem", { name: /\/units\/3\/readings/ }),
    ).toBeTruthy();
    fireEvent.click(screen.getByRole("treeitem", { name: /\/units\/7\/readings/ }));
    expect(await screen.findAllByText("/units/7/readings")).toHaveLength(2);
    expect(screen.queryByText("/units/{unit}/readings")).toBeNull();
    fireEvent.change(await screen.findByLabelText(/^unit/), { target: { value: "9" } });
    expect(await screen.findAllByText("/units/9/readings")).toHaveLength(2);
    expect(screen.queryByText("/units/7/readings")).toBeNull();
    expect(screen.getByText("/units/3/readings")).toBeTruthy();
  });

  it("should name an endpoint whose path parameter has no value and no default with the name of the parameter", async () => {
    const unit = icd.httpParameterZ.parse({ name: "unit", location: "path" });
    await renderWithServer([
      await createEndpoint({
        key: "ep1",
        path: "/units/{unit}/readings",
        parameters: [unit],
        disabled: true,
      }),
    ]);
    expect(
      await screen.findByRole("treeitem", { name: /\/units\/\{unit\}\/readings/ }),
    ).toBeTruthy();
  });

  it("should store the reads of an endpoint at the path that its path parameter fills", async () => {
    const unit = icd.httpParameterZ.parse({ name: "unit", location: "path" });
    const ep = await createEndpoint({
      key: "ep1",
      path: "/units/{unit}",
      parameters: [unit],
      values: [
        { type: "value", field: unit.key, value: { type: "string", value: "pump 1" } },
      ],
      fields: [createField("v")],
    });
    const { container, draft, httpServer } = await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/units/ }));
    expect((await screen.findByLabelText<HTMLInputElement>(/^unit/)).value).toBe(
      "pump 1",
    );
    const created = await deploy(container, draft.key);
    const ch = await client.channels.retrieve(
      created.config.endpoints[0].messages[0].bindings[0].channel,
    );
    expect(await retrieveReads(httpServer.key)).toEqual([
      storedRead(ch, "/v", "/units/pump%201"),
    ]);
  });
});

/** A response with a timestamp, a number, and a string. */
const RESPONSE: icd.ShapesResponse = {
  samples: [
    {
      format: "json",
      payload: '{"time": 1700000000000000000, "temp": 21.5, "state": "ON"}',
      truncated: false,
    },
  ],
  shapes: [
    {
      sources: [],
      containers: [],
      count: 1,
      index: "/time",
      fields: [
        {
          pointer: "/time",
          type: "number",
          kind: "timestamp",
          timeFormat: "unix_ns",
          sample: "1700000000000000000",
          enumLabels: [],
          optional: false,
          constant: true,
        },
        {
          pointer: "/temp",
          type: "number",
          kind: "float",
          sample: "21.5",
          enumLabels: [],
          optional: false,
          constant: true,
        },
        {
          pointer: "/state",
          type: "string",
          kind: "string",
          sample: '"ON"',
          enumLabels: [],
          optional: false,
          constant: true,
        },
      ],
    },
  ],
};

/** A response with one number, for a second request. */
const RATE_RESPONSE: icd.ShapesResponse = {
  samples: [{ format: "json", payload: '{"rate": 10}', truncated: false }],
  shapes: [
    {
      sources: [],
      containers: [],
      count: 1,
      fields: [
        {
          pointer: "/rate",
          type: "number",
          kind: "float",
          sample: "10",
          enumLabels: [],
          optional: false,
          constant: true,
        },
      ],
    },
  ],
};

/** Renders the task on a server of a rack that runs an HTTP scan task. */
const renderScanned = async (endpoints: HTTP.Task.ReadEndpoint[]) => {
  const rack = await createRunningRack(client, "http");
  const scan = await rack.createTask({
    name: uniqueName("http_scan"),
    type: HTTP.Device.SCAN_TYPE,
    config: {},
  });
  const httpServer = await createHTTPServer(client, { rack: rack.key });
  const draft = await createDraft(client, createReadConfig(httpServer.key, endpoints));
  const rendered = await renderRead({ taskKey: draft.key });
  return { ...rendered, httpServer, draft, scan };
};

/**
 * Opens Add data from the details of the endpoint at path, and answers its sample of
 * the endpoint as a Driver does.
 * @returns the dialog and the sample command.
 */
const openAddData = async (
  scan: task.Task,
  path: string,
  answer: Parameters<typeof answerNextCommand>[2] = { data: RESPONSE },
) => {
  fireEvent.click(await screen.findByRole("treeitem", { name: new RegExp(path) }));
  const { answered } = await answerNextCommand(client, scan, {
    ...answer,
    type: HTTP.Device.SAMPLE_COMMAND_TYPE,
  });
  fireEvent.click(await findDetailsButton("Add data"));
  const dialog = within(await screen.findByRole("dialog"));
  return { dialog, command: await answered };
};

/**
 * Selects the endpoint at path in the Add data dialog, and answers its sample as a
 * Driver does, with data.
 * @returns the sample command.
 */
const selectSource = async (
  dialog: ReturnType<typeof within>,
  scan: task.Task,
  path: string,
  data: icd.ShapesResponse = RESPONSE,
): Promise<task.Command> => {
  const { answered } = await answerNextCommand(client, scan, {
    data,
    type: HTTP.Device.SAMPLE_COMMAND_TYPE,
  });
  fireEvent.click(dialog.getByRole("treeitem", { name: new RegExp(path) }));
  return await answered;
};

/** @returns the item of a value of the response in the Add data dialog. */
const findValue = async (dialog: ReturnType<typeof within>, pointer: string) => {
  const box = await dialog.findByRole("checkbox", { name: `Record ${pointer}` });
  const item: HTMLElement | null = box.closest('[role="option"]');
  assertDefined(item);
  return within(item);
};

/** @returns the JSON fields of the first message that ep reads. */
const retrieveFields = async (ep: HTTP.Task.ReadEndpoint): Promise<icd.JSONField[]> => {
  const { payload } = await retrieveRead(ep);
  return payload.format === "json" ? payload.fields : [];
};

describe("Add data", () => {
  it("should send the request of the endpoint to the server", async () => {
    const limit = icd.httpParameterZ.parse({ name: "limit", location: "query" });
    const values: icd.WriteBinding[] = [
      { type: "value", field: limit.key, value: { type: "string", value: "10" } },
    ];
    const ep = await createEndpoint({
      key: "ep1",
      path: "/status",
      parameters: [limit],
      values,
    });
    const { scan, httpServer } = await renderScanned([ep]);
    const { command } = await openAddData(scan, "/status");
    expect(command.args).toMatchObject({
      server: httpServer.key,
      message: {
        key: ep.request?.message,
        http: { method: "GET", path: "/status", parameters: [limit] },
      },
      request: { message: ep.request?.message, bindings: values },
    });
  });

  it("should add the picked values to the message of the endpoint, timed by the timestamp", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/status" });
    const { scan, draft } = await renderScanned([ep]);
    const { dialog } = await openAddData(scan, "/status");
    const time = await findValue(dialog, "/time");
    time.getByText("Time");
    fireEvent.click(dialog.getByRole("checkbox", { name: "Record /temp" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    const fields = await waitFor(async () => {
      const held = await retrieveFields(ep);
      expect(held).toMatchObject([
        { pointer: "/time", type: "timestamp", timeFormat: "unix_ns" },
        { pointer: "/temp", type: "float" },
      ]);
      return held;
    });
    await waitFor(async () => {
      const [{ messages }] = await retrieveEndpoints(draft.key);
      expect(messages[0].time).toBe(fields[0].key);
      expect(messages[0].bindings.map(({ field }) => field)).toEqual([fields[1].key]);
    });
  });

  it("should add a string value as a string field", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/status" });
    const { scan } = await renderScanned([ep]);
    const { dialog } = await openAddData(scan, "/status");
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Record /state" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(async () =>
      expect(await retrieveFields(ep)).toMatchObject([
        { pointer: "/time" },
        { pointer: "/state", type: "string" },
      ]),
    );
  });

  it("should lock a value that the endpoint reads and add no time to it", async () => {
    const ep = await createEndpoint({
      key: "ep1",
      path: "/status",
      fields: [createField("temp")],
    });
    const { scan, draft } = await renderScanned([ep]);
    const { dialog } = await openAddData(scan, "/status");
    (await findValue(dialog, "/temp")).getByText("In task");
    fireEvent.click(dialog.getByRole("checkbox", { name: "Record /state" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(async () => {
      expect(await retrieveFields(ep)).toMatchObject([
        { pointer: "/temp" },
        { pointer: "/state" },
      ]);
      const [{ messages }] = await retrieveEndpoints(draft.key);
      expect(messages[0].time).toBeUndefined();
      expect(messages[0].bindings).toHaveLength(2);
    });
  });

  it("should read a picked value that the message holds and the endpoint does not read", async () => {
    const temp = createField("temp");
    const ep = await createEndpoint({ key: "ep1", path: "/status", fields: [temp] });
    ep.messages[0].bindings = [];
    const { scan, draft } = await renderScanned([ep]);
    const { dialog } = await openAddData(scan, "/status");
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Record /temp" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(async () => {
      const fields = await retrieveFields(ep);
      expect(fields.map(({ pointer }) => pointer)).toEqual(["/temp", "/time"]);
      const [{ messages }] = await retrieveEndpoints(draft.key);
      expect(messages[0].time).toBe(fields[1].key);
      expect(messages[0].bindings.map(({ field }) => field)).toEqual([temp.key]);
    });
  });

  it("should show the text of a response that is not JSON", async () => {
    const { scan } = await renderScanned([
      await createEndpoint({ key: "ep1", path: "/status" }),
    ]);
    const { dialog } = await openAddData(scan, "/status", {
      data: {
        samples: [{ format: "text", payload: "service up", truncated: false }],
        shapes: [],
      },
    });
    await dialog.findByText(
      "The response is not JSON, so it has no values to pick. Add fields by hand.",
    );
    dialog.getByText("service up");
  });

  it("should say that a JSON response with no values has none to pick", async () => {
    const { scan } = await renderScanned([
      await createEndpoint({ key: "ep1", path: "/status" }),
    ]);
    const { dialog } = await openAddData(scan, "/status", {
      data: {
        samples: [{ format: "json", payload: "[1, 2]", truncated: false }],
        shapes: [{ sources: [], containers: [], count: 1, fields: [] }],
      },
    });
    await dialog.findByText("The response has no values to pick. Add fields by hand.");
    dialog.getByText("[1, 2]");
  });

  it("should send the request of another endpoint when the user selects it", async () => {
    const { scan } = await renderScanned([
      await createEndpoint({ key: "ep1", path: "/status" }),
      await createEndpoint({ key: "ep2", path: "/config" }),
    ]);
    const { dialog } = await openAddData(scan, "/status");
    await findValue(dialog, "/temp");
    const command = await selectSource(dialog, scan, "/config", RATE_RESPONSE);
    expect(command.args).toMatchObject({ message: { http: { path: "/config" } } });
    await findValue(dialog, "/rate");
  });

  it("should pick every free value of an endpoint from its box in the tree", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/status" });
    const { scan } = await renderScanned([ep]);
    const { dialog } = await openAddData(scan, "/status");
    await findValue(dialog, "/temp");
    fireEvent.click(dialog.getByRole("checkbox", { name: "Pick GET /status" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
    await waitFor(async () =>
      expect((await retrieveFields(ep)).map(({ pointer }) => pointer)).toEqual([
        "/time",
        "/temp",
        "/state",
      ]),
    );
  });

  it("should add the timestamp of a response whose only value it is", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/status" });
    const { scan, draft } = await renderScanned([ep]);
    const [time] = RESPONSE.shapes[0].fields;
    const { dialog } = await openAddData(scan, "/status", {
      data: {
        samples: [
          { format: "json", payload: `{"time": ${time.sample}}`, truncated: false },
        ],
        shapes: [{ ...RESPONSE.shapes[0], fields: [time] }],
      },
    });
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Record /time" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(async () => {
      const fields = await retrieveFields(ep);
      expect(fields).toMatchObject([{ pointer: "/time", type: "timestamp" }]);
      const [{ messages }] = await retrieveEndpoints(draft.key);
      expect(messages[0].time).toBe(fields[0].key);
    });
  });

  it("should add nothing when the user clears the last picked value", async () => {
    const { scan } = await renderScanned([
      await createEndpoint({ key: "ep1", path: "/status" }),
    ]);
    const { dialog } = await openAddData(scan, "/status");
    const temp = await dialog.findByRole("checkbox", { name: "Record /temp" });
    fireEvent.click(temp);
    await waitFor(() => expect(temp).toBeChecked());
    fireEvent.click(temp);
    await waitFor(() =>
      expect(dialog.getByRole("button", { name: "Add fields" })).toBeDisabled(),
    );
  });

  it("should send the request of the endpoint again", async () => {
    const { scan } = await renderScanned([
      await createEndpoint({ key: "ep1", path: "/status" }),
    ]);
    const { dialog } = await openAddData(scan, "/status");
    await findValue(dialog, "/temp");
    const { answered } = await answerNextCommand(client, scan, {
      data: RATE_RESPONSE,
      type: HTTP.Device.SAMPLE_COMMAND_TYPE,
    });
    fireEvent.click(dialog.getByRole("button", { name: "Send the request again" }));
    await answered;
    await findValue(dialog, "/rate");
  });

  it("should append a value that two endpoints pick from one message once", async () => {
    const status = await createEndpoint({ key: "ep1", path: "/status" });
    const mirror = await createSibling(status, "ep2", "/mirror");
    const { scan, draft } = await renderScanned([status, mirror]);
    const { dialog } = await openAddData(scan, "/status");
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Record /temp" }));
    await selectSource(dialog, scan, "/mirror");
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Record /temp" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
    await waitFor(async () => {
      const fields = await retrieveFields(status);
      expect(fields.map(({ pointer }) => pointer)).toEqual(["/time", "/temp"]);
      const keys = [fields[1].key];
      for (const { messages } of await retrieveEndpoints(draft.key))
        expect(messages[0].bindings.map(({ field }) => field)).toEqual(keys);
    });
  });

  it("should show why the request failed", async () => {
    const { scan } = await renderScanned([
      await createEndpoint({ key: "ep1", path: "/status" }),
    ]);
    const { dialog } = await openAddData(scan, "/status", {
      variant: "error",
      message: "Server rejected the request",
      description: "The server answered 404 Not Found.",
    });
    await dialog.findByText("Request failed");
    dialog.getByText("Failed to send request");
    dialog.getByText("Server rejected the request. The server answered 404 Not Found.");
  });
});
