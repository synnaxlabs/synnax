// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, type secret, type task, websocket } from "@synnaxlabs/client";
import { createRunningRack, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterAll, describe, expect, it } from "vitest";

import { WebSocket } from "@/feature/websocket";
import { pasteHost } from "@/platform/address/testutil";
import { createTestSink } from "@/platform/analytics/testutil";
import { createScanTask, submitAndPassTest } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { createSecret } from "@/platform/secret/testutil";
import { commitFieldInput } from "@/platform/task/testutil";
import { getInputItem, openSection } from "@/testutil";

const client = createTestClient();

/** Submits the form, then passes its connection test on the rack. */
const submitAndPass = async (rack: rack.Key): Promise<task.Command> =>
  await submitAndPassTest(
    client,
    await createScanTask(client, { type: WebSocket.Server.SCAN_TYPE, rack }),
  );

describe("WebSocket.Server.useConnectModal", () => {
  const created: websocket.server.Key[] = [];
  const secrets: secret.Key[] = [];
  afterAll(async () => {
    await client.websocket.servers.delete(created);
    await client.secrets.delete(secrets);
  });
  // A running rack lets the form connect. Call it inside a test.
  const createServer = async (
    fields: Partial<websocket.server.New> = {},
  ): Promise<websocket.server.Server> => {
    const rack = await createRunningRack(client, WebSocket.Server.INTEGRATION_KEY);
    const server = await client.websocket.servers.create({
      rack: rack.key,
      name: uniqueName("websocket_server"),
      address: { host: "feed.example.com", port: 8443 },
      ...fields,
    });
    created.push(server.key);
    return server;
  };

  it("should populate the form from an existing server", async () => {
    const server = await createServer({
      path: "/stream",
      query: [{ parameter: "topic", value: "temps" }],
      headers: [{ name: "Sec-WebSocket-Protocol", value: "graphql-transport-ws" }],
      maxMessageSize: 65536,
    });
    await renderModalOpener(
      WebSocket.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await screen.findByDisplayValue(server.name);
    expect(screen.getByDisplayValue("feed.example.com")).toBeTruthy();
    expect(screen.getByDisplayValue("8443")).toBeTruthy();
    expect(screen.getByDisplayValue("/stream")).toBeTruthy();
    screen.getByRole("button", {
      name: "Headers and query parameters 1 header, 1 query parameter 2 changed",
    });
    screen.getByRole("button", { name: "Messages up to 65536 bytes 1 changed" });
    await openSection("Headers and query parameters");
    expect(screen.getByDisplayValue("temps")).toBeTruthy();
    expect(screen.getByDisplayValue("graphql-transport-ws")).toBeTruthy();
    await openSection("Messages");
    expect(screen.getByDisplayValue("65536")).toBeTruthy();
  });

  it("should start the cursor on the name", async () => {
    await renderModalOpener(WebSocket.Server.useConnectModal, [{}], { client });
    expect(await screen.findByLabelText("Name")).toHaveFocus();
  });

  it("should create a server with the trimmed host and report it", async () => {
    const rack = await createRunningRack(client, WebSocket.Server.INTEGRATION_KEY);
    const analytics = createTestSink();
    const { result } = await renderModalOpener(
      WebSocket.Server.useConnectModal,
      [{ rack: rack.key }],
      { client, analytics },
    );
    const name = uniqueName("websocket");
    fireEvent.change(await screen.findByPlaceholderText("Server name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: " feed.example.com\n" },
    });
    const { args } = await submitAndPass(rack.key);
    expect(args).toMatchObject({
      device: { name, rack: rack.key, address: { host: "feed.example.com" } },
    });
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    created.push(key);
    expect(await client.websocket.servers.retrieve({ key })).toMatchObject({
      name,
      rack: rack.key,
      address: { host: "feed.example.com" },
      transport: { type: "tls" },
      path: "",
      query: [],
      auth: { type: "none" },
      headers: [],
      maxMessageSize: 16 * 1024 * 1024,
    });
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("device_connected", {
        integration: "websocket",
      }),
    );
  });

  it("should write only the changed fields of an existing server", async () => {
    const server = await createServer({ path: "/stream" });
    const { result } = await renderModalOpener(
      WebSocket.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    fireEvent.change(await screen.findByDisplayValue("/stream"), {
      target: { value: "/v2/stream" },
    });
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.websocket.servers.retrieve({ key: server.key });
    expect(stored.name).toBe(server.name);
    expect(stored.path).toBe("/v2/stream");
    expect(stored.address).toEqual(server.address);
  });

  it("should keep a concurrent edit to another field", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      WebSocket.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    fireEvent.change(await screen.findByDisplayValue("feed.example.com"), {
      target: { value: "feed2.example.com" },
    });
    const renamed = uniqueName("renamed");
    await createTestClient().websocket.servers.dispatch(
      server.key,
      websocket.server.set({ path: ["name"], value: renamed }),
    );
    await screen.findByDisplayValue(renamed);
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.websocket.servers.retrieve({ key: server.key });
    expect(stored.name).toBe(renamed);
    expect(stored.address.host).toBe("feed2.example.com");
  });

  it("should show that a blank host is required at its input", async () => {
    const rack = await createRunningRack(client, WebSocket.Server.INTEGRATION_KEY);
    await renderModalOpener(WebSocket.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(await screen.findByPlaceholderText("Server name"), {
      target: { value: uniqueName("websocket") },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), { target: { value: "   " } });
    pressSubmit();
    expect(await screen.findByText("Host is required")).toBeTruthy();
  });

  it("should hide the TLS fields with no encryption", async () => {
    await renderModalOpener(WebSocket.Server.useConnectModal, [{}], { client });
    expect(await screen.findByText("Trust")).toBeTruthy();
    fireEvent.click(within(getInputItem("Encryption")).getByText("None"));
    await waitFor(() => expect(screen.queryByText("Trust")).toBeNull());
  });

  it("should show the default port of the transport", async () => {
    await renderModalOpener(WebSocket.Server.useConnectModal, [{}], { client });
    await screen.findByPlaceholderText("443");
    fireEvent.click(within(getInputItem("Encryption")).getByText("None"));
    expect(await screen.findByPlaceholderText("80")).toBeTruthy();
  });

  it("should show that an empty path requests the root", async () => {
    await renderModalOpener(WebSocket.Server.useConnectModal, [{}], { client });
    const path = await screen.findByLabelText<HTMLInputElement>(/^Path/);
    expect(path.placeholder).toBe("/");
  });

  it("should show and keep the bearer token secret of a server", async () => {
    const token = await createSecret(client, secrets);
    const server = await createServer({ auth: { type: "bearer", token: token.key } });
    const { result } = await renderModalOpener(
      WebSocket.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    expect(await screen.findByText(token.name)).toBeTruthy();
    const name = uniqueName("renamed");
    fireEvent.change(screen.getByDisplayValue(server.name), {
      target: { value: name },
    });
    pressSubmit();
    expect(await result()).toBe(server.key);
    const stored = await client.websocket.servers.retrieve({ key: server.key });
    expect(stored.auth).toEqual({ type: "bearer", token: token.key });
  });

  it("should offer no Digest method for a username", async () => {
    const server = await createServer({ auth: { type: "basic", username: "ops" } });
    await renderModalOpener(
      WebSocket.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    expect(await screen.findByDisplayValue("ops")).toBeTruthy();
    expect(screen.queryByText("Digest")).toBeNull();
  });

  it("should keep the API key when it moves to a query parameter", async () => {
    const key = await createSecret(client, secrets);
    const server = await createServer({
      auth: { type: "api_key_header", key: key.key, header: "X-API-Key" },
    });
    const { result } = await renderModalOpener(
      WebSocket.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await screen.findByDisplayValue("X-API-Key");
    fireEvent.click(screen.getByText("Query parameter"));
    fireEvent.change(await screen.findByLabelText(/^Name \*/), {
      target: { value: "token" },
    });
    const { args } = await submitAndPass(server.rack);
    expect(args).toEqual({ grant: expect.any(String) });
    expect(await result()).toBe(server.key);
    const stored = await client.websocket.servers.retrieve({ key: server.key });
    expect(stored.auth).toEqual({
      type: "api_key_query_param",
      key: key.key,
      parameter: "token",
    });
  });

  it("should save the headers and query parameters", async () => {
    const server = await createServer({
      query: [{ parameter: "topic", value: "temps" }],
      headers: [{ name: "Sec-WebSocket-Protocol", value: "json" }],
    });
    const { result } = await renderModalOpener(
      WebSocket.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await openSection("Headers and query parameters");
    fireEvent.change(await screen.findByDisplayValue("temps"), {
      target: { value: "pressures" },
    });
    fireEvent.change(screen.getByDisplayValue("json"), {
      target: { value: "graphql-transport-ws" },
    });
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.websocket.servers.retrieve({ key: server.key });
    expect(stored.query).toEqual([{ parameter: "topic", value: "pressures" }]);
    expect(stored.headers).toEqual([
      { name: "Sec-WebSocket-Protocol", value: "graphql-transport-ws" },
    ]);
  });

  it("should read a maximum message size typed with a unit", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      WebSocket.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await openSection("Messages");
    commitFieldInput(
      await screen.findByDisplayValue<HTMLInputElement>(String(16 * 1024 * 1024)),
      "512 KiB",
    );
    await screen.findByDisplayValue("524288");
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.websocket.servers.retrieve({ key: server.key });
    expect(stored.maxMessageSize).toBe(512 * 1024);
  });

  it("should clamp a maximum message size to its bounds", async () => {
    await renderModalOpener(WebSocket.Server.useConnectModal, [{}], { client });
    await openSection("Messages");
    const input = await screen.findByDisplayValue<HTMLInputElement>(
      String(16 * 1024 * 1024),
    );
    commitFieldInput(input, "1 GiB");
    expect(await screen.findByDisplayValue(String(256 * 1024 * 1024))).toBeTruthy();
  });

  it("should fill the connection from a pasted URL", async () => {
    await renderModalOpener(WebSocket.Server.useConnectModal, [{}], { client });
    await screen.findByText("Trust");
    pasteHost("ws://feed.example.com:8080/stream");
    await waitFor(() => expect(screen.queryByText("Trust")).toBeNull());
    expect(screen.getByLabelText(/^Host/)).toHaveValue("feed.example.com");
    expect(screen.getByLabelText(/^Port/)).toHaveValue("8080");
    expect(screen.getByLabelText(/^Path/)).toHaveValue("/stream");
  });
});
