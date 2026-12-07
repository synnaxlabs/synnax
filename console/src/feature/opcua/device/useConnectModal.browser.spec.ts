// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, task, TimeSpan } from "@synnaxlabs/client";
import { CERTIFICATE, createTestClient } from "@synnaxlabs/client/testutil";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { binary } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { page, server } from "vitest/browser";

import { OPCUA } from "@/feature/opcua";
import { createOPCDevice, SERVER_CERTIFICATE } from "@/feature/opcua/testutil";
import { createTestSink } from "@/platform/analytics/testutil";
import { createRunningRack } from "@/platform/device/testutil";
import {
  findButton,
  findLastButton,
  getSwitch,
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
  getIconButton,
  getInputItem,
  isPlutoDisabled,
} from "@/testutil";

const client = createTestClient();

const DRIVER_CERTIFICATE: OPCUA.Device.CertificateInfo = {
  ...SERVER_CERTIFICATE,
  subject: "CN=Synnax Driver",
  thumbprint: "0123456789ABCDEF0123456789ABCDEF01234567",
  notAfter: "2029-01-15T00:00:00Z",
};

const REPLACED_SERVER_CERTIFICATE: OPCUA.Device.CertificateInfo = {
  ...SERVER_CERTIFICATE,
  subject: "CN=Replaced OPC UA Server",
  thumbprint: "FEDCBA9876543210FEDCBA9876543210FEDCBA98",
};

const NEXT_DRIVER_CERTIFICATE: OPCUA.Device.CertificateInfo = {
  ...DRIVER_CERTIFICATE,
  thumbprint: "89ABCDEF0123456789ABCDEF0123456789ABCDEF",
  notAfter: "2032-01-15T00:00:00Z",
};

const TEST_CONNECTION = { type: OPCUA.Device.TEST_CONNECTION_COMMAND_TYPE };

const DEPRECATED_POLICY_WARNING =
  "This policy uses SHA-1, which is not safe. Select a SHA-256 policy if the server supports one.";

const ENDPOINTS: OPCUA.Device.Endpoint[] = [
  {
    url: "opc.tcp://localhost:4840",
    securityMode: "None",
    securityPolicy: "None",
    userTokenTypes: ["anonymous"],
    securityLevel: 0,
  },
  {
    url: "opc.tcp://localhost:4840",
    securityMode: "Sign",
    securityPolicy: "ECC_nistP256",
    userTokenTypes: ["anonymous"],
    securityLevel: 2,
  },
  {
    url: "opc.tcp://localhost:4840",
    securityMode: "SignAndEncrypt",
    securityPolicy: "Aes256_Sha256_RsaPss",
    userTokenTypes: ["anonymous", "username"],
    securityLevel: 3,
  },
  {
    url: "opc.tcp://127.0.0.1:4840",
    securityMode: "SignAndEncrypt",
    securityPolicy: "Aes256_Sha256_RsaPss",
    userTokenTypes: ["username", "certificate"],
    securityLevel: 3,
  },
];

const GET_ENDPOINTS = { type: OPCUA.Device.GET_ENDPOINTS_COMMAND_TYPE };

const createPassword = async () =>
  await client.secrets.create({
    name: uniqueName("opc_password"),
    source: "stored",
    value: "hunter2",
  });

const createServerCertificate = async () =>
  await client.certificates.create({
    name: uniqueName("opc_server_certificate"),
    source: "stored",
    pem: SERVER_CERTIFICATE.pem,
  });

const createClientCertificate = async (privateKeyPem?: string) =>
  await client.certificates.create({
    name: uniqueName("opc_client_certificate"),
    source: "stored",
    pem: CERTIFICATE.pem,
    privateKeyPem,
  });

const SECURED_CONNECTION = {
  ...OPCUA.Device.ZERO_PROPERTIES.connection,
  securityMode: "Sign",
  securityPolicy: "Basic256Sha256",
} as const;

const createScanTask = async (rck: rack.Rack) =>
  await rck.createTask({
    name: uniqueName("opcua_scan"),
    type: OPCUA.Device.SCAN_TYPE,
    config: {},
  });

const DRIVER_THUMBPRINT = "01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67";

const NEXT_DRIVER_THUMBPRINT =
  "89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF";

const answerGetCertificate = async (
  scan: task.Task,
  certificates: OPCUA.Device.CertificatesResponse = { current: DRIVER_CERTIFICATE },
) =>
  await answerNextCommand(client, scan, {
    type: OPCUA.Device.GET_CERTIFICATE_COMMAND_TYPE,
    data: certificates,
  });

/**
 * Opens the dialog on a running rack with security on and the Driver certificate shown.
 */
const openWithDriverCertificate = async () => {
  const rack = await createRunningRack(client, "opc");
  const scan = await createScanTask(rack);
  const loaded = await answerGetCertificate(scan);
  const { result } = await renderModalOpener(
    OPCUA.Device.useConnectModal,
    [{ rack: rack.key }],
    { client },
  );
  fireEvent.click(await screen.findByText("Sign"));
  await loaded.answered;
  await screen.findByText(DRIVER_THUMBPRINT);
  return { scan, result };
};

// The endpoint select sits in the Mode field, beside the security mode buttons.
const queryEndpointTrigger = (): HTMLElement | null =>
  getInputItem("Mode").querySelector<HTMLElement>('[aria-haspopup="dialog"]');

const findEndpointTrigger = async (): Promise<HTMLElement> =>
  await waitFor(() => {
    const trigger = queryEndpointTrigger();
    if (trigger == null) throw new Error("the endpoint select is not shown");
    return trigger;
  });

const clickSecurityMode = (mode: string): void => {
  fireEvent.click(within(getInputItem("Mode")).getByText(mode));
};

const toDER = (pem: string): Uint8Array =>
  binary.decodeBase64(pem.replace(/-----(BEGIN|END) CERTIFICATE-----|\s/g, ""));

afterEach(() => {
  vi.restoreAllMocks();
});

describe("OPCUA.Device.useConnectModal", () => {
  it("should populate the form from an existing device", async () => {
    const password = await createPassword();
    const dev = await createOPCDevice(client, {
      properties: {
        connection: {
          endpoint: "opc.tcp://existing-server:4840",
          username: "operator",
          password: password.key,
          securityMode: "Sign",
          securityPolicy: "Basic256",
          clientCertificate: "",
          serverCertificate: "",
          certificateValidationDisabled: false,
          clientTimeoutMs: 2000,
          secureChannelLifetimeMs: 60_000,
          sessionTimeoutMs: 120_000,
          readNodeTimeout: 45_000_000_000,
        },
      },
    });
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ deviceKey: dev.key }], {
      client,
    });
    await screen.findByDisplayValue(dev.name);
    expect(screen.getByDisplayValue("2s")).toBeTruthy();
    expect(screen.getByDisplayValue("45s")).toBeTruthy();
    expect(screen.getByDisplayValue("1min")).toBeTruthy();
    expect(screen.getByDisplayValue("2min")).toBeTruthy();
    expect(screen.getByDisplayValue("opc.tcp://existing-server:4840")).toBeTruthy();
    expect(screen.getByDisplayValue("operator")).toBeTruthy();
    expect(await screen.findByText(password.name)).toBeTruthy();
    await screen.findByText("Client certificate");
  });

  it("should reveal certificate fields when a security mode is enabled", async () => {
    await renderModalOpener(OPCUA.Device.useConnectModal, [{}], { client });
    await screen.findByText("OPC UA server");
    fireEvent.click(screen.getByText("Sign"));
    await screen.findByText("Client certificate");
    expect(screen.getByText("Server certificate")).toBeTruthy();
    expect(screen.getByText("Validate server certificate")).toBeTruthy();
    clickSecurityMode("None");
    await waitFor(() => expect(screen.queryByText("Client certificate")).toBeNull());
  });

  it("should put the validation checkbox on the line of its label", async () => {
    const { width, height } = server.config.browser.viewport;
    onTestFinished(async () => await page.viewport(width, height));
    // The connect dialog is wider than the default viewport.
    await page.viewport(1200, 1000);
    await renderModalOpener(OPCUA.Device.useConnectModal, [{}], { client });
    fireEvent.click(await screen.findByText("Sign"));
    const label = (
      await screen.findByText("Validate server certificate")
    ).getBoundingClientRect();
    const box = getSwitch("Validate server certificate").getBoundingClientRect();
    expect(box.left).toBeGreaterThan(label.right);
    expect(box.top).toBeLessThan(label.bottom);
    expect(box.bottom).toBeGreaterThan(label.top);
  });

  it("should put the server certificate note under the certificate control", async () => {
    const { width, height } = server.config.browser.viewport;
    onTestFinished(async () => await page.viewport(width, height));
    await page.viewport(1200, 1000);
    await renderModalOpener(OPCUA.Device.useConnectModal, [{}], { client });
    fireEvent.click(await screen.findByText("Sign"));
    const note = (
      await screen.findByText("No certificate yet. Connect to get one from the server.")
    ).getBoundingClientRect();
    const certificate = getInputItem("Server certificate")
      .querySelector(".lyra-input-label + *")!
      .getBoundingClientRect();
    const policy = getInputItem("Policy")
      .querySelector(".lyra-input-label + *")!
      .getBoundingClientRect();
    expect(note.left).toBe(policy.left);
    expect(note.top).toBeGreaterThanOrEqual(certificate.bottom);
  });

  it("should save a policy other than None with a security mode", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const { result } = await renderModalOpener(
      OPCUA.Device.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.click(await screen.findByText("Sign"));
    await screen.findByText("Basic 256-bit with SHA-256");
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a device");
    const dev = await client.devices.retrieve({ key, schemas: OPCUA.Device.SCHEMAS });
    expect(dev.properties.connection).toMatchObject({
      securityMode: "Sign",
      securityPolicy: "Basic256Sha256",
    });
  });

  it("should save a node read timeout typed in seconds as nanoseconds", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const { result } = await renderModalOpener(
      OPCUA.Device.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    const field = await screen.findByDisplayValue("20s");
    fireEvent.focus(field);
    fireEvent.change(field, { target: { value: "30" } });
    fireEvent.blur(field);
    await screen.findByDisplayValue("30s");
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a device");
    const dev = await client.devices.retrieve({ key, schemas: OPCUA.Device.SCHEMAS });
    expect(dev.properties.connection.readNodeTimeout).toEqual(
      Number(TimeSpan.seconds(30).valueOf()),
    );
  });

  it("should save policy None when the security mode returns to None", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const { result } = await renderModalOpener(
      OPCUA.Device.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.click(await screen.findByText("Sign"));
    await screen.findByText("Basic 256-bit with SHA-256");
    clickSecurityMode("None");
    await waitFor(() =>
      expect(screen.queryByText("Basic 256-bit with SHA-256")).toBeNull(),
    );
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a device");
    const dev = await client.devices.retrieve({ key, schemas: OPCUA.Device.SCHEMAS });
    expect(dev.properties.connection).toMatchObject({
      securityMode: "None",
      securityPolicy: "None",
    });
  });

  it("should resolve with the device it connected", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const { result } = await renderModalOpener(
      OPCUA.Device.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.change(screen.getByPlaceholderText("opc.tcp://localhost:4840"), {
      target: { value: "opc.tcp://localhost:4840" },
    });
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a device");
    expect((await client.devices.retrieve({ key })).rack).toBe(rack.key);
  });

  it("should mark the device it connected as connected", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const { result } = await renderModalOpener(
      OPCUA.Device.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.change(screen.getByPlaceholderText("opc.tcp://localhost:4840"), {
      target: { value: "opc.tcp://localhost:4840" },
    });
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a device");
    const dev = await client.devices.retrieve({ key, includeStatus: true });
    expect(dev.status?.details.connected).toBe(true);
  });

  it("should report a device it connected", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const analytics = createTestSink();
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ rack: rack.key }], {
      client,
      analytics,
    });
    fireEvent.change(screen.getByPlaceholderText("opc.tcp://localhost:4840"), {
      target: { value: "opc.tcp://localhost:4840" },
    });
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("device_connected", {
        integration: "opcua",
      }),
    );
  });

  it("should start from the rack it opens with and block Connect while it is not running", async () => {
    const rack = await client.racks.create({
      name: uniqueName("opcua_rack"),
      integrations: ["opc"],
    });
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    await screen.findByText("Driver not running");
    expect(findLastButton("Connect").getAttribute("aria-disabled")).toBe("true");
  });

  it("should show a failure from a Driver that sends no description", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(screen.getByPlaceholderText("opc.tcp://localhost:4840"), {
      target: { value: "opc.tcp://localhost:4840" },
    });
    const { answered } = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Connection refused",
    });
    pressSubmit();
    await answered;
    expect(await screen.findByText("Connection refused")).toBeTruthy();
  });

  it("should warn against a deprecated security policy", async () => {
    const dev = await createOPCDevice(client, {
      properties: {
        connection: {
          ...OPCUA.Device.ZERO_PROPERTIES.connection,
          securityMode: "Sign",
          securityPolicy: "Basic256",
        },
      },
    });
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ deviceKey: dev.key }], {
      client,
    });
    expect(await screen.findByText(DEPRECATED_POLICY_WARNING)).toBeTruthy();
  });

  it("should show the thumbprint of the Driver certificate of the selected rack", async () => {
    await openWithDriverCertificate();
    expect(treatment(screen.getByText(DRIVER_THUMBPRINT))).toBe("prose");
    expect(screen.queryByText("2029-01-15")).toBeNull();
  });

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

  it("should show the regenerated Driver certificate once its view closes", async () => {
    const { scan } = await openWithDriverCertificate();
    const loaded = await answerGetCertificate(scan);
    fireEvent.click(getIconButton(document.body, "settings"));
    await loaded.answered;
    await screen.findByText("2029-01-15");
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    fireEvent.click(findButton("Regenerate"));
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

  it("should show the details of the trusted server certificate", async () => {
    const trusted = await createServerCertificate();
    const dev = await createOPCDevice(client, {
      properties: {
        connection: { ...SECURED_CONNECTION, serverCertificate: trusted.key },
      },
    });
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ deviceKey: dev.key }], {
      client,
    });
    expect(await findDialogTriggerByText(trusted.name)).toBeTruthy();
    fireEvent.click(await screen.findByRole("button", { name: "Details" }));
    expect(await screen.findByText("SHA-256")).toBeTruthy();
    expect(
      screen.queryByText("No certificate yet. Connect to get one from the server."),
    ).toBeNull();
  });

  it("should say when the server sends a certificate other than the pinned one", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const loaded = await answerGetCertificate(scan);
    const trusted = await createServerCertificate();
    const dev = await createOPCDevice(client, {
      rack: rack.key,
      properties: {
        connection: { ...SECURED_CONNECTION, serverCertificate: trusted.key },
      },
    });
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ deviceKey: dev.key }], {
      client,
    });
    await loaded.answered;
    await findDialogTriggerByText(trusted.name);
    const rejected = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Server certificate not trusted",
      description: "The Driver does not trust the server certificate yet.",
      data: { serverCertificate: REPLACED_SERVER_CERTIFICATE },
    });
    pressSubmit();
    await rejected.answered;
    expect(
      await screen.findByText(
        "The server sent a different certificate. Compare its thumbprint with the certificate on the server, then trust it.",
      ),
    ).toBeTruthy();
    expect(screen.getByText(REPLACED_SERVER_CERTIFICATE.subject)).toBeTruthy();
  });

  it("should trust the certificate the server sent and connect again", async () => {
    const { scan, result } = await openWithDriverCertificate();
    expect(
      screen.getByText("No certificate yet. Connect to get one from the server."),
    ).toBeTruthy();
    const rejected = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Server certificate not trusted",
      description: "The Driver does not trust the server certificate yet.",
      data: { serverCertificate: SERVER_CERTIFICATE },
    });
    pressSubmit();
    await rejected.answered;
    expect(await screen.findByText(SERVER_CERTIFICATE.subject)).toBeTruthy();
    expect(screen.getByText("Server certificate not trusted")).toBeTruthy();
    const accepted = await answerNextCommand(client, scan, TEST_CONNECTION);
    fireEvent.click(findButton("Trust and connect"));
    await accepted.answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a device");
    const dev = await client.devices.retrieve({ key, schemas: OPCUA.Device.SCHEMAS });
    const trusted = await client.certificates.retrieve(
      dev.properties.connection.serverCertificate,
    );
    expect(trusted).toMatchObject({
      name: `${dev.name} server certificate`,
      source: "stored",
      pem: SERVER_CERTIFICATE.pem,
    });
  });

  describe("trust of a device's server certificate", () => {
    const OFFERED = { ...REPLACED_SERVER_CERTIFICATE, pem: CERTIFICATE.pem };

    /** Trusts the certificate that the server offers to the device, and saves it. */
    const trustOffer = async (scan: task.Task, deviceKey: string) => {
      const loaded = await answerGetCertificate(scan);
      const { result } = await renderModalOpener(
        OPCUA.Device.useConnectModal,
        [{ deviceKey }],
        { client },
      );
      await loaded.answered;
      const rejected = await answerNextCommand(client, scan, {
        ...TEST_CONNECTION,
        variant: "error",
        message: "Server certificate not trusted",
        description: "The Driver does not trust the server certificate yet.",
        data: { serverCertificate: OFFERED },
      });
      pressSubmit();
      await rejected.answered;
      await screen.findByText(OFFERED.subject);
      const accepted = await answerNextCommand(client, scan, TEST_CONNECTION);
      fireEvent.click(findButton("Trust and connect"));
      await accepted.answered;
      await result();
      const saved = await client.devices.retrieve({
        key: deviceKey,
        schemas: OPCUA.Device.SCHEMAS,
      });
      return saved.properties.connection.serverCertificate;
    };

    it("should replace the certificate in place when only the device uses it", async () => {
      const rack = await createRunningRack(client, "opc");
      const scan = await createScanTask(rack);
      const trusted = await createServerCertificate();
      const dev = await createOPCDevice(client, {
        rack: rack.key,
        properties: {
          connection: { ...SECURED_CONNECTION, serverCertificate: trusted.key },
        },
      });
      expect(await trustOffer(scan, dev.key)).toBe(trusted.key);
      expect(await client.certificates.retrieve(trusted.key)).toMatchObject({
        name: trusted.name,
        pem: CERTIFICATE.pem,
      });
    });

    it("should save a new certificate when the current one has a private key", async () => {
      const rack = await createRunningRack(client, "opc");
      const scan = await createScanTask(rack);
      const keyed = await createClientCertificate(CERTIFICATE.privateKeyPem);
      const dev = await createOPCDevice(client, {
        rack: rack.key,
        properties: {
          connection: { ...SECURED_CONNECTION, serverCertificate: keyed.key },
        },
      });
      const key = await trustOffer(scan, dev.key);
      expect(key).not.toBe(keyed.key);
      expect(await client.certificates.retrieve(key)).toMatchObject({
        name: `${dev.name} server certificate`,
        pem: CERTIFICATE.pem,
      });
    });

    it("should save a new certificate when another device uses the current one", async () => {
      const rack = await createRunningRack(client, "opc");
      const scan = await createScanTask(rack);
      const trusted = await createServerCertificate();
      const properties = {
        connection: { ...SECURED_CONNECTION, serverCertificate: trusted.key },
      };
      const dev = await createOPCDevice(client, { rack: rack.key, properties });
      await createOPCDevice(client, { rack: rack.key, properties });
      const key = await trustOffer(scan, dev.key);
      expect(key).not.toBe(trusted.key);
      expect(await client.certificates.retrieve(key)).toMatchObject({
        name: `${dev.name} server certificate`,
        pem: CERTIFICATE.pem,
      });
      expect(await client.certificates.retrieve(trusted.key)).toMatchObject({
        pem: SERVER_CERTIFICATE.pem,
      });
    });
  });

  it("should show why the server rejected the Driver certificate at its field", async () => {
    const { scan } = await openWithDriverCertificate();
    const description =
      "The server rejected the connection's security checks (BadSecurityChecksFailed).";
    const rejected = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Server rejected the Driver certificate",
      description,
      data: { clientCertificateRejected: true },
    });
    pressSubmit();
    await rejected.answered;
    expect(await screen.findByText(description)).toBeTruthy();
    expect(screen.getByText("Server rejected the Driver certificate")).toBeTruthy();
  });

  it("should clear the rejection when another client certificate is chosen", async () => {
    const { scan } = await openWithDriverCertificate();
    const description = "The server rejected the connection's security checks.";
    const rejected = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Server rejected the Driver certificate",
      description,
      data: { clientCertificateRejected: true },
    });
    pressSubmit();
    await rejected.answered;
    await screen.findByText(description);
    fireEvent.click(screen.getByText("Saved certificate"));
    await waitFor(() => expect(screen.queryByText(description)).toBeNull());
  });

  it("should show the client certificate of a device that names one", async () => {
    const own = await createClientCertificate(CERTIFICATE.privateKeyPem);
    const dev = await createOPCDevice(client, {
      properties: {
        connection: { ...SECURED_CONNECTION, clientCertificate: own.key },
      },
    });
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ deviceKey: dev.key }], {
      client,
    });
    expect(await findDialogTriggerByText(own.name)).toBeTruthy();
  });

  it("should offer only certificates with a private key as the client certificate", async () => {
    const prefix = uniqueName("opc_keyed");
    const keyed = await client.certificates.create({
      name: `${prefix} keyed`,
      source: "stored",
      pem: CERTIFICATE.pem,
      privateKeyPem: CERTIFICATE.privateKeyPem,
    });
    const bare = await client.certificates.create({
      name: `${prefix} bare`,
      source: "stored",
      pem: CERTIFICATE.pem,
    });
    const dev = await createOPCDevice(client, {
      properties: {
        connection: { ...SECURED_CONNECTION, clientCertificate: keyed.key },
      },
    });
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ deviceKey: dev.key }], {
      client,
    });
    fireEvent.click(await findDialogTriggerByText(keyed.name));
    fireEvent.change(screen.getByPlaceholderText("Search certificates..."), {
      target: { value: prefix },
    });
    await findOption("certificate", keyed.name);
    expect(screen.queryByRole("option", { name: new RegExp(bare.name) })).toBeNull();
  });

  it("should clear the client certificate when the Driver certificate is chosen again", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const own = await createClientCertificate(CERTIFICATE.privateKeyPem);
    const dev = await createOPCDevice(client, {
      rack: rack.key,
      properties: {
        connection: { ...SECURED_CONNECTION, clientCertificate: own.key },
      },
    });
    const { result } = await renderModalOpener(
      OPCUA.Device.useConnectModal,
      [{ deviceKey: dev.key }],
      { client },
    );
    await findDialogTriggerByText(own.name);
    fireEvent.click(screen.getByText("Driver certificate"));
    await waitFor(() => expect(screen.queryByText(own.name)).toBeNull());
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    expect((await answered).args).not.toHaveProperty("grant");
    const key = await result();
    if (key == null) throw new Error("the modal closed without a device");
    const saved = await client.devices.retrieve({ key, schemas: OPCUA.Device.SCHEMAS });
    expect(saved.properties.connection.clientCertificate).toBe("");
  });

  it("should test a stored client certificate through a grant", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const own = await createClientCertificate(CERTIFICATE.privateKeyPem);
    const dev = await createOPCDevice(client, {
      rack: rack.key,
      properties: {
        connection: { ...SECURED_CONNECTION, clientCertificate: own.key },
      },
    });
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ deviceKey: dev.key }], {
      client,
    });
    await findDialogTriggerByText(own.name);
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    expect((await answered).args).toEqual({ grant: expect.any(String) });
  });

  it("should test a file client certificate through a grant", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const own = await client.certificates.create({
      name: uniqueName("opc_client_file"),
      source: "file",
      certificatePath: "/etc/opcua/client.der",
      privateKeyFile: "client.pem",
      rack: rack.key,
    });
    const dev = await createOPCDevice(client, {
      rack: rack.key,
      properties: {
        connection: { ...SECURED_CONNECTION, clientCertificate: own.key },
      },
    });
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ deviceKey: dev.key }], {
      client,
    });
    await findDialogTriggerByText(own.name);
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    expect((await answered).args).toEqual({ grant: expect.any(String) });
  });

  it("should refuse a stored client certificate with no private key", async () => {
    const rack = await createRunningRack(client, "opc");
    await createScanTask(rack);
    const own = await createClientCertificate();
    const dev = await createOPCDevice(client, {
      rack: rack.key,
      properties: {
        connection: { ...SECURED_CONNECTION, clientCertificate: own.key },
      },
    });
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ deviceKey: dev.key }], {
      client,
    });
    await findDialogTriggerByText(own.name);
    pressSubmit();
    expect(
      await screen.findByText(`Certificate ${own.name} has no private key.`),
    ).toBeTruthy();
  });

  it("should test an unsecured connection without its client certificate", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const own = await createClientCertificate();
    const dev = await createOPCDevice(client, {
      rack: rack.key,
      properties: {
        connection: {
          ...OPCUA.Device.ZERO_PROPERTIES.connection,
          clientCertificate: own.key,
        },
      },
    });
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ deviceKey: dev.key }], {
      client,
    });
    await screen.findByLabelText("Username");
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    expect((await answered).args).not.toHaveProperty("grant");
  });

  it("should save certificate validation as disabled when its switch is off", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const { result } = await renderModalOpener(
      OPCUA.Device.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.click(await screen.findByText("Sign"));
    await screen.findByText("Validate server certificate");
    const validation = getSwitch("Validate server certificate");
    expect(validation.checked).toBe(true);
    fireEvent.click(validation);
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a device");
    const dev = await client.devices.retrieve({ key, schemas: OPCUA.Device.SCHEMAS });
    expect(dev.properties.connection.certificateValidationDisabled).toBe(true);
  });

  it("should set the security mode and policy from an endpoint the server lists", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const { result } = await renderModalOpener(
      OPCUA.Device.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    const listed = await answerNextCommand(client, scan, {
      ...GET_ENDPOINTS,
      data: { endpoints: ENDPOINTS },
    });
    fireEvent.click(await screen.findByText("Find endpoints"));
    await listed.answered;
    fireEvent.click(await findEndpointTrigger());
    fireEvent.click(
      await waitFor(() =>
        within(screen.getAllByRole("dialog").at(-1) ?? document.body).getByText(
          "Sign and encrypt, AES 256-bit with SHA-256",
        ),
      ),
    );
    await screen.findByText("Client certificate");
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a device");
    const dev = await client.devices.retrieve({ key, schemas: OPCUA.Device.SCHEMAS });
    expect(dev.properties.connection).toMatchObject({
      securityMode: "SignAndEncrypt",
      securityPolicy: "Aes256_Sha256_RsaPss",
    });
  });

  it("should merge the endpoints, sort them, and mark unsupported policies", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    const listed = await answerNextCommand(client, scan, {
      ...GET_ENDPOINTS,
      data: { endpoints: ENDPOINTS },
    });
    fireEvent.click(await screen.findByText("Find endpoints"));
    await listed.answered;
    fireEvent.click(await findEndpointTrigger());
    const list = await waitFor(() => screen.getAllByRole("dialog").at(-1));
    if (list == null) throw new Error("the endpoint list did not open");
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
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ rack: rack.key }], {
      client,
    });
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

  it("should hide the endpoints of a rack the user moves away from", async () => {
    const first = await createRunningRack(client, "opc");
    const second = await createRunningRack(client, "opc");
    const scan = await createScanTask(first);
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ rack: first.key }], {
      client,
    });
    const listed = await answerNextCommand(client, scan, {
      ...GET_ENDPOINTS,
      data: { endpoints: ENDPOINTS },
    });
    fireEvent.click(await screen.findByText("Find endpoints"));
    await listed.answered;
    await findEndpointTrigger();
    fireEvent.click(await findDialogTriggerByText(first.name));
    const search = await waitFor(() => {
      const dialog = screen.getAllByRole("dialog").at(-1);
      if (dialog == null) throw new Error("the rack list did not open");
      return within(dialog).getByRole("textbox");
    });
    fireEvent.change(search, { target: { value: second.name } });
    fireEvent.click(await screen.findByText(second.name));
    await findDialogTriggerByText(second.name);
    expect(queryEndpointTrigger()).toBeNull();
  });

  it("should save the timeouts the user enters", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const { result } = await renderModalOpener(
      OPCUA.Device.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    commitFieldInput(await screen.findByDisplayValue<HTMLInputElement>("5s"), "2.5s");
    commitFieldInput(screen.getByDisplayValue<HTMLInputElement>("20min"), "1min 30s");
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a device");
    const dev = await client.devices.retrieve({ key, schemas: OPCUA.Device.SCHEMAS });
    expect(dev.properties.connection).toMatchObject({
      clientTimeoutMs: 2500,
      secureChannelLifetimeMs: 600_000,
      sessionTimeoutMs: 90_000,
    });
  });

  it("should test a password through a grant and save its secret", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    const password = await createPassword();
    const { result } = await renderModalOpener(
      OPCUA.Device.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByLabelText("Username"), {
      target: { value: "operator" },
    });
    fireEvent.click(await findDialogTriggerByText("No secret"));
    // The list pages, so a search finds the secret however many the Core holds.
    fireEvent.click(await findOption("secret", password.name));
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    expect((await answered).args).toEqual({ grant: expect.any(String) });
    const key = await result();
    if (key == null) throw new Error("the modal closed without a device");
    const dev = await client.devices.retrieve({ key, schemas: OPCUA.Device.SCHEMAS });
    expect(dev.properties.connection).toMatchObject({
      username: "operator",
      password: password.key,
    });
  });

  it("should test a connection with no password without a grant", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await createScanTask(rack);
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    await screen.findByLabelText("Username");
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSubmit();
    const { args } = await answered;
    expect(args).not.toHaveProperty("grant");
    expect(args).toHaveProperty("connection.password", "");
  });

  it("should name a timeout that is not a whole number of milliseconds", async () => {
    const rack = await createRunningRack(client, "opc");
    await createScanTask(rack);
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    commitFieldInput(await screen.findByDisplayValue<HTMLInputElement>("5s"), "1.5ms");
    expect(
      await screen.findByText("Request timeout must be a whole number"),
    ).toBeTruthy();
  });

  it("should wait twice the request timeout and a margin for the connection test", async () => {
    const rack = await createRunningRack(client, "opc");
    await createScanTask(rack);
    await renderModalOpener(OPCUA.Device.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(screen.getByPlaceholderText("opc.tcp://localhost:4840"), {
      target: { value: "opc.tcp://localhost:4840" },
    });
    commitFieldInput(await screen.findByDisplayValue<HTMLInputElement>("5s"), "100ms");
    pressSubmit();
    const message = `timed out after ${TimeSpan.milliseconds(2200).toString()}`;
    expect(await screen.findByText(message, { exact: false })).toBeTruthy();
  });
});
