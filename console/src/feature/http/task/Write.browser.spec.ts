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
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { HTTP } from "@/feature/http";
import { createHTTPServer, pasteText } from "@/feature/http/testutil";
import { ICD } from "@/platform/icd";
import {
  createICDReaderClient,
  createTextFormat,
  pickMessageFormat,
} from "@/platform/icd/testutil";
import {
  clickListButton,
  deployAndAwaitTask,
  expectRedeployTooltip,
  findDetailsButton,
  findDetailsPane,
  findListButton,
  preloadForms,
  renderTaskFormTab,
  reportTaskRunning,
} from "@/platform/task/testutil";
import { getInputItem } from "@/testutil";

const client = createTestClient();

/** @returns a write that a server stores for the command channel of a request. */
const storedWrite = (
  ch: channel.Key,
  path: string,
  field: icd.FieldKey,
  method: http.server.Request["method"] = "PUT",
): http.server.Write => ({
  key: String(ch),
  request: { method, path, query: [] },
  channel: ch,
  field,
});

const retrieveWrites = async (key: string) =>
  (await client.http.servers.retrieve({ key })).writes;

await preloadForms(HTTP.Task.FORMS);

type WriteConfig = z.infer<HTTP.Task.WriteSchemas["config"]>;

const ZERO_DRAFT: task.New<HTTP.Task.WriteSchemas> = {
  name: uniqueName("http_write"),
  type: HTTP.Task.WRITE_TYPE,
  config: HTTP.Task.WRITE_SCHEMAS.config.parse({}),
};

const createDraft = async (client: Synnax, config: WriteConfig) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, HTTP.Task.WRITE_SCHEMAS, {
    renameIfTaken: true,
  });

const retrieveEndpoints = async (key: task.Key) =>
  (await client.tasks.retrieve({ key, schemas: HTTP.Task.WRITE_SCHEMAS })).config
    .endpoints;

const createField = (name: string, type: icd.JSONField["type"]): icd.JSONField =>
  icd.jsonFieldZ.parse({ name, pointer: `/${name}`, type });

const NO_FIELDS = "Message has no fields";

const PUT_SETPOINT: Partial<icd.HTTPRequest> = { method: "PUT", path: "/setpoint" };

/**
 * Creates an ICD that holds one JSON message of the fields, with unique names, which an
 * endpoint sends as the HTTP request request.
 */
const createFormat = async (
  fields: icd.JSONField[],
  request: Partial<icd.HTTPRequest> = PUT_SETPOINT,
) => {
  const message = icd.messageZ.parse({
    name: uniqueName("setpoint"),
    payload: { format: "json", fields },
    http: icd.httpRequestZ.parse(request),
  });
  const ic = await client.icds.create({
    name: uniqueName("valve"),
    messages: [message],
  });
  return { ic, message };
};

/** @returns an endpoint that sends message of ic, with each field on a new channel. */
const createEndpoint = (
  key: string,
  ic: icd.ICD,
  message: icd.Message,
  fields: icd.JSONField[],
): HTTP.Task.WriteEndpoint => ({
  ...http.writeEndpointZ.parse({}),
  key,
  icd: ic.key,
  message: {
    message: message.key,
    bindings: fields.map((f) => ({ type: "channel", field: f.key, channel: 0 })),
  },
});

// `as` is the client that renders the form, when not the one that saves the task.
const renderWrite = async (
  endpoints: HTTP.Task.WriteEndpoint[] = [],
  httpServer?: http.server.Server,
  as: Synnax = client,
) => {
  httpServer ??= await createHTTPServer(client);
  const draft = await createDraft(client, {
    ...HTTP.Task.WRITE_SCHEMAS.config.parse({}),
    device: httpServer.key,
    endpoints,
  });
  const result = await renderTaskFormTab(HTTP.Task.FORMS[HTTP.Task.WRITE_TYPE], {
    client,
    as,
    taskKey: draft.key,
  });
  return { ...result, httpServer, draft };
};

/** @returns the channel of the first binding of each endpoint, or 0. */
const firstChannels = (endpoints: HTTP.Task.WriteEndpoint[]): channel.Key[] =>
  endpoints.map(({ message }) => {
    const binding = message?.bindings[0];
    return binding?.type === "channel" ? binding.channel : 0;
  });

/**
 * Deploys a task of one endpoint on httpServer, or on a new server, and unmounts its
 * form.
 */
const deployEndpoint = async (
  endpoint: HTTP.Task.WriteEndpoint,
  httpServer?: http.server.Server,
) => {
  const result = await renderWrite([endpoint], httpServer);
  const created = await deployAndAwaitTask(
    client,
    result.container,
    result.draft.key,
    HTTP.Task.WRITE_SCHEMAS,
  );
  result.unmount();
  return {
    httpServer: result.httpServer,
    task: created,
    channel: firstChannels(created.config.endpoints)[0],
  };
};

const addEndpoint = async (): Promise<void> => {
  await clickListButton("Add endpoint");
  await screen.findByText("Request");
};

/** Types value into the table cell named name, and commits it. */
const commitCell = (name: string, value: string) => {
  const input = screen.getByRole<HTMLInputElement>("textbox", { name });
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
};

/** Selects a field in the tree, and returns the section that fills it. */
const selectField = async (name: string) => {
  fireEvent.click(
    await screen.findByRole("treeitem", { name: new RegExp(`^${name}`) }),
  );
  return within(await screen.findByRole("group", { name: "Source" }));
};

describe("Write", () => {
  // This first test pays the one-time load of the lazy form, which takes over 10 s on
  // a loaded CI runner.
  it("should add an endpoint that sends a new message, in an ICD named after the task", async () => {
    const { draft } = await renderWrite();
    await screen.findByText("No endpoint selected");
    await addEndpoint();
    let endpoints: HTTP.Task.WriteEndpoint[] = [];
    await waitFor(async () => {
      endpoints = await retrieveEndpoints(draft.key);
      expect(endpoints[0]?.icd).toBeDefined();
    });
    const ic = await client.icds.retrieve(endpoints[0].icd as icd.Key);
    expect(ic.name).toBe(ZERO_DRAFT.name);
    expect(ic.messages.map(({ name }) => name)).toEqual(["POST"]);
    expect(ic.messages[0].http).toEqual({
      method: "POST",
      path: "",
      parameters: [],
      idempotent: false,
    });
    expect(endpoints[0].message).toEqual({ message: ic.messages[0].key, bindings: [] });
  }, 30_000);

  it("should add the message of a second endpoint to the ICD of the first", async () => {
    const { draft } = await renderWrite();
    await addEndpoint();
    await addEndpoint();
    let endpoints: HTTP.Task.WriteEndpoint[] = [];
    await waitFor(async () => {
      endpoints = await retrieveEndpoints(draft.key);
      expect(endpoints.map((ep) => ep.icd != null)).toEqual([true, true]);
    });
    expect(endpoints[1].icd).toBe(endpoints[0].icd);
    await waitFor(async () => {
      const ic = await client.icds.retrieve(endpoints[0].icd as icd.Key);
      expect(ic.messages.map(({ name }) => name)).toEqual(["POST", "POST 2"]);
    });
  });

  it("should name the ICD of each endpoint that sends a message in the redeploy tooltip", async () => {
    const field = createField("open", "boolean");
    const [first, second] = await Promise.all(
      [0, 1].map(async () => await createFormat([field])),
    );
    const { draft } = await renderWrite([
      createEndpoint("a", first.ic, first.message, [field]),
      { ...http.writeEndpointZ.parse({}), key: "b" },
      createEndpoint("c", second.ic, second.message, [field]),
    ]);
    await reportTaskRunning(client, draft, "stale");
    await expectRedeployTooltip(
      `This task, its device, or the ICDs ${first.ic.name} and ${second.ic.name} changed since deploy. Redeploy to apply.`,
    );
  });

  it("should add an endpoint from the empty details pane", async () => {
    await renderWrite();
    fireEvent.click(await findDetailsButton("Add endpoint"));
    await screen.findByText("Request");
  });

  it("should offer no add in the empty details pane of a preview", async () => {
    await renderWrite([], undefined, await createTestClientWithRole(client, "Viewer"));
    const details = await findDetailsPane();
    await within(details).findByText("No endpoint selected");
    expect(within(details).queryByRole("button", { name: "Add endpoint" })).toBeNull();
  });

  it("should refuse to add an endpoint when the user cannot update the ICD of the endpoints", async () => {
    const field = createField("value", "float");
    const { ic, message } = await createFormat([field]);
    const { draft } = await renderWrite(
      [createEndpoint("e1", ic, message, [field])],
      undefined,
      await createICDReaderClient(client),
    );
    // The tree selects the endpoint, so the empty pane and its link do not show.
    await screen.findByText("Request");
    expect(screen.queryByText("No endpoint selected")).toBeNull();
    const add = await findListButton("Add endpoint");
    expect(add.getAttribute("aria-disabled")).toBe("true");
    fireEvent.pointerOver(add, { pointerType: "mouse" });
    expect((await screen.findByRole("tooltip")).textContent).toBe(
      `New messages go to ${ic.name}, which you cannot edit`,
    );
    fireEvent.click(add);
    expect(await retrieveEndpoints(draft.key)).toHaveLength(1);
    const [saved] = await client.icds.retrieve([ic.key]);
    expect(saved.messages.map(({ key }) => key)).toEqual([message.key]);
  });

  it("should focus the tree on a new endpoint", async () => {
    await renderWrite();
    await addEndpoint();
    const item = await screen.findByRole("treeitem", { name: /New endpoint/ });
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("tree")));
    expect(item.getAttribute("aria-selected")).toBe("true");
  });

  it("should rename the message of an endpoint after its new method and path", async () => {
    const { draft } = await renderWrite();
    await addEndpoint();
    await addEndpoint();
    const [first] = await screen.findAllByRole("treeitem");
    fireEvent.click(first);
    await waitFor(() =>
      expect(screen.getByRole("treeitem", { selected: true })).toBe(first),
    );
    fireEvent.click(screen.getByText("PATCH"));
    fireEvent.change(screen.getByLabelText(/^Path/), {
      target: { value: "/speed" },
    });
    await waitFor(async () => {
      const [ep] = await retrieveEndpoints(draft.key);
      if (ep?.icd == null) throw new Error("the endpoint sends no ICD");
      const ic = await client.icds.retrieve(ep.icd);
      expect(ic.messages.map(({ name }) => name)).toEqual(["PATCH /speed", "POST 2"]);
    });
  });

  it("should rename a message named after its request when the request changes", async () => {
    const value = createField("value", "float");
    const message = icd.messageZ.parse({
      name: "PUT /setpoint",
      payload: { format: "json", fields: [value] },
      http: icd.httpRequestZ.parse(PUT_SETPOINT),
    });
    const ic = await client.icds.create({
      name: uniqueName("valve"),
      messages: [message],
    });
    await renderWrite([createEndpoint("ep1", ic, message, [value])]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/setpoint/ }));
    fireEvent.change(await screen.findByDisplayValue("/setpoint"), {
      target: { value: "/speed" },
    });
    await waitFor(async () => {
      const [saved] = (await client.icds.retrieve(ic.key)).messages;
      expect(saved.name).toBe("PUT /speed");
      expect(saved.http?.path).toBe("/speed");
    });
  });

  it("should keep the name that a user gave a message when its request changes", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    await renderWrite([createEndpoint("ep1", ic, message, [value])]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/setpoint/ }));
    fireEvent.change(await screen.findByDisplayValue("/setpoint"), {
      target: { value: "/speed" },
    });
    await waitFor(async () => {
      const [saved] = (await client.icds.retrieve(ic.key)).messages;
      expect(saved.http?.path).toBe("/speed");
    });
    expect((await client.icds.retrieve(ic.key)).messages[0].name).toBe(message.name);
  });

  it("should select the next endpoint when a user who cannot update the ICD removes the selected one", async () => {
    const field = createField("value", "float");
    const valve = await createFormat([field], { method: "PUT", path: "/valve" });
    const pump = await createFormat([field], { method: "PUT", path: "/pump" });
    const { draft } = await renderWrite(
      [
        createEndpoint("e1", valve.ic, valve.message, [field]),
        createEndpoint("e2", pump.ic, pump.message, [field]),
      ],
      undefined,
      await createICDReaderClient(client),
    );
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /\/valve/ }));
    fireEvent.click(await screen.findByText("Remove"));
    await waitFor(async () =>
      expect(await retrieveEndpoints(draft.key)).toHaveLength(1),
    );
    // A user who cannot update the ICD sees the path of the request as text.
    await waitFor(() => expect(getInputItem("Path").textContent).toContain("/pump"));
    expect(screen.queryByText("No endpoint selected")).toBeNull();
  });

  it("should change the request of each endpoint that sends one message", async () => {
    await renderWrite();
    await addEndpoint();
    fireEvent.contextMenu(
      await screen.findByRole("treeitem", { name: /New endpoint/ }),
    );
    fireEvent.click(await screen.findByText("Duplicate"));
    await waitFor(() =>
      expect(screen.getAllByRole("treeitem", { name: /New endpoint/ })).toHaveLength(2),
    );
    fireEvent.change(screen.getByLabelText(/^Path/), {
      target: { value: "/speed" },
    });
    await waitFor(() =>
      expect(screen.getAllByRole("treeitem", { name: /\/speed/ })).toHaveLength(2),
    );
  });

  it("should show the request and the message of an endpoint", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    await renderWrite([createEndpoint("ep1", ic, message, [value])]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/setpoint/ }));
    await screen.findByText("Request");
    expect(screen.getByDisplayValue("/setpoint")).toBeTruthy();
    expect(await screen.findByText(message.name)).toBeTruthy();
  });

  it("should mark a POST endpoint idempotent through its checkbox", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value], {
      method: "POST",
      path: "/setpoint",
    });
    await renderWrite([createEndpoint("ep1", ic, message, [value])]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/setpoint/ }));
    fireEvent.click(await screen.findByRole("checkbox", { name: "Idempotent" }));
    await waitFor(async () => {
      const [saved] = (await client.icds.retrieve(ic.key)).messages;
      expect(saved.http?.idempotent).toBe(true);
    });
  });

  it("should offer no idempotent checkbox for a PUT endpoint", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    await renderWrite([createEndpoint("ep1", ic, message, [value])]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/setpoint/ }));
    await screen.findByText("Request");
    expect(screen.queryByRole("checkbox", { name: "Idempotent" })).toBeNull();
  });

  it("should make a typed header an open parameter of the message and bind its value", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    const { draft } = await renderWrite([createEndpoint("ep1", ic, message, [value])]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/setpoint/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Add header" }));
    commitCell("Name 1", "X-Key");
    commitCell("Value 1", "abc");
    await waitFor(async () => {
      const [saved] = (await client.icds.retrieve(ic.key)).messages;
      const [parameter] = saved.http?.parameters ?? [];
      expect(parameter).toMatchObject({ name: "X-Key", location: "header" });
      expect(parameter.default).toBeUndefined();
      const [ep] = await retrieveEndpoints(draft.key);
      expect(ep.message?.bindings).toContainEqual({
        type: "value",
        field: parameter.key,
        value: { type: "string", value: "abc" },
      });
    });
  });

  it("should name the command channels of an endpoint after the value of its path parameter", async () => {
    const value = createField("value", "float");
    // The Core saves no endpoint that leaves a path parameter with no value and no
    // default.
    const id = icd.httpParameterZ.parse({ name: "id", location: "path", default: "1" });
    const { ic, message } = await createFormat([value], {
      method: "PUT",
      path: "/valves/{id}",
      parameters: [id],
    });
    const { draft, httpServer } = await renderWrite([
      createEndpoint("ep1", ic, message, [value]),
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/valves/ }));
    fireEvent.change(await screen.findByLabelText(/^id/), { target: { value: "3" } });
    expect(await screen.findByRole("treeitem", { name: /\/valves\/3/ })).toBeTruthy();
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0].message?.bindings).toContainEqual({
        type: "value",
        field: id.key,
        value: { type: "string", value: "3" },
      }),
    );
    await selectField("value");
    expect(
      screen.getByDisplayValue(
        `${channel.escapeInvalidName(httpServer.name)}_valves_3_value_cmd`,
      ),
    ).toBeTruthy();
  });

  it("should open a field under its endpoint with the name of its new command channel", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    const { httpServer } = await renderWrite([
      createEndpoint("ep1", ic, message, [value]),
    ]);
    const source = await selectField("value");
    expect(
      screen.getByDisplayValue(
        `${channel.escapeInvalidName(httpServer.name)}_setpoint_value_cmd`,
      ),
    ).toBeTruthy();
    expect(source.getByRole("img", { name: "New channel" })).toBeTruthy();
  });

  it("should mark no new command channel for a field of a disabled endpoint", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    const { httpServer } = await renderWrite([
      { ...createEndpoint("ep1", ic, message, [value]), disabled: true },
    ]);
    const source = await selectField("value");
    screen.getByDisplayValue(
      `${channel.escapeInvalidName(httpServer.name)}_setpoint_value_cmd`,
    );
    expect(source.queryByRole("img", { name: "New channel" })).toBeNull();
  });

  it("should show the numbered name that deploying gives a field channel whose name another endpoint takes", async () => {
    const value = createField("value", "float");
    const dash = await createFormat([value], { method: "PUT", path: "/valve-1" });
    const under = await createFormat([value], { method: "PUT", path: "/valve_1" });
    const { httpServer } = await renderWrite([
      createEndpoint("ep1", dash.ic, dash.message, [value]),
      createEndpoint("ep2", under.ic, under.message, [value]),
    ]);
    const name = `${channel.escapeInvalidName(httpServer.name)}_valve_1_value_cmd`;
    const fields = await screen.findAllByRole("treeitem", { name: /^value/ });
    fireEvent.click(fields[1]);
    expect(await screen.findByDisplayValue(`${name}_2`)).toBeTruthy();
  });

  it("should share the command channels of two endpoints of one method and path", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    const { container, draft } = await renderWrite([
      createEndpoint("ep1", ic, message, [value]),
      createEndpoint("ep2", ic, message, [value]),
    ]);
    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      HTTP.Task.WRITE_SCHEMAS,
    );
    const [first, second] = firstChannels(created.config.endpoints);
    expect(first).not.toBe(0);
    expect(second).toBe(first);
  });

  it("should reuse the command channel that the server stores for a method, path, and field in a recreated task and a second task", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    const first = await deployEndpoint(createEndpoint("ep1", ic, message, [value]));
    expect(first.channel).not.toBe(0);
    await client.tasks.delete(first.task.key);
    const recreated = await deployEndpoint(
      createEndpoint("ep2", ic, message, [value]),
      first.httpServer,
    );
    expect(recreated.channel).toBe(first.channel);
    const second = await deployEndpoint(
      createEndpoint("ep3", ic, message, [value]),
      first.httpServer,
    );
    expect(second.channel).toBe(first.channel);
  });

  it("should give a deployed endpoint new command channels when its path changes, and leave the old ones to the old path", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    const first = await deployEndpoint(createEndpoint("ep1", ic, message, [value]));
    const { container } = await renderTaskFormTab(
      HTTP.Task.FORMS[HTTP.Task.WRITE_TYPE],
      { client, taskKey: first.task.key },
    );
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/setpoint/ }));
    fireEvent.change(await screen.findByDisplayValue("/setpoint"), {
      target: { value: "/speed" },
    });
    const deployed = await deployAndAwaitTask(
      client,
      container,
      first.task.key,
      HTTP.Task.WRITE_SCHEMAS,
    );
    const [moved] = firstChannels(deployed.config.endpoints);
    expect(moved).not.toBe(0);
    expect(moved).not.toBe(first.channel);
    expect(await retrieveWrites(first.httpServer.key)).toEqual([
      storedWrite(first.channel, "/setpoint", value.key),
      storedWrite(moved, "/speed", value.key),
    ]);
  });

  it("should give a deployed endpoint new command channels when the value of its path parameter changes", async () => {
    const value = createField("value", "float");
    const id = icd.httpParameterZ.parse({ name: "id", location: "path", default: "1" });
    const { ic, message } = await createFormat([value], {
      method: "PUT",
      path: "/valves/{id}",
      parameters: [id],
    });
    const first = await deployEndpoint(createEndpoint("ep1", ic, message, [value]));
    const { container } = await renderTaskFormTab(
      HTTP.Task.FORMS[HTTP.Task.WRITE_TYPE],
      { client, taskKey: first.task.key },
    );
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/valves/ }));
    fireEvent.change(await screen.findByLabelText(/^id/), { target: { value: "3" } });
    const deployed = await deployAndAwaitTask(
      client,
      container,
      first.task.key,
      HTTP.Task.WRITE_SCHEMAS,
    );
    const [moved] = firstChannels(deployed.config.endpoints);
    expect(moved).not.toBe(0);
    expect(moved).not.toBe(first.channel);
    expect(await retrieveWrites(first.httpServer.key)).toEqual([
      storedWrite(first.channel, "/valves/1", value.key),
      storedWrite(moved, "/valves/3", value.key),
    ]);
  });

  it("should give an endpoint a new command channel when its method changes", async () => {
    const value = createField("value", "float");
    const putFormat = await createFormat([value]);
    const postFormat = await createFormat([value], {
      method: "POST",
      path: "/setpoint",
    });
    const put = await deployEndpoint(
      createEndpoint("ep1", putFormat.ic, putFormat.message, [value]),
    );
    const post = await deployEndpoint(
      createEndpoint("ep1", postFormat.ic, postFormat.message, [value]),
      put.httpServer,
    );
    expect(post.channel).not.toBe(0);
    expect(post.channel).not.toBe(put.channel);
    expect(await retrieveWrites(put.httpServer.key)).toEqual([
      storedWrite(put.channel, "/setpoint", value.key),
      storedWrite(post.channel, "/setpoint", value.key, "POST"),
    ]);
  });

  it("should send a fixed value for a field of an endpoint set to Value", async () => {
    const value = createField("value", "float");
    const mode = createField("mode", "string");
    const { ic, message } = await createFormat([value, mode]);
    const { draft } = await renderWrite([
      createEndpoint("ep1", ic, message, [value, mode]),
    ]);
    const source = await selectField("mode");
    fireEvent.click(source.getByRole("button", { name: "Value" }));
    const input = await source.findByRole("textbox");
    fireEvent.change(input, { target: { value: "auto" } });
    fireEvent.blur(input);
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0].message?.bindings).toEqual([
        { type: "channel", field: value.key, channel: 0 },
        { type: "value", field: mode.key, value: { type: "string", value: "auto" } },
      ]),
    );
  });

  it("should add a field to the message of an endpoint from its pane, and open it", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    await renderWrite([createEndpoint("ep1", ic, message, [value])]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/setpoint/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
    const name = await screen.findByDisplayValue("Field 2");
    await waitFor(() => expect(document.activeElement).toBe(name));
    await waitFor(async () => {
      const [stored] = (await client.icds.retrieve(ic.key)).messages;
      if (stored.payload.format !== "json") throw new Error("expected a JSON message");
      expect(stored.payload.fields.map((f) => f.name)).toEqual(["value", "Field 2"]);
    });
  });

  it("should mark an endpoint until its message has a field", async () => {
    const { ic, message } = await createFormat([]);
    await renderWrite([createEndpoint("ep1", ic, message, [])]);
    const item = await screen.findByRole("treeitem", { name: /\/setpoint/ });
    await within(item).findByRole("img", { name: NO_FIELDS });
    fireEvent.click(item);
    fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
    await waitFor(() =>
      expect(within(item).queryByRole("img", { name: NO_FIELDS })).toBeNull(),
    );
  });

  it("should duplicate an endpoint with its message, but no command channels", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    const ep = createEndpoint("ep1", ic, message, [value]);
    const cmd = await client.channels.create({
      name: uniqueName("http_cmd"),
      dataType: "float64",
      virtual: true,
    });
    ep.message = {
      message: message.key,
      bindings: [{ type: "channel", field: value.key, channel: cmd.key }],
    };
    const { draft } = await renderWrite([ep]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /\/setpoint/ }));
    fireEvent.click(await screen.findByText("Duplicate"));
    await waitFor(async () => {
      const endpoints = await retrieveEndpoints(draft.key);
      expect(endpoints).toMatchObject([
        { key: "ep1", message: ep.message },
        {
          icd: ic.key,
          message: {
            message: message.key,
            bindings: [{ type: "channel", field: value.key, channel: 0 }],
          },
        },
      ]);
      expect(endpoints[1].key).not.toBe("ep1");
    });
  });

  it("should switch an endpoint off through its checkbox", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    const { draft } = await renderWrite([createEndpoint("ep1", ic, message, [value])]);
    const item = await screen.findByRole("treeitem", { name: /\/setpoint/ });
    fireEvent.click(within(item).getByRole("checkbox", { name: "Enabled" }));
    await waitFor(async () => {
      expect((await retrieveEndpoints(draft.key))[0].disabled).toBe(true);
    });
  });

  it("should send the message picked for an endpoint that sends none", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    const { draft } = await renderWrite([
      { ...http.writeEndpointZ.parse({}), key: "ep1" },
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /New endpoint/ }));
    await pickMessageFormat("Select message format", message.name, ic.name);
    await waitFor(async () => {
      const [ep] = await retrieveEndpoints(draft.key);
      expect(ep).toMatchObject({
        icd: ic.key,
        message: {
          message: message.key,
          bindings: [{ type: "channel", field: value.key, channel: 0 }],
        },
      });
    });
    const [saved] = (await client.icds.retrieve(ic.key)).messages;
    expect(saved.http).toEqual(message.http);
  });

  it("should give a picked message with no HTTP request the request of a new endpoint", async () => {
    const value = createField("value", "float");
    const message = icd.messageZ.parse({
      name: uniqueName("setpoint"),
      payload: { format: "json", fields: [value] },
    });
    const ic = await client.icds.create({
      name: uniqueName("valve"),
      messages: [message],
    });
    await renderWrite([{ ...http.writeEndpointZ.parse({}), key: "ep1" }]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /New endpoint/ }));
    await pickMessageFormat("Select message format", message.name, ic.name);
    await waitFor(async () => {
      const [saved] = (await client.icds.retrieve(ic.key)).messages;
      expect(saved.http).toEqual({
        method: "POST",
        path: "",
        parameters: [],
        idempotent: false,
      });
    });
  });

  it("should send the write time from a timestamp field with no default of the message picked for an endpoint", async () => {
    const value = createField("value", "float");
    const time = icd.jsonFieldZ.parse({
      name: "time",
      pointer: "/time",
      type: "timestamp",
      timeFormat: "unix_ms",
    });
    const { ic, message } = await createFormat([value, time]);
    const { draft } = await renderWrite([
      { ...http.writeEndpointZ.parse({}), key: "ep1" },
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /New endpoint/ }));
    await pickMessageFormat("Select message format", message.name, ic.name);
    await waitFor(async () => {
      const [ep] = await retrieveEndpoints(draft.key);
      expect(ep.message).toMatchObject({
        message: message.key,
        bindings: [{ type: "channel", field: value.key, channel: 0 }],
      });
    });
    const [saved] = await client.icds.retrieve([ic.key]);
    expect(ICD.jsonFields(saved.messages[0])[1]).toMatchObject({
      key: time.key,
      default: { type: "now" },
    });
  });

  it("should send a text message picked in the pane of an endpoint", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    const { level, message: text, ic: textICD } = await createTextFormat(client);
    const { draft } = await renderWrite([createEndpoint("ep1", ic, message, [value])]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/setpoint/ }));
    await pickMessageFormat(message.name, text.name, textICD.name);
    await waitFor(async () => {
      const [ep] = await retrieveEndpoints(draft.key);
      expect(ep).toMatchObject({
        icd: textICD.key,
        message: {
          message: text.key,
          bindings: [{ type: "channel", field: level.key, channel: 0 }],
        },
      });
    });
  });

  it("should send a text message picked for an endpoint that sends none", async () => {
    const { message: text, ic: textICD } = await createTextFormat(client);
    const { draft } = await renderWrite([
      { ...http.writeEndpointZ.parse({}), key: "ep1" },
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /New endpoint/ }));
    await pickMessageFormat("Select message format", text.name, textICD.name);
    await waitFor(async () => {
      const [ep] = await retrieveEndpoints(draft.key);
      expect(ep).toMatchObject({ icd: textICD.key, message: { message: text.key } });
    });
  });

  it("should create a command channel for each field of an enabled endpoint, and store it on the server", async () => {
    const value = createField("value", "float");
    const open = createField("open", "boolean");
    const { ic, message } = await createFormat([value, open]);
    const { container, httpServer, draft } = await renderWrite([
      createEndpoint("ep1", ic, message, [value, open]),
      { ...createEndpoint("ep2", ic, message, [value, open]), disabled: true },
    ]);
    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      HTTP.Task.WRITE_SCHEMAS,
    );
    const [on, off] = created.config.endpoints;
    const keys = (on.message?.bindings ?? []).map((b) =>
      b.type === "channel" ? b.channel : 0,
    );
    const channels = await client.channels.retrieve(keys);
    expect(channels.map(({ name }) => name)).toEqual([
      `${channel.escapeInvalidName(httpServer.name)}_setpoint_value_cmd`,
      `${channel.escapeInvalidName(httpServer.name)}_setpoint_open_cmd`,
    ]);
    expect(channels.map((ch) => ch.dataType.toString())).toEqual(["float64", "uint8"]);
    expect(off.message?.bindings).toEqual([
      { type: "channel", field: value.key, channel: 0 },
      { type: "channel", field: open.key, channel: 0 },
    ]);
    expect(await retrieveWrites(httpServer.key)).toEqual([
      storedWrite(keys[0], "/setpoint", value.key),
      storedWrite(keys[1], "/setpoint", open.key),
    ]);
  });
});

describe("cURL", () => {
  /** Renders a new write task on a new server, and captures its statuses. */
  const renderCapturing = async (endpoints: HTTP.Task.WriteEndpoint[] = []) => {
    const httpServer = await createHTTPServer(client);
    const draft = await createDraft(client, {
      ...HTTP.Task.WRITE_SCHEMAS.config.parse({}),
      device: httpServer.key,
      endpoints,
    });
    const statuses: Status.NotificationSpec[] = [];
    await renderTaskFormTab(HTTP.Task.FORMS[HTTP.Task.WRITE_TYPE], {
      client,
      taskKey: draft.key,
      onStatuses: (next) => {
        statuses.length = 0;
        statuses.push(...next);
      },
    });
    return { draft, statuses };
  };

  /** @returns the request that the first endpoint of a task sends, as stored. */
  const retrieveSent = async (key: task.Key) => {
    const [ep] = await retrieveEndpoints(key);
    assertDefined(ep.icd, "the endpoint sends no message");
    const { messages } = await client.icds.retrieve(ep.icd);
    const message = messages.find((m) => m.key === ep.message?.message);
    assertDefined(message, "the ICD holds no message of the endpoint");
    return HTTP.Task.Request.toCurl(message, ep.message?.bindings);
  };

  it("should fill in an endpoint from a cURL command pasted into its path", async () => {
    const { draft, statuses } = await renderCapturing();
    await addEndpoint();
    expect(
      await screen.findByText("Paste a cURL command to fill in the endpoint."),
    ).toBeTruthy();
    pasteText(
      await screen.findByLabelText(/^Path/),
      "curl -X PUT 'https://api.example.com/valve?id=3' -H 'X-Unit: 1'",
    );
    await waitFor(async () =>
      expect(await retrieveSent(draft.key)).toMatchObject({
        method: "PUT",
        path: "/valve",
        queryParams: [{ parameter: "id", value: "3" }],
        headers: [{ name: "X-Unit", value: "1" }],
      }),
    );
    await screen.findByRole("treeitem", { name: /PUT \/valve/ });
    expect(statuses).toEqual([]);
  });

  it("should leave the body of a cURL command to the message", async () => {
    const { draft, statuses } = await renderCapturing();
    await addEndpoint();
    pasteText(
      await screen.findByLabelText(/^Path/),
      `curl -X PATCH https://api.example.com/speed -d '{"rpm":10}'`,
    );
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "warning",
          message: "Left out body of cURL command",
        }),
      ),
    );
    await waitFor(async () =>
      expect(await retrieveSent(draft.key)).toMatchObject({
        method: "PATCH",
        path: "/speed",
        headers: [],
      }),
    );
  });

  it("should keep the Content-Type that a cURL command gives with -H", async () => {
    const { draft } = await renderCapturing();
    await addEndpoint();
    pasteText(
      await screen.findByLabelText(/^Path/),
      `curl -X PUT https://api.example.com/speed \\
        -H 'Content-Type: application/json' -d '{"rpm":10}'`,
    );
    await waitFor(async () =>
      expect(await retrieveSent(draft.key)).toMatchObject({
        method: "PUT",
        path: "/speed",
        headers: [{ name: "Content-Type", value: "application/json" }],
      }),
    );
  });

  it("should refuse a cURL command whose method a write endpoint cannot send", async () => {
    const { draft, statuses } = await renderCapturing();
    await addEndpoint();
    await waitFor(async () =>
      expect(await retrieveSent(draft.key)).toMatchObject({ method: "POST", path: "" }),
    );
    const path = await screen.findByLabelText(/^Path/);
    pasteText(path, "curl 'https://api.example.com/status?id=3' -H 'X-Unit: 1'");
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "error",
          message: "Failed to import cURL command",
          description:
            "This endpoint sends POST, PUT, or PATCH, and the command sends GET.",
        }),
      ),
    );
    // This edit saves after any edit of the paste, so its save shows them all.
    fireEvent.change(path, { target: { value: "/later" } });
    await waitFor(async () =>
      expect(await retrieveSent(draft.key)).toMatchObject({
        method: "POST",
        path: "/later",
        queryParams: [],
        headers: [],
      }),
    );
  });

  it("should copy an endpoint as a cURL command", async () => {
    const writeText = stubClipboardWriteText();
    const value = createField("value", "float");
    const unit = icd.httpParameterZ.parse({
      name: "X-Unit",
      location: "header",
      default: "1",
    });
    const { ic, message } = await createFormat([value], {
      ...PUT_SETPOINT,
      parameters: [unit],
    });
    await renderCapturing([createEndpoint("ep1", ic, message, [value])]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /\/setpoint/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Copy as cURL" }));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(
        "curl -X PUT https://api.example.com/setpoint \\\n  -H 'X-Unit: 1'",
      ),
    );
  });

  it("should keep the command channels of a paste that keeps the request", async () => {
    const value = createField("value", "float");
    const { ic, message } = await createFormat([value]);
    const ep = createEndpoint("ep1", ic, message, [value]);
    const cmd = await client.channels.create({
      name: uniqueName("http_cmd"),
      dataType: "float64",
      virtual: true,
    });
    ep.message = {
      message: message.key,
      bindings: [{ type: "channel", field: value.key, channel: cmd.key }],
    };
    const { draft } = await renderCapturing([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/setpoint/ }));
    pasteText(
      await screen.findByLabelText(/^Path/),
      "curl -X PUT https://api.example.com/setpoint -H 'X-Unit: 2'",
    );
    await waitFor(async () =>
      expect(await retrieveSent(draft.key)).toMatchObject({
        path: "/setpoint",
        headers: [{ name: "X-Unit", value: "2" }],
      }),
    );
    const [{ message: sent }] = await retrieveEndpoints(draft.key);
    expect(sent?.bindings).toContainEqual({
      type: "channel",
      field: value.key,
      channel: cmd.key,
    });
  });

  it("should offer no copy for two endpoints", async () => {
    const a = createField("a", "float");
    const b = createField("b", "float");
    const first = await createFormat([a], { method: "PUT", path: "/a" });
    const second = await createFormat([b], { method: "PUT", path: "/b" });
    await renderCapturing([
      createEndpoint("ep1", first.ic, first.message, [a]),
      createEndpoint("ep2", second.ic, second.message, [b]),
    ]);
    const itemA = await screen.findByRole("treeitem", { name: /\/a/ });
    const itemB = await screen.findByRole("treeitem", { name: /\/b/ });
    // The form selects the first endpoint, so a click on it would clear it.
    fireEvent.click(itemB);
    fireEvent.keyDown(window, { key: "Control", ctrlKey: true });
    fireEvent.click(itemA, { ctrlKey: true });
    fireEvent.keyUp(window, { key: "Control" });
    fireEvent.contextMenu(itemB);
    await screen.findByRole("menuitem", { name: "Disable" });
    expect(screen.queryByRole("menuitem", { name: "Copy as cURL" })).toBeNull();
  });
});
