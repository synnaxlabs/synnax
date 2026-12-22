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
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { array, DataType, type payload, uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { page, server } from "vitest/browser";
import type { z } from "zod";

import { HTTP } from "@/feature/http";
import { createHTTPServer, pasteText } from "@/feature/http/testutil";
import { createRunningRack } from "@/platform/device/testutil";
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
  await screen.findByText("Request");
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

interface EndpointParams extends Partial<Omit<HTTP.Task.ReadEndpoint, "fields">> {
  /** The fields of the message that the endpoint reads, each bound to channel 0. */
  fields?: icd.JSONField[];
}

/** @returns an endpoint that reads a new message, in a new ICD, of its fields. */
const createEndpoint = async ({
  fields: messageFields = [],
  ...rest
}: EndpointParams = {}): Promise<HTTP.Task.ReadEndpoint> => {
  const ep = http.readEndpointZ.parse(rest);
  const message: icd.Message = {
    key: uuid.create(),
    name: `${ep.method} ${ep.path}`.trim(),
    payload: { format: "json", fields: messageFields },
  };
  const format = await client.icds.create({
    name: uniqueName("format"),
    messages: [message],
  });
  const bindings = messageFields.map(({ key }) =>
    icd.readBindingZ.parse({ field: key }),
  );
  return {
    ...ep,
    icd: format.key,
    messages: [icd.readMessageZ.parse({ message: message.key, bindings })],
  };
};

/** Adds a message of fields to the ICD of ep, and reads it after the others. */
const addMessage = async (
  ep: HTTP.Task.ReadEndpoint,
  name: string,
  fields: icd.JSONField[],
  match: icd.JSONMatch = { type: "string", pointer: "/kind", value: name },
): Promise<icd.Message> => {
  const icdKey = ep.icd;
  assertDefined(icdKey, "the endpoint reads no ICD");
  const message: icd.Message = {
    key: uuid.create(),
    name,
    payload: {
      format: "json",
      match,
      fields,
    },
  };
  await client.icds.dispatch(
    icdKey,
    icd.insert({
      path: ["messages"],
      value: message,
      after: ep.messages.at(-1)?.message,
    }),
  );
  const bindings = fields.map(({ key }) => icd.readBindingZ.parse({ field: key }));
  ep.messages.push(icd.readMessageZ.parse({ message: message.key, bindings }));
  return message;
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
    const raw = http.readEndpointZ.parse({ path: "/c" });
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
    const { draft } = await renderWithServer([
      http.readEndpointZ.parse({ path: "/c" }),
    ]);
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
    expect(screen.getByRole("button", { name: "GET" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "POST" })).toBeTruthy();
    expect(screen.getByLabelText<HTMLInputElement>(/^Path/).placeholder).toBe("None");
    expect(
      screen.getByText("Paste a cURL command to fill in the endpoint."),
    ).toBeTruthy();
    expect(screen.getByText("Headers")).toBeTruthy();
    expect(screen.getByText("Query parameters")).toBeTruthy();
    expect(screen.queryByText("No endpoint selected")).toBeNull();
  });

  it("should add an endpoint from the empty details pane", async () => {
    await renderWithServer();
    fireEvent.click(await findDetailsButton("Add endpoint"));
    await screen.findByText("Request");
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
    expect(format.messages.map(({ name }) => name)).toEqual(["GET"]);
    expect(ep.messages).toEqual([{ message: format.messages[0].key, bindings: [] }]);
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
      ).toEqual(["GET /a", "GET"]),
    );
  });

  it("should number the name of a new message that the ICD already holds", async () => {
    const first = await createEndpoint({ key: "ep1" });
    const icdKey = first.icd;
    assertDefined(icdKey, "the first endpoint reads no ICD");
    const { draft } = await renderWithServer([first]);
    await screen.findByRole("treeitem", { name: /GET/ });
    await addEndpoint();
    await waitFor(async () =>
      expect(await retrieveEndpoints(draft.key)).toHaveLength(2),
    );
    await waitFor(async () =>
      expect(
        (await client.icds.retrieve(icdKey)).messages.map(({ name }) => name),
      ).toEqual(["GET", "GET 2"]),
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
      expect(messages.map(({ name }) => name)).toEqual(["GET /a", "GET /a 2"]);
      const [{ messages: reads }] = await retrieveEndpoints(draft.key);
      expect(reads.map(({ message }) => message)).toEqual(
        messages.map(({ key }) => key),
      );
    });
  });

  it("should add a message from the context menu of an endpoint", async () => {
    const { draft } = await renderWithServer([
      await createEndpoint({ key: "ep1", path: "/a" }),
    ]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /\/a/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Add message" }));
    await screen.findByRole("treeitem", { name: /^GET \/a 2/ });
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0].messages).toHaveLength(2),
    );
  });

  it("should read a new message in a new ICD for an endpoint that reads none", async () => {
    const { draft } = await renderWithServer([
      http.readEndpointZ.parse({ key: "ep1", path: "/a" }),
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/a/ }));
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
    expect(format.messages.map(({ name }) => name)).toEqual(["GET /a"]);
    expect(ep.messages).toEqual([{ message: format.messages[0].key, bindings: [] }]);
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
      expect(
        (await client.icds.retrieve({ key: icdKey })).messages[0].payload.fields,
      ).toMatchObject([{ kind: "unsigned", startBit: 0, bitLength: 8 }]),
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

  it("should read a message of another ICD with each of its fields", async () => {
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
    };
    const shared = await client.icds.create({
      name: uniqueName("pump"),
      messages: [message],
    });
    const { draft } = await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    fireEvent.click(await findDialogTriggerByText("GET /data"));
    const dialogs = await screen.findAllByRole("dialog");
    const dialog = within(dialogs[dialogs.length - 1]);
    fireEvent.change(await dialog.findByPlaceholderText("Search message formats..."), {
      target: { value: shared.name },
    });
    // waitFor resolves a timer tick after its match. A render in that tick can replace
    // the option. A click in the callback goes to the option on the page.
    await waitFor(() => {
      const [match] = dialog
        .getAllByText(message.name)
        .filter((n) => n.parentElement?.textContent?.includes(shared.name));
      if (match == null) throw new Error(`no ${message.name} of ${shared.name}`);
      fireEvent.click(match);
    });
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0]).toMatchObject({
        icd: shared.key,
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
    await screen.findByRole("treeitem", { name: /^pressure/ });
    await screen.findByRole("treeitem", { name: /^mode/ });
  });

  it("should reveal the request body field when the method switches to POST", async () => {
    await renderWithServer();
    await addEndpoint();
    expect(screen.queryByLabelText(/^Body/)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "POST" }));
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
    const shared = await client.icds.create({
      name: uniqueName("pump"),
      messages: [
        {
          key: uuid.create(),
          name: long,
          payload: { format: "json", fields: [createField("pressure")] },
        },
      ],
    });
    await renderWithServer([ep]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    const dialog = await searchMessageFormats("GET /data", shared.name);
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
    await pickNewMessage("GET /data", "New JSON message");
    await waitFor(async () => {
      const [read] = await retrieveEndpoints(draft.key);
      const { messages } = await client.icds.retrieve({ key: icdKey });
      expect(messages).toHaveLength(2);
      expect(messages[1].payload).toEqual({ format: "json", fields: [] });
      expect(read.messages).toMatchObject([{ message: messages[1].key, bindings: [] }]);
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
    };
    const shared = await client.icds.create({
      name: uniqueName("pump"),
      messages: [message],
    });
    const { draft } = await renderWithServer([ep], [storedRead(ch, "/temperature")]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/data/ }));
    await pickMessageFormat("GET /data", message.name, shared.name);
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
      ...http.readEndpointZ.parse({ key: "ep2", method: "POST", path: "/query" }),
      icd: first.icd,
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
    const format = await findDialogTriggerByText("GET /data");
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

  it("should not give the index to the old time field when it reads again", async () => {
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
    const index = await retrieveChannel(sent.key);
    expect(index.isIndex).toBe(true);
    fireEvent.click(await findDialogTriggerByText("sent_at"));
    const dialogs = await screen.findAllByRole("dialog");
    fireEvent.click(within(dialogs[dialogs.length - 1]).getByText("logged_at"));
    await waitFor(async () => expect((await retrieveMessage()).time).toBe(logged.key));
    await deploy(container, draft.key);
    // The server still stores the index for /sent_at.
    fireEvent.click(await screen.findByRole("checkbox", { name: "Read sent_at" }));
    await waitFor(async () =>
      expect((await retrieveMessage()).bindings).toContainEqual(
        expect.objectContaining({ field: sent.key }),
      ),
    );
    await deploy(container, draft.key);
    expect((await retrieveChannel(sent.key)).isIndex).toBe(false);
    expect((await retrieveChannel(logged.key)).index).toBe(index.key);
    const reads = await retrieveReads(httpServer.key);
    // The server stores no index: each read channel holds its own.
    const held = await client.channels.retrieve(reads.map((r) => r.channel));
    expect(held.every((c) => (c.isIndex ? c.key : c.index) === index.key)).toBe(true);
    fireEvent.click(await screen.findByRole("button", { name: "Poll time" }));
    await waitFor(async () => expect((await retrieveMessage()).time).toBeUndefined());
    await deploy(container, draft.key);
    expect((await retrieveChannel(sent.key)).isIndex).toBe(false);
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
    const { container, draft } = await renderWithServer([
      await createEndpoint({
        key: "ep1",
        path: "/switched",
        method: "POST",
        body: '{"query": "latest"}',
        fields: [createField("temperature")],
      }),
      await createEndpoint({
        key: "ep2",
        path: "/kept",
        method: "POST",
        body: '{"query": "kept"}',
        fields: [createField("pressure")],
      }),
    ]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/switched/ }));
    await screen.findByDisplayValue('{"query": "latest"}');
    fireEvent.click(screen.getByRole("button", { name: "GET" }));
    await waitFor(() =>
      expect(screen.queryByDisplayValue('{"query": "latest"}')).toBeNull(),
    );
    const created = await deploy(container, draft.key);
    const endpoints = created.config.endpoints;
    expect(endpoints.find((e) => e.key === "ep1")?.body).toBe("");
    expect(endpoints.find((e) => e.key === "ep2")?.body).toBe('{"query": "kept"}');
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

/** @returns the JSON fields of the first message of an ICD. */
const retrieveFields = async (key: icd.Key): Promise<icd.JSONField[]> => {
  const [message] = (await client.icds.retrieve(key)).messages;
  return message.payload.format === "json" ? message.payload.fields : [];
};

describe("Add data", () => {
  it("should send the request of the endpoint to the server", async () => {
    const ep = await createEndpoint({
      key: "ep1",
      path: "/status",
      queryParams: [{ parameter: "limit", value: "10" }],
    });
    const { scan, httpServer } = await renderScanned([ep]);
    const { command } = await openAddData(scan, "/status");
    expect(command.args).toMatchObject({
      server: httpServer.key,
      endpoint: {
        method: "GET",
        path: "/status",
        queryParams: [{ parameter: "limit", value: "10" }],
      },
    });
  });

  it("should add the picked values to the message of the endpoint, indexed by the timestamp", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/status" });
    const icdKey = ep.icd;
    assertDefined(icdKey, "the endpoint reads no ICD");
    const { scan, draft } = await renderScanned([ep]);
    const { dialog } = await openAddData(scan, "/status");
    const time = await findValue(dialog, "/time");
    time.getByText("Index");
    fireEvent.click(dialog.getByRole("checkbox", { name: "Record /temp" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    const fields = await waitFor(async () => {
      const held = await retrieveFields(icdKey);
      expect(held).toMatchObject([
        { pointer: "/time", type: "timestamp", timeFormat: "unix_ns" },
        { pointer: "/temp", type: "float" },
      ]);
      return held;
    });
    await waitFor(async () => {
      const [{ messages }] = await retrieveEndpoints(draft.key);
      expect(messages[0].time).toBe(fields[0].key);
      expect(messages[0].bindings.map(({ field }) => field)).toEqual(
        fields.map(({ key }) => key),
      );
    });
  });

  it("should add a string value as a string field", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/status" });
    const icdKey = ep.icd;
    assertDefined(icdKey, "the endpoint reads no ICD");
    const { scan } = await renderScanned([ep]);
    const { dialog } = await openAddData(scan, "/status");
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Record /state" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(async () =>
      expect(await retrieveFields(icdKey)).toMatchObject([
        { pointer: "/time" },
        { pointer: "/state", type: "string" },
      ]),
    );
  });

  it("should lock a value that the endpoint reads and add no index to it", async () => {
    const ep = await createEndpoint({
      key: "ep1",
      path: "/status",
      fields: [createField("temp")],
    });
    const icdKey = ep.icd;
    assertDefined(icdKey, "the endpoint reads no ICD");
    const { scan, draft } = await renderScanned([ep]);
    const { dialog } = await openAddData(scan, "/status");
    (await findValue(dialog, "/temp")).getByText("In task");
    fireEvent.click(dialog.getByRole("checkbox", { name: "Record /state" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(async () => {
      expect(await retrieveFields(icdKey)).toMatchObject([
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
    const icdKey = ep.icd;
    assertDefined(icdKey, "the endpoint reads no ICD");
    const { scan, draft } = await renderScanned([ep]);
    const { dialog } = await openAddData(scan, "/status");
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Record /temp" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 1 field" }));
    await waitFor(async () => {
      const fields = await retrieveFields(icdKey);
      expect(fields.map(({ pointer }) => pointer)).toEqual(["/temp", "/time"]);
      const [{ messages }] = await retrieveEndpoints(draft.key);
      expect(messages[0].bindings.map(({ field }) => field)).toEqual([
        temp.key,
        fields[1].key,
      ]);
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
    expect(command.args).toMatchObject({ endpoint: { path: "/config" } });
    await findValue(dialog, "/rate");
  });

  it("should pick every free value of an endpoint from its box in the tree", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/status" });
    const icdKey = ep.icd;
    assertDefined(icdKey, "the endpoint reads no ICD");
    const { scan } = await renderScanned([ep]);
    const { dialog } = await openAddData(scan, "/status");
    await findValue(dialog, "/temp");
    fireEvent.click(dialog.getByRole("checkbox", { name: "Pick GET /status" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
    await waitFor(async () =>
      expect((await retrieveFields(icdKey)).map(({ pointer }) => pointer)).toEqual([
        "/time",
        "/temp",
        "/state",
      ]),
    );
  });

  it("should add the timestamp of a response whose only value it is", async () => {
    const ep = await createEndpoint({ key: "ep1", path: "/status" });
    const icdKey = ep.icd;
    assertDefined(icdKey, "the endpoint reads no ICD");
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
      const fields = await retrieveFields(icdKey);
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
    const icdKey = status.icd;
    assertDefined(icdKey, "the endpoint reads no ICD");
    const mirror: HTTP.Task.ReadEndpoint = { ...status, key: "ep2", path: "/mirror" };
    const { scan, draft } = await renderScanned([status, mirror]);
    const { dialog } = await openAddData(scan, "/status");
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Record /temp" }));
    await selectSource(dialog, scan, "/mirror");
    fireEvent.click(await dialog.findByRole("checkbox", { name: "Record /temp" }));
    fireEvent.click(dialog.getByRole("button", { name: "Add 2 fields" }));
    await waitFor(async () => {
      const fields = await retrieveFields(icdKey);
      expect(fields.map(({ pointer }) => pointer)).toEqual(["/time", "/temp"]);
      const keys = fields.map(({ key }) => key);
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

describe("cURL", () => {
  /** Renders a new read task on a new server, and captures its statuses. */
  const renderCapturing = async (endpoints: HTTP.Task.ReadEndpoint[] = []) => {
    const httpServer = await createHTTPServer(client);
    const draft = await createDraft(
      client,
      createReadConfig(httpServer.key, endpoints),
    );
    const statuses: Status.NotificationSpec[] = [];
    await renderRead({
      taskKey: draft.key,
      onStatuses: (next) => {
        statuses.length = 0;
        statuses.push(...next);
      },
    });
    return { httpServer, draft, statuses };
  };

  it("should fill in an endpoint from a cURL command pasted into its path", async () => {
    const { draft, statuses } = await renderCapturing();
    await addEndpoint();
    const allowed = pasteText(
      screen.getByLabelText(/^Path/),
      `curl -X POST 'https://api.example.com/rpc/Switch.Set?id=0' \\
        -H 'Content-Type: application/json' \\
        --data-raw '{"on":true}'`,
    );
    expect(allowed).toBe(false);
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0]).toMatchObject({
        method: "POST",
        path: "/rpc/Switch.Set",
        queryParams: [{ parameter: "id", value: "0" }],
        headers: [{ name: "Content-Type", value: "application/json" }],
        body: '{"on":true}',
      }),
    );
    expect(statuses).toEqual([]);
  });

  it("should leave the credentials of -u out of the endpoint", async () => {
    const { draft, statuses } = await renderCapturing();
    await addEndpoint();
    pasteText(
      screen.getByLabelText(/^Path/),
      "curl -u admin:hunter2 -d x=1 https://api.example.com/data",
    );
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "info",
          message: "Left out credentials of cURL command",
        }),
      ),
    );
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0]).toMatchObject({
        path: "/data",
        headers: [{ name: "Content-Type", value: "application/x-www-form-urlencoded" }],
        body: "x=1",
      }),
    );
    expect(JSON.stringify(await retrieveEndpoints(draft.key))).not.toContain("hunter2");
  });

  it("should warn of a cURL command that sends to another server", async () => {
    const { draft, statuses, httpServer } = await renderCapturing();
    await addEndpoint();
    pasteText(screen.getByLabelText(/^Path/), "curl http://other.local/status");
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "warning",
          message: "cURL command sends to another server",
        }),
      ),
    );
    await waitFor(async () =>
      expect((await retrieveEndpoints(draft.key))[0].path).toBe("/status"),
    );
    const server = await client.http.servers.retrieve({ key: httpServer.key });
    expect(server.address).toEqual(httpServer.address);
  });

  it("should refuse a cURL command whose method a read endpoint cannot send", async () => {
    const { draft, statuses } = await renderCapturing();
    await addEndpoint();
    pasteText(screen.getByLabelText(/^Path/), "curl -X PUT https://api.example.com/a");
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "error",
          message: "Failed to import cURL command",
          description: "A read endpoint sends GET or POST, and the command sends PUT.",
        }),
      ),
    );
    expect((await retrieveEndpoints(draft.key))[0]).toMatchObject({
      method: "GET",
      path: "",
    });
  });

  it("should leave out the body of a GET cURL command", async () => {
    const { draft, statuses } = await renderCapturing();
    await addEndpoint();
    pasteText(
      screen.getByLabelText(/^Path/),
      "curl -X GET -d x=1 https://api.example.com/a",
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
      expect((await retrieveEndpoints(draft.key))[0]).toMatchObject({
        method: "GET",
        path: "/a",
        headers: [],
        body: "",
      }),
    );
  });

  it("should let text that is not a cURL command paste into the path", async () => {
    const { statuses } = await renderCapturing();
    await addEndpoint();
    expect(pasteText(screen.getByLabelText(/^Path/), "/curl/status")).toBe(true);
    expect(statuses).toEqual([]);
  });

  it("should copy an endpoint as a cURL command", async () => {
    const writeText = stubClipboardWriteText();
    const ep = await createEndpoint({
      key: "ep1",
      method: "POST",
      path: "/rpc",
      queryParams: [{ parameter: "id", value: "0" }],
      headers: [{ name: "Accept", value: "application/json" }],
      body: '{"on":true}',
    });
    await renderCapturing([ep]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /\/rpc/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Copy as cURL" }));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(
        [
          "curl -X POST 'https://api.example.com/rpc?id=0' \\",
          "  -H 'Accept: application/json' \\",
          "  -H 'Content-Type: application/json' \\",
          `  --data-raw '{"on":true}'`,
        ].join("\n"),
      ),
    );
  });

  it("should copy an endpoint as a cURL command in a preview", async () => {
    const writeText = stubClipboardWriteText();
    const httpServer = await createHTTPServer(client);
    const draft = await createDraft(
      client,
      createReadConfig(httpServer.key, [
        await createEndpoint({ key: "ep1", path: "/a" }),
      ]),
    );
    // A preview never turns editable, so the spec does not wait for that.
    await renderTaskFormTab(HTTP.Task.FORMS[HTTP.Task.READ_TYPE], {
      client,
      as: await createTestClientWithRole(client, "Viewer"),
      taskKey: draft.key,
    });
    fireEvent.click(await screen.findByRole("treeitem", { name: /\/a/ }));
    await screen.findByText("Request");
    expect(
      screen.queryByText("Paste a cURL command to fill in the endpoint."),
    ).toBeNull();
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /\/a/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Copy as cURL" }));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith("curl https://api.example.com/a"),
    );
  });

  it("should offer no copy for two endpoints", async () => {
    await renderCapturing([
      await createEndpoint({ key: "ep1", path: "/a" }),
      await createEndpoint({ key: "ep2", path: "/b" }),
    ]);
    const first = await screen.findByRole("treeitem", { name: /\/a/ });
    const second = await screen.findByRole("treeitem", { name: /\/b/ });
    // The form selects the first endpoint, so a click on it would clear it.
    fireEvent.click(second);
    fireEvent.keyDown(window, { key: "Control", ctrlKey: true });
    fireEvent.click(first, { ctrlKey: true });
    fireEvent.keyUp(window, { key: "Control" });
    fireEvent.contextMenu(second);
    await screen.findByRole("menuitem", { name: "Disable" });
    expect(screen.queryByRole("menuitem", { name: "Copy as cURL" })).toBeNull();
  });
});
