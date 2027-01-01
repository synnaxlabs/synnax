// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, task, TimeSpan } from "@synnaxlabs/client";
import {
  CERTIFICATE,
  createRunningRack,
  createTestClient,
  createTestClientWithRole,
} from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { binary } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { SERVER_CERTIFICATE } from "@/feature/opcua/testutil";
import { createTestSink } from "@/platform/analytics/testutil";
import { Device } from "@/platform/device";
import {
  findButton,
  findLastButton,
  pressSubmit,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { findOption } from "@/platform/picker/testutil";
import {
  answerCommand,
  answerNextCommand,
  awaitCommand,
  commitFieldInput,
} from "@/platform/task/testutil";
import {
  captureBrowserDownloads,
  findDialogTriggerByText,
  getBySelector,
  getIconButton,
  getInputBounds,
  getInputItem,
  isPlutoDisabled,
  openSection,
  pickOption,
  resizePage,
} from "@/testutil";

const client = createTestClient();

const TEST_CONNECTION = { type: Device.TEST_CONNECTION_COMMAND_TYPE };

const DEPRECATED_POLICY_WARNING =
  "This policy uses SHA-1, which is not safe. Select a SHA-256 policy if the server supports one.";

const openOnRunningRack = async (
  createParams?: (key: rack.Key) => Promise<Device.ConnectParams>,
  as = client,
) => {
  const running = await createRunningRack(client, "opc");
  const scan = await running.createTask({
    name: uniqueName("opcua_scan"),
    type: OPCUA.Device.SCAN_TYPE,
    config: {},
  });
  const analytics = createTestSink();
  const { result } = await renderModalOpener(
    OPCUA.Server.useConnectModal,
    [(await createParams?.(running.key)) ?? { rack: running.key }],
    { client: as, analytics },
  );
  const endpoint = await screen.findByLabelText(/^Endpoint/);
  fireEvent.change(endpoint, { target: { value: "opc.tcp://plc:4840" } });
  if (createParams == null)
    fireEvent.change(screen.getByLabelText("Name"), {
      target: { value: uniqueName("opcua_server") },
    });
  return { scan, result, analytics };
};

const DRIVER_CERTIFICATE: OPCUA.Device.CertificateInfo = {
  ...SERVER_CERTIFICATE,
  subject: "CN=Synnax Driver",
  thumbprint: "0123456789ABCDEF0123456789ABCDEF01234567",
  notAfter: "2029-01-15T00:00:00Z",
};

const NEXT_DRIVER_CERTIFICATE: OPCUA.Device.CertificateInfo = {
  ...DRIVER_CERTIFICATE,
  thumbprint: "89ABCDEF0123456789ABCDEF0123456789ABCDEF",
  notAfter: "2032-01-15T00:00:00Z",
};

const DRIVER_THUMBPRINT = "01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67";

const NEXT_DRIVER_THUMBPRINT =
  "89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF";

const SERVER_THUMBPRINT = "FF:65:16:FC:E0:22:F9:7F:23:B6:F6:79:17:9D:B7:FE:68:CB:2D:9C";

const answerGetCertificate = async (
  scan: task.Task,
  certificates: OPCUA.Device.CertificatesResponse = { current: DRIVER_CERTIFICATE },
) =>
  await answerNextCommand(client, scan, {
    type: OPCUA.Device.GET_CERTIFICATE_COMMAND_TYPE,
    data: certificates,
  });

/** Opens the form on a running rack with security on and the Driver certificate. */
const openWithDriverCertificate = async (as = client) => {
  const opened = await openOnRunningRack(undefined, as);
  const loaded = await answerGetCertificate(opened.scan);
  fireEvent.click(within(getInputItem("Message security")).getByText("Sign"));
  await loaded.answered;
  await screen.findByText(DRIVER_THUMBPRINT);
  return opened;
};

const toDER = (pem: string): Uint8Array =>
  binary.decodeBase64(pem.replace(/-----(BEGIN|END) CERTIFICATE-----|\s/g, ""));

/** Opens the connect form of a server stored on a running rack with the connection. */
const openStored = async (
  connection: (rack: rack.Key) => Promise<OPCUA.Server.FormValues["connection"]>,
) => {
  const name = uniqueName("opcua_server");
  const { scan, result } = await openOnRunningRack(async (key) => {
    const server = await client.opcua.servers.create({
      rack: key,
      name,
      connection: await connection(key),
    });
    return { rack: key, deviceKey: server.key };
  });
  await screen.findByDisplayValue(name);
  return { scan, result, name };
};

type Opened = Awaited<ReturnType<typeof openStored>>;

/** Passes the next test, saves the server, and returns its stored security. */
const saveSecurity = async ({ scan, result }: Opened) => {
  const accepted = await answerNextCommand(client, scan, TEST_CONNECTION);
  pressSubmit();
  await accepted.answered;
  const key = await result();
  if (key == null) throw new Error("the modal closed without a server");
  return (await client.opcua.servers.retrieve({ key })).connection.security;
};

const STORED = {
  ...OPCUA.Server.ZERO_FORM_VALUES.connection,
  endpoint: "opc.tcp://plc:4840",
};

const createPrivateCertificate = async () =>
  await client.certificates.create({
    name: uniqueName("opcua_certificate"),
    source: "stored",
    pem: CERTIFICATE.pem,
    privateKeyPem: CERTIFICATE.privateKeyPem,
  });

const testThroughGrant = async (scan: task.Task): Promise<void> => {
  const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
  pressSubmit();
  expect((await answered).args).toEqual({ grant: expect.any(String) });
};

const createServerCertificate = async () =>
  await client.certificates.create({
    name: uniqueName("opcua_server_certificate"),
    source: "stored",
    pem: CERTIFICATE.pem,
  });

const pinned = (
  certificate: string,
  unconfirmed: boolean = false,
): OPCUA.Server.FormValues["connection"] => ({
  ...STORED,
  security: {
    mode: "sign",
    policy: "Basic256Sha256",
    serverTrust: { type: "pinned", certificate, unconfirmed },
  },
});

const AUTOMATIC_TRUST_WARNING = /^Trusted automatically/;

const retrieveByName = async (name: string) =>
  await client.certificates.retrieve({ where: { name: { eq: name } } });

/** Fails the next test with the offer of SERVER_CERTIFICATE, then waits for it. */
const offerCertificate = async (scan: task.Task): Promise<void> => {
  const offered = await answerNextCommand(client, scan, {
    ...TEST_CONNECTION,
    variant: "error",
    message: "Server certificate not trusted",
    data: { serverCertificate: SERVER_CERTIFICATE },
  });
  pressSubmit();
  await offered.answered;
  await screen.findByText(SERVER_CERTIFICATE.subject);
};

const ENDPOINTS: OPCUA.Device.Endpoint[] = [
  {
    url: "opc.tcp://plc:4840",
    securityMode: "None",
    securityPolicy: "None",
    userTokenTypes: ["anonymous"],
    securityLevel: 0,
  },
  {
    url: "opc.tcp://plc:4840",
    securityMode: "Sign",
    securityPolicy: "ECC_nistP256",
    userTokenTypes: ["anonymous"],
    securityLevel: 2,
  },
  {
    url: "opc.tcp://plc:4840",
    securityMode: "SignAndEncrypt",
    securityPolicy: "Aes256_Sha256_RsaPss",
    userTokenTypes: ["anonymous", "username"],
    securityLevel: 3,
  },
  {
    url: "opc.tcp://10.0.0.2:4840",
    securityMode: "SignAndEncrypt",
    securityPolicy: "Aes256_Sha256_RsaPss",
    userTokenTypes: ["username", "certificate"],
    securityLevel: 3,
  },
];

const GET_ENDPOINTS = { type: OPCUA.Device.GET_ENDPOINTS_COMMAND_TYPE };

// The endpoint select sits in the Message security field, beside the mode buttons.
const findEndpointTrigger = async (): Promise<HTMLElement> =>
  await waitFor(() => {
    const trigger = getInputItem("Message security").querySelector<HTMLElement>(
      '[aria-haspopup="dialog"]',
    );
    if (trigger == null) throw new Error("the endpoint select is not shown");
    return trigger;
  });

/** Lists ENDPOINTS through Find endpoints and opens the endpoint select. */
const listEndpoints = async (scan: task.Task): Promise<HTMLElement> => {
  const listed = await answerNextCommand(client, scan, {
    ...GET_ENDPOINTS,
    data: { endpoints: ENDPOINTS },
  });
  fireEvent.click(await screen.findByText("Find endpoints"));
  await listed.answered;
  fireEvent.click(await findEndpointTrigger());
  const list = await waitFor(() => screen.getAllByRole("dialog").at(-1));
  if (list == null) throw new Error("the endpoint list did not open");
  return list;
};

describe("OPCUA.Server.useConnectModal", () => {
  it("should create the server once the Driver connects to it", async () => {
    const { scan, result, analytics } = await openOnRunningRack();
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    const cmd = await answered;
    // The command goes out in snake case, and the reader turns it back to camel case.
    expect(cmd.args).toMatchObject({
      serverConnection: {
        endpoint: "opc.tcp://plc:4840",
        auth: { type: "anonymous" },
        clientTimeout: 5_000_000_000,
      },
    });
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.opcua.servers.retrieve({ key });
    expect(server.connection.endpoint).toBe("opc.tcp://plc:4840");
    expect(analytics.capture).toHaveBeenCalledWith("device_connected", {
      integration: "opcua",
    });
  });

  it("should say what the closed section of a server holds", async () => {
    await openStored(async () => ({
      ...STORED,
      clientTimeout: TimeSpan.seconds(2).nanoseconds,
      sessionTimeout: TimeSpan.minutes(30).nanoseconds,
      secureChannelLifetime: TimeSpan.minutes(5).nanoseconds,
    }));
    screen.getByRole("button", {
      name: "Timing 2s request, 30min session, 5min channel 3 changed",
    });
  });

  it("should start the cursor on the name", async () => {
    await renderModalOpener(OPCUA.Server.useConnectModal, [{}], { client });
    expect(await screen.findByLabelText("Name")).toHaveFocus();
  });

  it("should ask for a name when a new server has none", async () => {
    const rack = await createRunningRack(client, "opc");
    await renderModalOpener(OPCUA.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    const name = await screen.findByLabelText<HTMLInputElement>("Name");
    expect(name.value).toBe("");
    pressSubmit();
    expect(await screen.findByText("Name is required")).toBeTruthy();
  });

  it("should suggest a password name for a server with no name", async () => {
    const rack = await createRunningRack(client, "opc");
    await renderModalOpener(OPCUA.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.click(await screen.findByText("Username"));
    fireEvent.click(await findDialogTriggerByText("No secret"));
    fireEvent.click(await screen.findByText("Create secret"));
    const input = await screen.findByLabelText("Secret name");
    expect(input).toHaveProperty("value", "OPC UA server password");
  });

  it("should suggest a certificate name for a server with no name", async () => {
    const rack = await createRunningRack(client, "opc");
    await renderModalOpener(OPCUA.Server.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.click(await screen.findByText("Sign"));
    fireEvent.click(await screen.findByText("Saved certificate"));
    fireEvent.click(await findDialogTriggerByText("Select a certificate"));
    fireEvent.click(await screen.findByText("Create certificate"));
    const input = await screen.findByLabelText("Certificate name");
    expect(input).toHaveProperty("value", "OPC UA server client certificate");
  });

  it("should log in with a username", async () => {
    const { scan, result } = await openOnRunningRack();
    fireEvent.click(screen.getByText("Username"));
    fireEvent.change(await screen.findByLabelText(/^Username/), {
      target: { value: "operator" },
    });
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.opcua.servers.retrieve({ key });
    expect(server.connection.auth).toEqual({ type: "username", username: "operator" });
  });

  it("should lay out the login under the buttons, equally wide on one line", async () => {
    await resizePage(1280, 1000);
    await openOnRunningRack();
    fireEvent.click(screen.getByText("Username"));
    const passwordSelect = await findDialogTriggerByText("No secret");
    // The modal moves as it grows, so every box is read at one time.
    const password = passwordSelect.getBoundingClientRect();
    const username = getInputBounds(screen.getByLabelText(/^Username/));
    const endpoint = getInputBounds(screen.getByLabelText(/^Endpoint/));
    const label = screen.getByText("Password").getBoundingClientRect();
    const authentication = within(getInputItem("Authentication"))
      .getByRole("button", { name: "None" })
      .getBoundingClientRect();
    const driver = getBySelector(
      getInputItem("Connect from"),
      "button",
    ).getBoundingClientRect();
    expect(password.top).toBeCloseTo(username.top, 0);
    expect(password.width).toBeCloseTo(username.width, 0);
    expect(username.left).toBeCloseTo(endpoint.left, 0);
    expect(password.right).toBeCloseTo(endpoint.right, 0);
    expect(label.left).toBeGreaterThan(username.right);
    expect(label.right).toBeLessThan(password.left);
    expect(username.top - authentication.bottom).toBeCloseTo(
      endpoint.top - driver.bottom,
      0,
    );
  });

  it("should lay out the user certificate as its own field under the login", async () => {
    await openOnRunningRack();
    fireEvent.click(screen.getByText("Certificate"));
    const select = await findDialogTriggerByText("Select a certificate");
    const certificate = select.getBoundingClientRect();
    const endpoint = getInputBounds(screen.getByLabelText(/^Endpoint/));
    const label = screen.getByText("User certificate").getBoundingClientRect();
    expect(certificate.left).toBeCloseTo(endpoint.left, 0);
    expect(certificate.right).toBeCloseTo(endpoint.right, 0);
    expect(label.right).toBeLessThan(certificate.left);
  });

  it("should store no password once the user clears it", async () => {
    const password = await client.secrets.create({
      name: uniqueName("opcua_password"),
      source: "stored",
      value: "hunter2",
    });
    const { scan, result } = await openStored(async () => ({
      ...STORED,
      auth: { type: "username", username: "op", password: password.key },
    }));
    fireEvent.keyDown(await findDialogTriggerByText(password.name), { key: "Delete" });
    await findDialogTriggerByText("No secret");
    const accepted = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await accepted.answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const { connection } = await client.opcua.servers.retrieve({ key });
    expect(connection.auth).toEqual({ type: "username", username: "op" });
  });

  it("should not create the server when the Driver fails to connect", async () => {
    const { scan } = await openOnRunningRack();
    const name = uniqueName("opcua_server");
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: name } });
    const { answered } = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Failed to connect to server",
    });
    pressSubmit();
    await answered;
    await screen.findByText("Failed to connect to server");
    expect(
      await client.opcua.servers.retrieve({ where: { name: { eq: name } } }),
    ).toEqual([]);
  });

  it("should send the password of a stored server through a grant", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await rack.createTask({
      name: uniqueName("opcua_scan"),
      type: OPCUA.Device.SCAN_TYPE,
      config: {},
    });
    const password = await client.secrets.create({
      name: uniqueName("opcua_password"),
      source: "stored",
      value: "hunter2",
    });
    const server = await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("opcua_server"),
      connection: {
        endpoint: "opc.tcp://plc:4840",
        auth: { type: "username", username: "op", password: password.key },
      },
    });
    await renderModalOpener(OPCUA.Server.useConnectModal, [{ deviceKey: server.key }], {
      client,
    });
    const endpoint = await screen.findByDisplayValue("opc.tcp://plc:4840");
    fireEvent.change(endpoint, { target: { value: "opc.tcp://other:4840" } });
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    const cmd = await answered;
    expect(cmd.args).toHaveProperty("grant");
    await waitFor(async () => {
      const { connection } = await client.opcua.servers.retrieve({ key: server.key });
      expect(connection).toMatchObject({
        endpoint: "opc.tcp://other:4840",
        auth: { type: "username", username: "op", password: password.key },
      });
    });
  });

  it("should read a request timeout typed alone as seconds", async () => {
    const { scan, result } = await openOnRunningRack();
    await openSection("Timing");
    const field = screen.getByDisplayValue("5s");
    fireEvent.focus(field);
    fireEvent.change(field, { target: { value: "10" } });
    fireEvent.blur(field);
    await screen.findByDisplayValue("10s");
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.opcua.servers.retrieve({ key });
    expect(server.connection.clientTimeout).toEqual(
      Number(TimeSpan.seconds(10).valueOf()),
    );
  });

  it("should dispatch an edit of a stored server once the Driver connects", async () => {
    const name = uniqueName("opcua_server");
    const { scan, result } = await openOnRunningRack(async (key) => {
      const stored = await client.opcua.servers.create({
        ...OPCUA.Server.ZERO_FORM_VALUES,
        rack: key,
        name,
        connection: {
          ...OPCUA.Server.ZERO_FORM_VALUES.connection,
          endpoint: "opc.tcp://old:4840",
        },
      });
      return { rack: key, deviceKey: stored.key };
    });
    await screen.findByDisplayValue(name);
    fireEvent.change(screen.getByLabelText(/^Endpoint/), {
      target: { value: "opc.tcp://new:4840" },
    });
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.opcua.servers.retrieve({ key });
    expect(server.name).toBe(name);
    expect(server.connection.endpoint).toBe("opc.tcp://new:4840");
  });

  it("should not create the server when the endpoint changes during the test", async () => {
    const { scan } = await openOnRunningRack();
    const name = uniqueName("opcua_server");
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: name } });
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    try {
      pressSubmit();
      const cmd = await awaitCommand(
        streamer,
        scan.key,
        Device.TEST_CONNECTION_COMMAND_TYPE,
      );
      fireEvent.change(screen.getByLabelText(/^Endpoint/), {
        target: { value: "opc.tcp://other:4840" },
      });
      await answerCommand(client, scan, cmd);
    } finally {
      streamer.close();
    }
    await screen.findByText(
      "The connection changed during the test. Connect again to test it.",
    );
    expect(
      await client.opcua.servers.retrieve({ where: { name: { eq: name } } }),
    ).toEqual([]);
  });
  it("should send a stored login certificate through a grant", async () => {
    const cert = await createPrivateCertificate();
    const { scan } = await openStored(async () => ({
      ...STORED,
      auth: { type: "certificate", certificate: cert.key },
    }));
    await findDialogTriggerByText(cert.name);
    await testThroughGrant(scan);
  });

  it("should send a file login certificate through a grant", async () => {
    let name = "";
    const { scan } = await openStored(async (rack) => {
      const cert = await client.certificates.create({
        name: uniqueName("opcua_file_certificate"),
        source: "file",
        path: "/etc/opcua/user.der",
        privateKeyFile: "user.pem",
        rack,
      });
      name = cert.name;
      return { ...STORED, auth: { type: "certificate", certificate: cert.key } };
    });
    await findDialogTriggerByText(name);
    await testThroughGrant(scan);
  });

  it("should send the client certificate of a secured server through a grant", async () => {
    const cert = await createPrivateCertificate();
    const { scan } = await openStored(async () => ({
      ...STORED,
      security: {
        mode: "sign",
        policy: "Basic256Sha256",
        clientCertificate: cert.key,
        serverTrust: { type: "first_use" },
      },
    }));
    await testThroughGrant(scan);
  });

  it("should save no password once the user clears it", async () => {
    const password = await client.secrets.create({
      name: uniqueName("opcua_password"),
      source: "stored",
      value: "hunter2",
    });
    const { scan, result } = await openStored(async () => ({
      ...STORED,
      auth: { type: "username", username: "op", password: password.key },
    }));
    fireEvent.keyDown(await findDialogTriggerByText(password.name), { key: "Delete" });
    await findDialogTriggerByText("No secret");
    expect(screen.queryByText("Invalid UUID")).toBeNull();
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    expect((await answered).args).not.toHaveProperty("grant");
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.opcua.servers.retrieve({ key });
    expect(server.connection.auth).toEqual({ type: "username", username: "op" });
  });

  it("should sign and trust the first certificate by default", async () => {
    const { scan, result } = await openOnRunningRack();
    fireEvent.click(screen.getByText("Sign"));
    await screen.findByText("Basic 256-bit with SHA-256");
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.opcua.servers.retrieve({ key });
    expect(server.connection.security).toEqual({
      mode: "sign",
      policy: "Basic256Sha256",
      serverTrust: { type: "first_use" },
    });
  });

  it("should put the server certificate note under the trust control", async () => {
    await resizePage(1280, 1000);
    await openOnRunningRack();
    fireEvent.click(screen.getByText("Sign"));
    const note = (
      await screen.findByText("No certificate yet. Connect to get one from the server.")
    ).getBoundingClientRect();
    const control = (label: string): DOMRect =>
      getInputItem(label)
        .querySelector(".lyra-input-label + *")!
        .getBoundingClientRect();
    expect(note.left).toBe(control("Policy").left);
    expect(note.top).toBeGreaterThanOrEqual(control("Trust").bottom);
  });

  it("should pin the certificate that the server offers", async () => {
    const { scan, result } = await openOnRunningRack();
    fireEvent.click(screen.getByText("Sign"));
    const rejected = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Server certificate not trusted",
      data: { serverCertificate: SERVER_CERTIFICATE },
    });
    pressSubmit();
    await rejected.answered;
    await screen.findByText(SERVER_CERTIFICATE.subject);
    expect(screen.getByText("Server certificate not trusted")).toBeTruthy();
    const accepted = await answerNextCommand(client, scan, TEST_CONNECTION);
    fireEvent.click(findButton("Trust and connect"));
    await accepted.answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const { connection } = await client.opcua.servers.retrieve({ key });
    if (
      connection.security.mode === "none" ||
      connection.security.serverTrust.type !== "pinned"
    )
      throw new Error("the server trusts no pinned certificate");
    const pinned = await client.certificates.retrieve(
      connection.security.serverTrust.certificate,
    );
    expect(pinned).toMatchObject({ source: "stored", pem: SERVER_CERTIFICATE.pem });
  });

  it("should name a trusted certificate without the space before a server name", async () => {
    const { scan, result } = await openOnRunningRack();
    const name = uniqueName("opcua_server");
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: ` ${name}` } });
    fireEvent.click(screen.getByText("Sign"));
    await offerCertificate(scan);
    const accepted = await answerNextCommand(client, scan, TEST_CONNECTION);
    fireEvent.click(findButton("Trust and connect"));
    await accepted.answered;
    await result();
    expect(await retrieveByName(`${name} server certificate`)).toHaveLength(1);
  });

  it("should delete a trusted certificate when its save fails", async () => {
    const old = await createServerCertificate();
    const { scan, result, name } = await openStored(async () => pinned(old.key));
    await offerCertificate(scan);
    const failed = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Failed to connect to server",
    });
    fireEvent.click(findButton("Trust and connect"));
    await failed.answered;
    await screen.findByText("Failed to connect to server");
    await findDialogTriggerByText(old.name);
    await waitFor(async () =>
      expect(await retrieveByName(`${name} server certificate`)).toEqual([]),
    );
    const accepted = await answerNextCommand(client, scan, TEST_CONNECTION);
    // A second shortcut within 300 ms of the first reads as a double press.
    fireEvent.click(findButton("Connect"));
    await accepted.answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const { connection } = await client.opcua.servers.retrieve({ key });
    expect(connection.security).toMatchObject({
      serverTrust: { type: "pinned", certificate: old.key },
    });
  });

  it("should keep the old certificate once a trusted save passes", async () => {
    const old = await createServerCertificate();
    const { scan, result } = await openStored(async () => pinned(old.key, true));
    await offerCertificate(scan);
    const accepted = await answerNextCommand(client, scan, TEST_CONNECTION);
    fireEvent.click(findButton("Trust and connect"));
    await accepted.answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const { connection } = await client.opcua.servers.retrieve({ key });
    expect(connection.security).toMatchObject({
      serverTrust: {
        type: "pinned",
        certificate: expect.not.stringMatching(old.key),
        unconfirmed: false,
      },
    });
    expect(await client.certificates.retrieve(old.key)).toMatchObject({
      name: old.name,
    });
  });

  it("should show why the server rejected a trusted save", async () => {
    const old = await createServerCertificate();
    const { scan } = await openStored(async () => pinned(old.key));
    await offerCertificate(scan);
    const rejected = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Client certificate rejected",
      description: "The server does not trust the Driver certificate.",
      data: { clientCertificateRejected: true },
    });
    fireEvent.click(findButton("Trust and connect"));
    await rejected.answered;
    await screen.findByText("The server does not trust the Driver certificate.");
    await findDialogTriggerByText(old.name);
  });

  it("should hide the offered certificate once the endpoint changes", async () => {
    const { scan } = await openOnRunningRack();
    fireEvent.click(screen.getByText("Sign"));
    const offered = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Server certificate not trusted",
      data: { serverCertificate: SERVER_CERTIFICATE },
    });
    pressSubmit();
    await offered.answered;
    await screen.findByText(SERVER_CERTIFICATE.subject);
    fireEvent.change(screen.getByLabelText(/^Endpoint/), {
      target: { value: "opc.tcp://other:4840" },
    });
    await waitFor(() =>
      expect(screen.queryByText(SERVER_CERTIFICATE.subject)).toBeNull(),
    );
  });

  it("should show every field error when no client certificate is picked", async () => {
    await openOnRunningRack();
    fireEvent.change(screen.getByLabelText(/^Endpoint/), {
      target: { value: "" },
    });
    fireEvent.click(screen.getByText("Sign"));
    fireEvent.click(await screen.findByText("Saved certificate"));
    pressSubmit();
    await screen.findByText("Certificate is required");
    await screen.findByText("Endpoint is required");
  });

  it("should start the endpoint with the scheme and reject one with no host", async () => {
    await openOnRunningRack();
    const endpoint = screen.getByLabelText<HTMLInputElement>(/^Endpoint/);
    fireEvent.change(endpoint, { target: { value: "opc.tcp://" } });
    pressSubmit();
    await screen.findByText(
      "Endpoint must be opc.tcp://host:port, for example opc.tcp://localhost:4840",
    );
  });

  it("should require a pinned certificate before the test", async () => {
    await openOnRunningRack();
    fireEvent.click(screen.getByText("Sign"));
    fireEvent.click(await screen.findByText("Pinned certificate"));
    pressSubmit();
    await screen.findByText("Certificate is required");
    expect(screen.queryByText("Invalid UUID")).toBeNull();
  });

  it("should show why the server rejected the client certificate", async () => {
    const { scan } = await openOnRunningRack();
    fireEvent.click(screen.getByText("Sign"));
    const rejected = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Client certificate rejected",
      description: "The server does not trust the Driver certificate.",
      data: { clientCertificateRejected: true },
    });
    pressSubmit();
    await rejected.answered;
    await screen.findByText("The server does not trust the Driver certificate.");
    fireEvent.click(screen.getByText("Saved certificate"));
    await waitFor(() =>
      expect(
        screen.queryByText("The server does not trust the Driver certificate."),
      ).toBeNull(),
    );
  });

  it("should pin a saved certificate that the user picks", async () => {
    const pinned = await client.certificates.create({
      name: uniqueName("opcua_server_certificate"),
      source: "stored",
      pem: SERVER_CERTIFICATE.pem,
    });
    const { scan, result } = await openOnRunningRack();
    fireEvent.click(screen.getByText("Sign"));
    fireEvent.click(await screen.findByText("Pinned certificate"));
    fireEvent.click(await findDialogTriggerByText("Select a certificate"));
    fireEvent.click(await findOption("certificate", pinned.name));
    await findDialogTriggerByText(pinned.name);
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const { connection } = await client.opcua.servers.retrieve({ key });
    expect(connection.security).toMatchObject({
      serverTrust: { type: "pinned", certificate: pinned.key, unconfirmed: false },
    });
  });

  it("should confirm a certificate that the Driver trusted automatically", async () => {
    const saved = await createServerCertificate();
    const opened = await openStored(async () => pinned(saved.key, true));
    await screen.findByText(AUTOMATIC_TRUST_WARNING);
    const accepted = await answerNextCommand(client, opened.scan, TEST_CONNECTION);
    fireEvent.click(findButton("Trust and connect"));
    await accepted.answered;
    const key = await opened.result();
    if (key == null) throw new Error("the modal closed without a server");
    const { connection } = await client.opcua.servers.retrieve({ key });
    expect(connection.security).toMatchObject({
      serverTrust: { type: "pinned", certificate: saved.key, unconfirmed: false },
    });
  });

  it("should keep the warning when the connect of a confirmation fails", async () => {
    const saved = await createServerCertificate();
    const opened = await openStored(async () => pinned(saved.key, true));
    await screen.findByText(AUTOMATIC_TRUST_WARNING);
    const failed = await answerNextCommand(client, opened.scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Failed to connect to server",
    });
    fireEvent.click(findButton("Trust and connect"));
    await failed.answered;
    await screen.findByText("Failed to connect to server");
    await screen.findByText(AUTOMATIC_TRUST_WARNING);
    expect(await client.certificates.retrieve(saved.key)).toMatchObject({
      name: saved.name,
    });
    expect(await saveSecurity(opened)).toMatchObject({
      serverTrust: { type: "pinned", certificate: saved.key, unconfirmed: true },
    });
  });

  it("should ask only to trust the certificate that the server sent instead", async () => {
    const saved = await createServerCertificate();
    const { scan } = await openStored(async () => pinned(saved.key, true));
    await screen.findByText(AUTOMATIC_TRUST_WARNING);
    await offerCertificate(scan);
    expect(screen.queryByText(AUTOMATIC_TRUST_WARNING)).toBeNull();
    expect(screen.getAllByText("Trust and connect")).toHaveLength(1);
  });

  it("should keep the warning of an unconfirmed trust when another field changes", async () => {
    const saved = await createServerCertificate();
    const opened = await openStored(async () => pinned(saved.key, true));
    await screen.findByText(AUTOMATIC_TRUST_WARNING);
    fireEvent.change(screen.getByDisplayValue(STORED.endpoint), {
      target: { value: "opc.tcp://other:4840" },
    });
    fireEvent.click(screen.getByText("Sign and encrypt"));
    expect(screen.getByText(AUTOMATIC_TRUST_WARNING)).toBeTruthy();
    expect(await saveSecurity(opened)).toMatchObject({
      mode: "sign_and_encrypt",
      serverTrust: { type: "pinned", certificate: saved.key, unconfirmed: true },
    });
  });

  it("should not warn about a certificate that a person picked", async () => {
    const old = await createServerCertificate();
    const next = await createServerCertificate();
    const opened = await openStored(async () => pinned(old.key, true));
    await screen.findByText(AUTOMATIC_TRUST_WARNING);
    fireEvent.click(await findDialogTriggerByText(old.name));
    fireEvent.click(await findOption("certificate", next.name));
    await findDialogTriggerByText(next.name);
    await waitFor(() => expect(screen.queryByText(AUTOMATIC_TRUST_WARNING)).toBeNull());
    expect(await saveSecurity(opened)).toMatchObject({
      serverTrust: { type: "pinned", certificate: next.key, unconfirmed: false },
    });
  });

  it("should show the thumbprint of the certificate that a stored server trusts", async () => {
    const saved = await client.certificates.create({
      name: uniqueName("opcua_server_certificate"),
      source: "stored",
      pem: SERVER_CERTIFICATE.pem,
    });
    await openStored(async () => pinned(saved.key));
    await screen.findByText(SERVER_THUMBPRINT);
  });

  it("should show no thumbprint until a pinned certificate is picked", async () => {
    const saved = await client.certificates.create({
      name: uniqueName("opcua_server_certificate"),
      source: "stored",
      pem: SERVER_CERTIFICATE.pem,
    });
    await openOnRunningRack();
    fireEvent.click(screen.getByText("Sign"));
    fireEvent.click(await screen.findByText("Pinned certificate"));
    const trigger = await findDialogTriggerByText("Select a certificate");
    expect(screen.queryByText(SERVER_THUMBPRINT)).toBeNull();
    fireEvent.click(trigger);
    fireEvent.click(await findOption("certificate", saved.name));
    await screen.findByText(SERVER_THUMBPRINT);
  });

  it("should accept any certificate once the user picks it", async () => {
    const { scan, result } = await openOnRunningRack();
    fireEvent.click(screen.getByText("Sign"));
    fireEvent.click(await screen.findByText("Any certificate"));
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    expect((await answered).args).toMatchObject({
      serverConnection: { security: { serverTrust: { type: "validation_disabled" } } },
    });
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const { connection } = await client.opcua.servers.retrieve({ key });
    expect(connection.security).toMatchObject({
      serverTrust: { type: "validation_disabled" },
    });
  });

  it("should accept any certificate on a stored pinned server", async () => {
    const old = await createServerCertificate();
    const opened = await openStored(async () => pinned(old.key));
    fireEvent.click(await screen.findByText("Any certificate"));
    expect(await saveSecurity(opened)).toMatchObject({
      serverTrust: { type: "validation_disabled" },
    });
  });

  it("should trust the first certificate again on a stored pinned server", async () => {
    const old = await createServerCertificate();
    const opened = await openStored(async () => pinned(old.key));
    fireEvent.click(await screen.findByText("First certificate"));
    expect(await saveSecurity(opened)).toMatchObject({
      serverTrust: { type: "first_use" },
    });
  });

  it("should secure a stored server at first use", async () => {
    const opened = await openStored(async () => STORED);
    fireEvent.click(screen.getByText("Sign"));
    expect(await saveSecurity(opened)).toMatchObject({
      mode: "sign",
      serverTrust: { type: "first_use" },
    });
  });

  it("should pin a saved certificate on a stored first-use server", async () => {
    const saved = await createServerCertificate();
    const opened = await openStored(async () => ({
      ...STORED,
      security: {
        mode: "sign",
        policy: "Basic256Sha256",
        serverTrust: { type: "first_use" },
      },
    }));
    fireEvent.click(await screen.findByText("Pinned certificate"));
    fireEvent.click(await findDialogTriggerByText("Select a certificate"));
    fireEvent.click(await findOption("certificate", saved.name));
    await findDialogTriggerByText(saved.name);
    expect(await saveSecurity(opened)).toMatchObject({
      serverTrust: { type: "pinned", certificate: saved.key },
    });
  });

  it("should remove the security of a stored pinned server", async () => {
    const old = await createServerCertificate();
    const opened = await openStored(async () => pinned(old.key));
    fireEvent.click(within(getInputItem("Message security")).getByText("None"));
    expect(await saveSecurity(opened)).toEqual({ mode: "none" });
  });

  it("should warn against a deprecated security policy", async () => {
    await openStored(async () => ({
      ...STORED,
      security: {
        mode: "sign",
        policy: "Basic128Rsa15",
        serverTrust: { type: "first_use" },
      },
    }));
    expect(await screen.findByText(DEPRECATED_POLICY_WARNING)).toBeTruthy();
    const trigger = await findDialogTriggerByText("Basic 128-bit RSA (deprecated)");
    expect(trigger.classList).toContain("lyra--status-warning");
  });

  it("should not warn against a SHA-256 security policy", async () => {
    await openStored(async () => ({
      ...STORED,
      security: {
        mode: "sign",
        policy: "Basic256Sha256",
        serverTrust: { type: "first_use" },
      },
    }));
    expect(screen.queryByText(DEPRECATED_POLICY_WARNING)).toBeNull();
  });

  it("should keep the policy when the mode changes to sign and encrypt", async () => {
    const { scan, result } = await openOnRunningRack();
    fireEvent.click(screen.getByText("Sign"));
    fireEvent.click(await screen.findByText("Basic 256-bit with SHA-256"));
    fireEvent.click(await screen.findByText("AES 256-bit with SHA-256"));
    fireEvent.click(screen.getByText("Sign and encrypt"));
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.opcua.servers.retrieve({ key });
    expect(server.connection.security).toMatchObject({
      mode: "sign_and_encrypt",
      policy: "Aes256_Sha256_RsaPss",
    });
  });
  it("should set the security mode and policy from an endpoint the server lists", async () => {
    const { scan, result } = await openOnRunningRack();
    const list = await listEndpoints(scan);
    fireEvent.click(
      within(list).getByText("Sign and encrypt, AES 256-bit with SHA-256"),
    );
    await screen.findByText("Client certificate");
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.opcua.servers.retrieve({ key });
    expect(server.connection.security).toEqual({
      mode: "sign_and_encrypt",
      policy: "Aes256_Sha256_RsaPss",
      serverTrust: { type: "first_use" },
    });
  });

  it("should merge the endpoints, sort them, and mark unsupported policies", async () => {
    const { scan } = await openOnRunningRack();
    const list = await listEndpoints(scan);
    const names = within(list)
      .getAllByRole("option")
      .map((option) => option.textContent);
    expect(names).toEqual([
      "Sign and encrypt, AES 256-bit with SHA-256Anonymous, Username, Certificate",
      "Sign, ECC_nistP256 (not supported)Anonymous",
      "NoneAnonymous",
    ]);
  });

  it("should show why the server endpoints could not be listed", async () => {
    const { scan } = await openOnRunningRack();
    const failed = await answerNextCommand(client, scan, {
      ...GET_ENDPOINTS,
      variant: "error",
      message: "Failed to get endpoints",
      description: "Could not establish a network connection to remote server.",
    });
    fireEvent.click(await screen.findByText("Find endpoints"));
    await failed.answered;
    expect(
      await screen.findByText(
        "Could not establish a network connection to remote server.",
      ),
    ).toBeTruthy();
  });

  it("should send the connection of the form to find the endpoints", async () => {
    const { scan } = await openOnRunningRack();
    const listed = await answerNextCommand(client, scan, {
      ...GET_ENDPOINTS,
      data: { endpoints: [] },
    });
    fireEvent.click(await screen.findByText("Find endpoints"));
    const cmd = await listed.answered;
    expect(cmd.args).toMatchObject({
      serverConnection: { endpoint: "opc.tcp://plc:4840" },
    });
    expect(await screen.findByText("The server lists no endpoints")).toBeTruthy();
  });

  it("should wait twice the request timeout and a margin for the connection test", async () => {
    await openOnRunningRack();
    await openSection("Timing");
    commitFieldInput(await screen.findByDisplayValue<HTMLInputElement>("5s"), "100ms");
    pressSubmit();
    const message = `timed out after ${TimeSpan.milliseconds(2200).toString()}`;
    expect(await screen.findByText(message, { exact: false })).toBeTruthy();
  });

  it("should hide the endpoints of a rack the user moves away from", async () => {
    const first = await createRunningRack(client, "opc");
    const second = await createRunningRack(client, "opc");
    const scan = await first.createTask({
      name: uniqueName("opcua_scan"),
      type: OPCUA.Device.SCAN_TYPE,
      config: {},
    });
    await renderModalOpener(OPCUA.Server.useConnectModal, [{ rack: first.key }], {
      client,
    });
    fireEvent.change(await screen.findByLabelText(/^Endpoint/), {
      target: { value: "opc.tcp://plc:4840" },
    });
    const listed = await answerNextCommand(client, scan, {
      ...GET_ENDPOINTS,
      data: { endpoints: ENDPOINTS },
    });
    fireEvent.click(await screen.findByText("Find endpoints"));
    await listed.answered;
    await findEndpointTrigger();
    fireEvent.click(await findDialogTriggerByText(first.name));
    await pickOption(second.name, "Search Drivers...");
    await findDialogTriggerByText(second.name);
    expect(
      getInputItem("Message security").querySelector('[aria-haspopup="dialog"]'),
    ).toBeNull();
  });

  describe("Driver certificate", () => {
    it("should copy the thumbprint of the Driver certificate", async () => {
      const writeText = stubClipboardWriteText();
      await openWithDriverCertificate();
      fireEvent.click(getIconButton(document.body, "copy"));
      await waitFor(() =>
        expect(writeText).toHaveBeenCalledWith(DRIVER_CERTIFICATE.thumbprint),
      );
    });

    it("should download the Driver certificate as DER", async () => {
      await openWithDriverCertificate();
      const downloads = captureBrowserDownloads();
      fireEvent.click(getIconButton(document.body, "download"));
      await waitFor(() => expect(downloads.anchors).toHaveLength(1));
      expect(downloads.anchors[0].download).toBe("driver.der");
      expect(new Uint8Array(await downloads.blobs[0].arrayBuffer())).toEqual(
        toDER(DRIVER_CERTIFICATE.pem),
      );
    });

    it("should show the expiry and renewal of the Driver certificate in its view", async () => {
      const { scan } = await openWithDriverCertificate();
      const loaded = await answerGetCertificate(scan, {
        current: DRIVER_CERTIFICATE,
        next: NEXT_DRIVER_CERTIFICATE,
      });
      fireEvent.click(getIconButton(document.body, "settings"));
      await loaded.answered;
      expect(await screen.findByText("2029-01-15")).toBeTruthy();
      expect(screen.getByText("Renewal")).toBeTruthy();
      expect(screen.getByText(NEXT_DRIVER_THUMBPRINT)).toBeTruthy();
      expect(screen.getByText("2032-01-15")).toBeTruthy();
    });

    it("should download the renewal of the Driver certificate as DER", async () => {
      const { scan } = await openWithDriverCertificate();
      const loaded = await answerGetCertificate(scan, {
        current: DRIVER_CERTIFICATE,
        next: NEXT_DRIVER_CERTIFICATE,
      });
      fireEvent.click(getIconButton(document.body, "settings"));
      await loaded.answered;
      await screen.findByText("Renewal");
      const downloads = captureBrowserDownloads();
      fireEvent.click(findLastButton("Download"));
      await waitFor(() => expect(downloads.anchors).toHaveLength(1));
      expect(downloads.anchors[0].download).toBe("driver-renewal.der");
    });

    it("should not offer to regenerate the certificate to a user who cannot update the rack", async () => {
      const operator = await createTestClientWithRole(client, "Operator");
      const { scan } = await openWithDriverCertificate(operator);
      const loaded = await answerGetCertificate(scan);
      fireEvent.click(getIconButton(document.body, "settings"));
      await loaded.answered;
      expect(await screen.findByText("2029-01-15")).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Regenerate" })).toBeNull();
    });

    it("should show the regenerated Driver certificate once its view closes", async () => {
      const { scan } = await openWithDriverCertificate();
      const loaded = await answerGetCertificate(scan);
      fireEvent.click(getIconButton(document.body, "settings"));
      await loaded.answered;
      await screen.findByText("2029-01-15");
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      fireEvent.click(await screen.findByRole("button", { name: "Regenerate" }));
      await screen.findByText("Regenerate Driver certificate");
      fireEvent.click(findLastButton("Regenerate"));
      let cmd: task.Command;
      try {
        cmd = await awaitCommand(
          streamer,
          scan.key,
          OPCUA.Device.REGENERATE_CERTIFICATE_COMMAND_TYPE,
        );
      } finally {
        streamer.close();
      }
      await waitFor(() => expect(isPlutoDisabled(findButton("Regenerate"))).toBe(true));
      await answerCommand(client, scan, cmd, {
        data: { current: NEXT_DRIVER_CERTIFICATE },
      });
      expect(await screen.findByText("2032-01-15")).toBeTruthy();
      expect(isPlutoDisabled(findButton("Regenerate"))).toBe(false);
      const reloaded = await answerGetCertificate(scan, {
        current: NEXT_DRIVER_CERTIFICATE,
      });
      const dismissButtons = screen.getAllByRole("button", { name: "Close" });
      fireEvent.click(dismissButtons[dismissButtons.length - 1]);
      await reloaded.answered;
      expect(await screen.findByText(NEXT_DRIVER_THUMBPRINT)).toBeTruthy();
      expect(screen.queryByText(DRIVER_THUMBPRINT)).toBeNull();
    });
  });
});
