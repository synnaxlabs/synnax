// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mqtt, type rack, type task, TimeSpan } from "@synnaxlabs/client";
import { createRunningRack, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { MQTT } from "@/feature/mqtt";
import { createTypedBroker } from "@/feature/mqtt/testutil";
import { pasteHost } from "@/platform/address/testutil";
import { createTestSink } from "@/platform/analytics/testutil";
import { createScanTask, submitAndPassTest } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { findOption } from "@/platform/picker/testutil";
import { createSecret } from "@/platform/secret/testutil";
import { commitFieldInput } from "@/platform/task/testutil";
import { findDialogTriggerByText, openSection } from "@/testutil";

const client = createTestClient();

// The modal saves only on a rack with a running Driver, and a heartbeat lasts one test.
const createRack = async () => await createRunningRack(client, "mqtt");

/** Submits the form, then passes its connection test on the rack. */
const submitAndPass = async (rack: rack.Key): Promise<task.Command> =>
  await submitAndPassTest(
    client,
    await createScanTask(client, { type: MQTT.Broker.SCAN_TYPE, rack }),
  );

const openEdit = async (key: string) =>
  await renderModalOpener(MQTT.Broker.useConnectModal, [{ deviceKey: key }], {
    client,
  });

const clickButton = (name: string) =>
  fireEvent.click(screen.getByRole("button", { name }));

describe("MQTT.Broker.useConnectModal", () => {
  it("should populate the form from an existing broker", async () => {
    const rack = await createRack();
    const broker = await createTypedBroker(client, rack.key);
    await openEdit(broker.key);
    await screen.findByDisplayValue(broker.name);
    expect(screen.getByDisplayValue(broker.address.host)).toBeTruthy();
  });

  it("should say what the closed sections of a broker hold", async () => {
    const rack = await createRack();
    const broker = await client.mqtt.brokers.create({
      rack: rack.key,
      name: uniqueName("mqtt_broker"),
      address: { host: "localhost" },
      clientId: "press-1",
      keepAlive: TimeSpan.seconds(45),
    });
    await openEdit(broker.key);
    await screen.findByRole("button", { name: "Client ID press-1 1 changed" });
    screen.getByRole("button", { name: "Timing 45s keep alive 1 changed" });
  });

  it("should require a host", async () => {
    const rack = await createRack();
    await renderModalOpener(MQTT.Broker.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    await screen.findByRole("dialog");
    pressSubmit();
    expect(await screen.findByText("Host is required")).toBeTruthy();
  });

  it("should create a broker and report it", async () => {
    const rack = await createRack();
    const analytics = createTestSink();
    const name = uniqueName("mqtt_broker");
    await renderModalOpener(MQTT.Broker.useConnectModal, [{ rack: rack.key }], {
      client,
      analytics,
    });
    fireEvent.change(await screen.findByPlaceholderText("Broker name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "mqtt.example.com" },
    });
    expect((await submitAndPass(rack.key)).args).toMatchObject({
      broker: { name, rack: rack.key, address: { host: "mqtt.example.com" } },
    });
    await waitFor(async () => {
      const [broker] = await client.mqtt.brokers.retrieve({
        where: { name: { eq: name } },
      });
      expect(broker).toMatchObject({
        rack: rack.key,
        address: { host: "mqtt.example.com" },
        transport: { type: "plaintext" },
        auth: { type: "none" },
        sparkplug: { mode: { type: "passive" } },
      });
    });
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("device_connected", {
        integration: "mqtt",
      }),
    );
  });

  it("should save an edit, keep the fields it did not change, and report nothing", async () => {
    const rack = await createRack();
    const broker = await createTypedBroker(client, rack.key);
    const analytics = createTestSink();
    const { result } = await renderModalOpener(
      MQTT.Broker.useConnectModal,
      [{ deviceKey: broker.key }],
      { client, analytics },
    );
    const renamed = uniqueName("renamed");
    fireEvent.change(await screen.findByDisplayValue(broker.name), {
      target: { value: renamed },
    });
    pressSubmit();
    expect(await result()).toBe(broker.key);
    expect(await client.mqtt.brokers.retrieve({ key: broker.key })).toMatchObject({
      name: renamed,
      address: broker.address,
      transport: broker.transport,
    });
    expect(analytics.capture).not.toHaveBeenCalledWith(
      "device_connected",
      expect.anything(),
    );
  });

  it("should switch an edit to TLS and keep the other fields", async () => {
    const rack = await createRack();
    const broker = await createTypedBroker(client, rack.key);
    await openEdit(broker.key);
    await screen.findByDisplayValue(broker.name);
    clickButton("TLS");
    // The key keeps the test from closing the open connection of the broker.
    expect((await submitAndPass(rack.key)).args).toMatchObject({
      broker: { key: broker.key, transport: { type: "tls" } },
    });
    await waitFor(async () =>
      expect(await client.mqtt.brokers.retrieve({ key: broker.key })).toMatchObject({
        name: broker.name,
        address: broker.address,
        transport: { type: "tls", serverTrust: { type: "system_roots" } },
      }),
    );
  });

  it("should save a username with a password secret", async () => {
    const rack = await createRack();
    const broker = await createTypedBroker(client, rack.key);
    const password = await createSecret(client, []);
    await openEdit(broker.key);
    await screen.findByDisplayValue(broker.name);
    clickButton("Username");
    fireEvent.change(await screen.findByRole("textbox", { name: /^Username/ }), {
      target: { value: "operator" },
    });
    fireEvent.click(await findDialogTriggerByText("No secret"));
    fireEvent.click(await findOption("secret", password.name));
    expect((await submitAndPass(rack.key)).args).toEqual({ grant: expect.any(String) });
    await waitFor(async () =>
      expect(await client.mqtt.brokers.retrieve({ key: broker.key })).toMatchObject({
        auth: { type: "username", username: "operator", password: password.key },
      }),
    );
  });

  it("should save a username with no password", async () => {
    const rack = await createRack();
    const broker = await createTypedBroker(client, rack.key);
    await openEdit(broker.key);
    await screen.findByDisplayValue(broker.name);
    clickButton("Username");
    fireEvent.change(await screen.findByRole("textbox", { name: /^Username/ }), {
      target: { value: "operator" },
    });
    await submitAndPass(rack.key);
    await waitFor(async () =>
      expect((await client.mqtt.brokers.retrieve({ key: broker.key })).auth).toEqual({
        type: "username",
        username: "operator",
      }),
    );
  });

  it("should save a primary Sparkplug host ID", async () => {
    const rack = await createRack();
    const broker = await createTypedBroker(client, rack.key);
    await openEdit(broker.key);
    await screen.findByDisplayValue(broker.name);
    await openSection("Sparkplug B");
    clickButton("Primary host");
    fireEvent.change(await screen.findByLabelText(/^Host ID/), {
      target: { value: "scada" },
    });
    await submitAndPass(rack.key);
    await waitFor(async () =>
      expect(await client.mqtt.brokers.retrieve({ key: broker.key })).toMatchObject({
        name: broker.name,
        address: broker.address,
        sparkplug: { mode: { type: "primary", hostId: "scada" } },
      }),
    );
  });

  it("should open the Sparkplug section on a missing host ID", async () => {
    const broker = await createTypedBroker(client, (await createRack()).key);
    await openEdit(broker.key);
    await screen.findByDisplayValue(broker.name);
    await openSection("Sparkplug B");
    clickButton("Primary host");
    fireEvent.click(screen.getByRole("button", { name: /^Sparkplug B/ }));
    expect(screen.queryByLabelText(/^Host ID/)).toBeNull();
    pressSubmit();
    await screen.findByLabelText(/^Host ID/);
    expect(screen.getByText("Host ID is required")).toBeTruthy();
  });

  it("should open the Sparkplug section on a host ID that the Core refuses", async () => {
    const broker = await createTypedBroker(client, (await createRack()).key);
    await openEdit(broker.key);
    await screen.findByDisplayValue(broker.name);
    await openSection("Sparkplug B");
    clickButton("Primary host");
    fireEvent.change(await screen.findByLabelText(/^Host ID/), {
      target: { value: "plant/1" },
    });
    fireEvent.click(screen.getByRole("button", { name: /^Sparkplug B/ }));
    expect(screen.queryByLabelText(/^Host ID/)).toBeNull();
    await submitAndPass(broker.rack);
    await screen.findByLabelText(/^Host ID/);
    expect(screen.getByText(/Host ID must not be empty or hold/)).toBeTruthy();
  });

  it("should show the default port of the transport", async () => {
    const rack = await createRack();
    await renderModalOpener(MQTT.Broker.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    await screen.findByPlaceholderText("1883");
    clickButton("TLS");
    expect(await screen.findByPlaceholderText("8883")).toBeTruthy();
  });

  it("should show a rename from another client while the modal is open", async () => {
    const rack = await createRack();
    const broker = await createTypedBroker(client, rack.key);
    await openEdit(broker.key);
    await screen.findByDisplayValue(broker.name);
    const renamed = uniqueName("remote");
    await createTestClient().mqtt.brokers.dispatch(
      broker.key,
      mqtt.broker.set({ path: ["name"], value: renamed }),
    );
    expect(await screen.findByDisplayValue(renamed)).toBeTruthy();
    expect(screen.getByDisplayValue(broker.address.host)).toBeTruthy();
  });

  describe("optional settings", () => {
    it("should save a client ID to the broker", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key);
      await openEdit(broker.key);
      await openSection("Client ID");
      fireEvent.change(await screen.findByPlaceholderText("Auto"), {
        target: { value: "plant-client" },
      });
      await submitAndPass(rack.key);
      await waitFor(async () =>
        expect((await client.mqtt.brokers.retrieve({ key: broker.key })).clientId).toBe(
          "plant-client",
        ),
      );
    });

    it("should load the client ID of a broker", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key, {
        clientId: "stored-client",
      });
      await openEdit(broker.key);
      await openSection("Client ID");
      expect(await screen.findByDisplayValue("stored-client")).toBeTruthy();
    });

    it("should store no client ID when the field is empty", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key, {
        clientId: "stored-client",
      });
      await openEdit(broker.key);
      await openSection("Client ID");
      fireEvent.change(await screen.findByDisplayValue("stored-client"), {
        target: { value: "" },
      });
      await submitAndPass(rack.key);
      await waitFor(async () =>
        expect(
          (await client.mqtt.brokers.retrieve({ key: broker.key })).clientId,
        ).toBeUndefined(),
      );
    });

    it("should save a keep alive to the broker", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key);
      await openEdit(broker.key);
      await openSection("Timing");
      commitFieldInput(await screen.findByDisplayValue<HTMLInputElement>("30s"), "45s");
      await submitAndPass(rack.key);
      await waitFor(async () =>
        expect(
          (await client.mqtt.brokers.retrieve({ key: broker.key })).keepAlive,
        ).toBe(Number(TimeSpan.seconds(45).valueOf())),
      );
    });

    it("should load the keep alive of a broker", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key, {
        keepAlive: Number(TimeSpan.seconds(45).valueOf()),
      });
      await openEdit(broker.key);
      await openSection("Timing");
      expect(await screen.findByDisplayValue("45s")).toBeTruthy();
    });

    it("should read a keep alive typed as a number alone in seconds", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key);
      await openEdit(broker.key);
      await openSection("Timing");
      commitFieldInput(await screen.findByDisplayValue<HTMLInputElement>("30s"), "45");
      await submitAndPass(rack.key);
      await waitFor(async () =>
        expect(
          (await client.mqtt.brokers.retrieve({ key: broker.key })).keepAlive,
        ).toBe(Number(TimeSpan.seconds(45).valueOf())),
      );
    });

    it("should refuse a keep alive that is not a whole number of seconds", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key);
      await openEdit(broker.key);
      await openSection("Timing");
      const input = await screen.findByDisplayValue<HTMLInputElement>("30s");
      fireEvent.focus(input);
      fireEvent.change(input, { target: { value: "1.5s" } });
      expect(
        await screen.findByText("Keep alive must be a whole number of seconds"),
      ).toBeTruthy();
    });

    it("should refuse a keep alive longer than MQTT allows", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key);
      await openEdit(broker.key);
      await openSection("Timing");
      const input = await screen.findByDisplayValue<HTMLInputElement>("30s");
      fireEvent.focus(input);
      fireEvent.change(input, { target: { value: "65536s" } });
      expect(
        await screen.findByText("Keep alive must be 18h 12min 15s or less"),
      ).toBeTruthy();
    });

    it("should save Sparkplug groups to the broker", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key);
      await openEdit(broker.key);
      await screen.findByDisplayValue(broker.name);
      await openSection("Sparkplug B");
      commitFieldInput(
        screen.getByPlaceholderText<HTMLInputElement>("All groups"),
        "plant, line 2,",
      );
      await submitAndPass(rack.key);
      await waitFor(async () =>
        expect(
          (await client.mqtt.brokers.retrieve({ key: broker.key })).sparkplug.groups,
        ).toEqual(["plant", "line 2"]),
      );
    });

    it("should load the Sparkplug groups of a broker", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key, {
        sparkplug: { groups: ["plant", "line 2"] },
      });
      await openEdit(broker.key);
      await openSection("Sparkplug B passive, plant, line 2");
      expect(await screen.findByDisplayValue("plant, line 2")).toBeTruthy();
    });
  });

  it("should turn TLS on from a pasted URL", async () => {
    await renderModalOpener(MQTT.Broker.useConnectModal, [{}], { client });
    await screen.findByPlaceholderText("1883");
    pasteHost("mqtts://broker.example.com");
    await screen.findByPlaceholderText("8883");
    screen.getByText("Trust");
    expect(screen.getByLabelText(/^Host/)).toHaveValue("broker.example.com");
  });
});
