// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { http, type rack, type secret, type task, TimeSpan } from "@synnaxlabs/client";
import { createRunningRack, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterAll, describe, expect, it } from "vitest";

import { HTTP } from "@/feature/http";
import { pasteHost } from "@/platform/address/testutil";
import { Device } from "@/platform/device";
import { createScanTask, submitAndPassTest } from "@/platform/device/testutil";
import { findButton, pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { createSecret } from "@/platform/secret/testutil";
import {
  answerNextCommand,
  commitFieldInput,
  selectFromDropdown,
} from "@/platform/task/testutil";
import { findDialogTriggerByText, getInputItem, openSection } from "@/testutil";

const client = createTestClient();

const TEST_CONNECTION = { type: Device.TEST_CONNECTION_COMMAND_TYPE };

const createHTTPScanTask = async (rack: rack.Key): Promise<task.Task> =>
  await createScanTask(client, { type: HTTP.Device.SCAN_TYPE, rack });

/** Submits the form, then passes its connection test on the rack. */
const submitAndPass = async (rack: rack.Key): Promise<task.Command> =>
  await submitAndPassTest(client, await createHTTPScanTask(rack));

describe("HTTP.Server.useConnectModal", () => {
  const created: http.server.Key[] = [];
  const secrets: secret.Key[] = [];
  afterAll(async () => {
    await client.http.servers.delete(created);
    await client.secrets.delete(secrets);
  });
  // A running rack lets the form connect. Call it inside a test.
  const createServer = async (
    fields: Partial<http.server.New> = {},
  ): Promise<http.server.Server> => {
    const rack = await createRunningRack(client, "http");
    const server = await client.http.servers.create({
      rack: rack.key,
      name: uniqueName("http_server"),
      address: { host: "api.example.com", port: 8443 },
      ...fields,
    });
    created.push(server.key);
    return server;
  };

  it("should populate the form from an existing server", async () => {
    const server = await createServer({ basePath: "/v2" });
    await renderModalOpener(HTTP.Server.useConnectModal, [{ deviceKey: server.key }], {
      client,
    });
    await screen.findByDisplayValue(server.name);
    expect(screen.getByDisplayValue("api.example.com")).toBeTruthy();
    expect(screen.getByDisplayValue("8443")).toBeTruthy();
    expect(screen.getByDisplayValue("/v2")).toBeTruthy();
  });

  it("should say what the closed sections of a server hold", async () => {
    const server = await createServer({
      timeout: TimeSpan.milliseconds(100),
      maxConcurrentRequests: 1,
    });
    await renderModalOpener(HTTP.Server.useConnectModal, [{ deviceKey: server.key }], {
      client,
    });
    await screen.findByRole("button", { name: "Timing 100ms timeout 1 changed" });
    screen.getByRole("button", { name: "Requests 1 at once 1 changed" });
  });

  it("should start the cursor on the name", async () => {
    await renderModalOpener(HTTP.Server.useConnectModal, [{}], { client });
    expect(await screen.findByLabelText("Name")).toHaveFocus();
  });

  it("should create a server in the typed table", async () => {
    const rack = await createRunningRack(client, "http");
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByLabelText("Name"), {
      target: { value: uniqueName("http_server") },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "weather.example.com" },
    });
    await submitAndPass(rack.key);
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    created.push(key);
    const server = await client.http.servers.retrieve({ key });
    expect(server.rack).toBe(rack.key);
    expect(server.address.host).toBe("weather.example.com");
    expect(server.transport.type).toBe("tls");
    expect(server.auth.type).toBe("none");
  });

  it("should write only the changed fields of an existing server", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    const name = uniqueName("renamed");
    fireEvent.change(await screen.findByDisplayValue(server.name), {
      target: { value: name },
    });
    pressSubmit();
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.name).toBe(name);
    expect(stored.address).toEqual(server.address);
  });

  it("should suggest a certificate name for a server with no name", async () => {
    await renderModalOpener(HTTP.Server.useConnectModal, [{}], { client });
    await screen.findByText("Trust");
    fireEvent.click(await findDialogTriggerByText("No certificate"));
    fireEvent.click(await screen.findByText("Create certificate"));
    const input = await screen.findByLabelText("Certificate name");
    expect(input).toHaveProperty("value", "HTTP server client certificate");
  });

  it("should hide the TLS fields with no encryption", async () => {
    await renderModalOpener(HTTP.Server.useConnectModal, [{}], { client });
    expect(await screen.findByText("Trust")).toBeTruthy();
    fireEvent.click(within(getInputItem("Encryption")).getByText("None"));
    await waitFor(() => expect(screen.queryByText("Trust")).toBeNull());
  });

  it("should read a timeout typed alone as seconds", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await screen.findByDisplayValue(server.name);
    await openSection("Timing");
    commitFieldInput(screen.getByLabelText<HTMLInputElement>("Timeout"), "30");
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.timeout).toBe(TimeSpan.seconds(30).nanoseconds);
  });

  it("should keep a concurrent edit to another field", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    fireEvent.change(await screen.findByDisplayValue("api.example.com"), {
      target: { value: "gateway.example.com" },
    });
    const renamed = uniqueName("renamed");
    await createTestClient().http.servers.dispatch(
      server.key,
      http.server.set({ path: ["name"], value: renamed }),
    );
    await screen.findByDisplayValue(renamed);
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.name).toBe(renamed);
    expect(stored.address.host).toBe("gateway.example.com");
  });

  it("should ask for a name when a new server has none", async () => {
    const rack = await createRunningRack(client, "http");
    await renderModalOpener(HTTP.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    const name = await screen.findByLabelText<HTMLInputElement>("Name");
    expect(name.value).toBe("");
    pressSubmit();
    expect(await screen.findByText("Name is required")).toBeTruthy();
  });

  it("should show the default port of the transport", async () => {
    const rack = await createRunningRack(client, "http");
    await renderModalOpener(HTTP.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    await screen.findByPlaceholderText("443");
    fireEvent.click(within(getInputItem("Encryption")).getByText("None"));
    expect(await screen.findByPlaceholderText("80")).toBeTruthy();
  });

  it("should show what an empty field gets in place of an example", async () => {
    const rack = await createRunningRack(client, "http");
    await renderModalOpener(HTTP.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    const host = await screen.findByLabelText<HTMLInputElement>(/^Host/);
    expect(host.placeholder).toBe("");
    const basePath = screen.getByLabelText<HTMLInputElement>(/^Base path/);
    expect(basePath.placeholder).toBe("None");
  });

  it("should clear the port back to the transport default", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    commitFieldInput(await screen.findByDisplayValue<HTMLInputElement>("8443"), "");
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.address.port).toBeUndefined();
  });

  it("should keep the API key when it moves to a query parameter", async () => {
    const key = await createSecret(client, secrets);
    const server = await createServer({
      auth: { type: "api_key_header", key: key.key, header: "X-API-Key" },
    });
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await screen.findByDisplayValue("X-API-Key");
    fireEvent.click(screen.getByText("API key (query)"));
    fireEvent.change(await screen.findByLabelText(/^Parameter \*/), {
      target: { value: "api_key" },
    });
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.auth).toEqual({
      type: "api_key_query_param",
      key: key.key,
      parameter: "api_key",
    });
  });

  it("should show and keep the bearer token secret of a server", async () => {
    const token = await createSecret(client, secrets);
    const server = await createServer({ auth: { type: "bearer", token: token.key } });
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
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
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.auth).toEqual({ type: "bearer", token: token.key });
  });

  it("should save a basic auth user name with its password secret", async () => {
    const password = await createSecret(client, secrets);
    const server = await createServer({
      auth: { type: "basic", username: "ops", password: password.key },
    });
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    expect(await screen.findByText(password.name)).toBeTruthy();
    fireEvent.change(screen.getByDisplayValue("ops"), { target: { value: "admin" } });
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.auth).toEqual({
      type: "basic",
      username: "admin",
      password: password.key,
    });
  });

  it("should ask for a username and password secret for basic auth", async () => {
    await renderModalOpener(HTTP.Server.useConnectModal, [{}], { client });
    fireEvent.click(await screen.findByText("Username"));
    expect(await screen.findByLabelText(/^Username/)).toBeTruthy();
    expect(screen.getByText("Password")).toBeTruthy();
    expect(await findDialogTriggerByText("No secret")).toBeTruthy();
  });

  it("should save basic auth with no password", async () => {
    const rack = await createRunningRack(client, "http");
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByLabelText("Name"), {
      target: { value: uniqueName("http_server") },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "weather.example.com" },
    });
    fireEvent.click(screen.getByText("Username"));
    fireEvent.change(await screen.findByLabelText(/^Username/), {
      target: { value: "ops" },
    });
    await submitAndPass(rack.key);
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    created.push(key);
    const server = await client.http.servers.retrieve({ key });
    expect(server.auth).toEqual({ type: "basic", username: "ops" });
  });

  it("should keep the username and password when the login changes to Digest", async () => {
    const password = await createSecret(client, secrets);
    const server = await createServer({
      auth: { type: "basic", username: "ops", password: password.key },
    });
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await screen.findByText(password.name);
    fireEvent.click(screen.getByText("Username (Digest)"));
    expect(await screen.findByDisplayValue("ops")).toBeTruthy();
    expect(await screen.findByText(password.name)).toBeTruthy();
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.auth).toEqual({
      type: "digest",
      username: "ops",
      password: password.key,
    });
  });

  it("should show the Digest login of a server and change it to basic", async () => {
    const server = await createServer({ auth: { type: "digest", username: "ops" } });
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    expect(await screen.findByDisplayValue("ops")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Username" }));
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.auth).toEqual({ type: "basic", username: "ops" });
  });

  it("should save no password once the user clears it", async () => {
    const password = await createSecret(client, secrets);
    const server = await createServer({
      auth: { type: "basic", username: "ops", password: password.key },
    });
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    fireEvent.keyDown(await findDialogTriggerByText(password.name), { key: "Delete" });
    await findDialogTriggerByText("No secret");
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.auth).toEqual({ type: "basic", username: "ops" });
  });

  describe("connection test", () => {
    // A server on a running rack with a scan task that answers the test.
    const createScannedServer = async (fields: Partial<http.server.New> = {}) => {
      const server = await createServer(fields);
      return { server, scan: await createHTTPScanTask(server.rack) };
    };

    it("should send a server with no secret without a grant", async () => {
      const { server, scan } = await createScannedServer();
      const { result } = await renderModalOpener(
        HTTP.Server.useConnectModal,
        [{ deviceKey: server.key }],
        { client },
      );
      await screen.findByDisplayValue(server.name);
      const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
      pressSubmit();
      const cmd = await answered;
      expect(cmd.args).not.toHaveProperty("grant");
      expect(cmd.args).toMatchObject({
        server: { name: server.name, address: { host: "api.example.com" } },
      });
      expect(await result()).toBe(server.key);
    });

    it("should send the secret of a server through a grant", async () => {
      const token = await createSecret(client, secrets);
      const { server, scan } = await createScannedServer({
        auth: { type: "bearer", token: token.key },
      });
      const { result } = await renderModalOpener(
        HTTP.Server.useConnectModal,
        [{ deviceKey: server.key }],
        { client },
      );
      await screen.findByText(token.name);
      const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
      pressSubmit();
      expect((await answered).args).toEqual({ grant: expect.any(String) });
      expect(await result()).toBe(server.key);
    });

    it("should send a Digest password through a grant", async () => {
      const password = await createSecret(client, secrets);
      const { server, scan } = await createScannedServer({
        auth: { type: "digest", username: "ops", password: password.key },
      });
      const { result } = await renderModalOpener(
        HTTP.Server.useConnectModal,
        [{ deviceKey: server.key }],
        { client },
      );
      await screen.findByText(password.name);
      const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
      pressSubmit();
      expect((await answered).args).toEqual({ grant: expect.any(String) });
      expect(await result()).toBe(server.key);
    });

    it("should save a server that fails the test only on Save anyway", async () => {
      const { server, scan } = await createScannedServer();
      const { result } = await renderModalOpener(
        HTTP.Server.useConnectModal,
        [{ deviceKey: server.key }],
        { client },
      );
      fireEvent.change(await screen.findByDisplayValue("api.example.com"), {
        target: { value: "offline.example.com" },
      });
      const { answered } = await answerNextCommand(client, scan, {
        ...TEST_CONNECTION,
        variant: "error",
        message: "Failed to reach server",
      });
      pressSubmit();
      await answered;
      await screen.findByText("Failed to reach server");
      const retrieve = async () =>
        await client.http.servers.retrieve({ key: server.key });
      expect((await retrieve()).address.host).toBe("api.example.com");
      fireEvent.click(findButton("Save anyway"));
      expect(await result()).toBe(server.key);
      expect((await retrieve()).address.host).toBe("offline.example.com");
    });
  });

  describe("after a failed test", () => {
    const failWith = async (reply: Parameters<typeof answerNextCommand>[2]) => {
      const server = await createServer();
      const scan = await createHTTPScanTask(server.rack);
      await renderModalOpener(
        HTTP.Server.useConnectModal,
        [{ deviceKey: server.key }],
        { client },
      );
      await screen.findByDisplayValue(server.name);
      const { answered } = await answerNextCommand(client, scan, {
        ...TEST_CONNECTION,
        variant: "error",
        message: "Health check failed",
        ...reply,
      });
      pressSubmit();
      await answered;
      await screen.findByText("Health check failed");
    };

    it("should open the health check that the server failed", async () => {
      await failWith({ data: { healthCheckFailed: true } });
      expect(await screen.findByLabelText(/^Request/)).toBeTruthy();
    });

    it("should leave the health check closed after any other failure", async () => {
      await failWith({});
      expect(screen.queryByLabelText(/^Request/)).toBeNull();
    });
  });

  it("should show the health check of an existing server", async () => {
    const server = await createServer({
      healthCheck: {
        method: "POST",
        path: "/ping",
        response: {
          pointer: "/status",
          expectedValueType: "string",
          expectedValue: "ok",
        },
      },
    });
    await renderModalOpener(HTTP.Server.useConnectModal, [{ deviceKey: server.key }], {
      client,
    });
    await screen.findByDisplayValue(server.name);
    await openSection("Health check");
    expect(screen.getByDisplayValue("/ping")).toBeTruthy();
    expect(screen.getByDisplayValue("/status")).toBeTruthy();
    expect(screen.getByDisplayValue("ok")).toBeTruthy();
  });

  it("should save an expected health check value", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await screen.findByDisplayValue(server.name);
    await openSection("Health check");
    fireEvent.click(await screen.findByText("Expected value"));
    fireEvent.change(await screen.findByLabelText(/^JSON pointer/), {
      target: { value: "/state" },
    });
    fireEvent.change(screen.getByLabelText(/^Expected value/), {
      target: { value: "up" },
    });
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.healthCheck.response).toEqual({
      pointer: "/state",
      expectedValueType: "string",
      expectedValue: "up",
    });
  });

  it("should name the request in the closed health check section", async () => {
    await renderModalOpener(HTTP.Server.useConnectModal, [{}], { client });
    await screen.findByRole("button", { name: "Health check GET base path" });
    await openSection("Health check");
    fireEvent.change(await screen.findByLabelText(/^Request/), {
      target: { value: "/ready" },
    });
    fireEvent.click(screen.getByText("Expected value"));
    fireEvent.click(screen.getByRole("button", { name: "Health check" }));
    expect(
      await screen.findByRole("button", {
        name: "Health check GET /ready, expects a value 2 changed",
      }),
    ).toBeTruthy();
  });

  it("should accept any successful response again", async () => {
    await renderModalOpener(HTTP.Server.useConnectModal, [{}], { client });
    await openSection("Health check");
    fireEvent.click(await screen.findByText("Expected value"));
    expect(await screen.findByLabelText(/^JSON pointer/)).toBeTruthy();
    fireEvent.click(screen.getByText("Any success"));
    await waitFor(() => expect(screen.queryByLabelText(/^JSON pointer/)).toBeNull());
  });

  it("should ask for the JSON pointer of an expected value", async () => {
    const rack = await createRunningRack(client, "http");
    await renderModalOpener(HTTP.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(await screen.findByLabelText("Name"), {
      target: { value: uniqueName("http_server") },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "weather.example.com" },
    });
    await openSection("Health check");
    fireEvent.click(await screen.findByText("Expected value"));
    // A required field has a mark and no placeholder.
    expect(await screen.findByLabelText("JSON pointer *")).toHaveProperty(
      "placeholder",
      "",
    );
    pressSubmit();
    const field = getInputItem("JSON pointer");
    expect(await within(field).findByText("JSON pointer is required")).toBeTruthy();
  });

  it("should save a number and a boolean as the expected value", async () => {
    const server = await createServer({
      healthCheck: {
        response: { pointer: "/count", expectedValueType: "number", expectedValue: 3 },
      },
    });
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await openSection("Health check");
    expect(await screen.findByDisplayValue("3")).toBeTruthy();
    fireEvent.click(screen.getByText("Boolean"));
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.healthCheck.response).toEqual({
      pointer: "/count",
      expectedValueType: "boolean",
      expectedValue: true,
    });
  });

  it("should save the health check method, path, and header", async () => {
    const server = await createServer({
      healthCheck: { headers: [{ name: "Accept", value: "text/plain" }] },
    });
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await openSection("Health check");
    fireEvent.change(await screen.findByDisplayValue("text/plain"), {
      target: { value: "application/json" },
    });
    fireEvent.change(screen.getByLabelText(/^Request/), {
      target: { value: "/ready" },
    });
    await selectFromDropdown("GET", "HEAD");
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.healthCheck).toMatchObject({
      method: "HEAD",
      path: "/ready",
      headers: [{ name: "Accept", value: "application/json" }],
    });
  });

  it("should show the body only for a method that sends one", async () => {
    await renderModalOpener(HTTP.Server.useConnectModal, [{}], { client });
    await openSection("Health check");
    await screen.findByLabelText(/^Request/);
    expect(screen.queryByLabelText(/^Body/)).toBeNull();
    await selectFromDropdown("GET", "POST");
    expect(await screen.findByLabelText(/^Body/)).toBeTruthy();
  });

  it("should clear the body and expected value for HEAD", async () => {
    const server = await createServer({
      healthCheck: {
        method: "POST",
        body: '{"check": "ping"}',
        response: {
          pointer: "/status",
          expectedValueType: "string",
          expectedValue: "ok",
        },
      },
    });
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await openSection("Health check");
    await screen.findByDisplayValue("/status");
    await selectFromDropdown("POST", "HEAD");
    await waitFor(() => expect(screen.queryByText("Expected value")).toBeNull());
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.healthCheck.body).toBe("");
    expect(stored.healthCheck.response).toBeUndefined();
  });

  it("should clear a stored expected response", async () => {
    const server = await createServer({
      healthCheck: {
        response: {
          pointer: "/status",
          expectedValueType: "string",
          expectedValue: "ok",
        },
      },
    });
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await openSection("Health check");
    expect(await screen.findByDisplayValue("/status")).toBeTruthy();
    fireEvent.click(screen.getByText("Any success"));
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.healthCheck.response).toBeUndefined();
  });

  it("should save a null expected value at the same pointer", async () => {
    const server = await createServer({
      healthCheck: {
        response: { pointer: "/count", expectedValueType: "number", expectedValue: 3 },
      },
    });
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await openSection("Health check");
    expect(await screen.findByDisplayValue("3")).toBeTruthy();
    fireEvent.click(screen.getByText("Null"));
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.healthCheck.response).toEqual({
      pointer: "/count",
      expectedValueType: "null",
    });
  });

  it("should save the health check query parameters and body", async () => {
    const server = await createServer({
      healthCheck: {
        method: "POST",
        queryParams: [{ parameter: "probe", value: "shallow" }],
      },
    });
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    await openSection("Health check");
    fireEvent.change(await screen.findByDisplayValue("shallow"), {
      target: { value: "deep" },
    });
    fireEvent.change(screen.getByLabelText(/^Body/), {
      target: { value: '{"check": "all"}' },
    });
    await submitAndPass(server.rack);
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.healthCheck).toMatchObject({
      queryParams: [{ parameter: "probe", value: "deep" }],
      body: '{"check": "all"}',
    });
  });

  it("should fill the connection from a pasted URL", async () => {
    await renderModalOpener(HTTP.Server.useConnectModal, [{}], { client });
    await screen.findByText("Trust");
    pasteHost("http://gateway.example.com:8080/v2");
    await waitFor(() => expect(screen.queryByText("Trust")).toBeNull());
    expect(screen.getByLabelText(/^Host/)).toHaveValue("gateway.example.com");
    expect(screen.getByLabelText(/^Port/)).toHaveValue("8080");
    expect(screen.getByLabelText(/^Base path/)).toHaveValue("/v2");
  });
});
