// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mqtt, TimeSpan } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { MQTT } from "@/feature/mqtt";
import { createTypedBroker } from "@/feature/mqtt/testutil";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { findOption } from "@/platform/picker/testutil";
import { createSecret } from "@/platform/secret/testutil";
import { commitFieldInput, selectFromDropdown } from "@/platform/task/testutil";
import { findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

// The modal saves only on a rack with a running Driver, and a heartbeat lasts one test.
const createRack = async () => await createRunningRack(client, "mqtt");

const openEdit = async (key: string) =>
  await renderModalOpener(MQTT.Broker.useConnectModal, [{ deviceKey: key }], {
    client,
  });

// openAdvanced opens the edit form of the broker with key and shows its advanced
// settings.
const openAdvanced = async (key: string, name: string) => {
  await openEdit(key);
  await screen.findByDisplayValue(name);
  fireEvent.click(screen.getByRole("button", { name: "Show" }));
};

describe("MQTT.Broker.useConnectModal", () => {
  it("should populate the form from an existing broker", async () => {
    const rack = await createRack();
    const broker = await createTypedBroker(client, rack.key);
    await openEdit(broker.key);
    await screen.findByDisplayValue(broker.name);
    expect(screen.getByDisplayValue(broker.address.host)).toBeTruthy();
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

  it("should create a broker", async () => {
    const rack = await createRack();
    const name = uniqueName("mqtt_broker");
    await renderModalOpener(MQTT.Broker.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(await screen.findByPlaceholderText("Broker name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "mqtt.example.com" },
    });
    pressSubmit();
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
  });

  it("should save an edit and keep the fields it did not change", async () => {
    const rack = await createRack();
    const broker = await createTypedBroker(client, rack.key);
    await openEdit(broker.key);
    const renamed = uniqueName("renamed");
    fireEvent.change(await screen.findByDisplayValue(broker.name), {
      target: { value: renamed },
    });
    pressSubmit();
    await waitFor(async () =>
      expect(await client.mqtt.brokers.retrieve({ key: broker.key })).toMatchObject({
        name: renamed,
        address: broker.address,
        transport: broker.transport,
      }),
    );
  });

  it("should switch an edit to TLS and keep the other fields", async () => {
    const rack = await createRack();
    const broker = await createTypedBroker(client, rack.key);
    await openEdit(broker.key);
    await screen.findByDisplayValue(broker.name);
    await selectFromDropdown("Plaintext", "TLS");
    pressSubmit();
    await waitFor(async () =>
      expect(await client.mqtt.brokers.retrieve({ key: broker.key })).toMatchObject({
        name: broker.name,
        address: broker.address,
        transport: { type: "tls", serverTrust: { type: "system_roots" } },
      }),
    );
  });

  it("should save a user name with a password secret", async () => {
    const rack = await createRack();
    const broker = await createTypedBroker(client, rack.key);
    const password = await createSecret(client, []);
    await openEdit(broker.key);
    await screen.findByDisplayValue(broker.name);
    await selectFromDropdown("None", "Username");
    fireEvent.change(await screen.findByRole("textbox", { name: /^Username/ }), {
      target: { value: "operator" },
    });
    fireEvent.click(await findDialogTriggerByText("No secret"));
    fireEvent.click(await findOption("secret", password.name));
    pressSubmit();
    await waitFor(async () =>
      expect(await client.mqtt.brokers.retrieve({ key: broker.key })).toMatchObject({
        auth: { type: "username", username: "operator", password: password.key },
      }),
    );
  });

  it("should save a user name with no password", async () => {
    const rack = await createRack();
    const broker = await createTypedBroker(client, rack.key);
    await openEdit(broker.key);
    await screen.findByDisplayValue(broker.name);
    await selectFromDropdown("None", "Username");
    fireEvent.change(await screen.findByRole("textbox", { name: /^Username/ }), {
      target: { value: "operator" },
    });
    pressSubmit();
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
    await selectFromDropdown("Passive", "Primary host");
    fireEvent.change(await screen.findByLabelText(/^Host ID/), {
      target: { value: "scada" },
    });
    pressSubmit();
    await waitFor(async () =>
      expect(await client.mqtt.brokers.retrieve({ key: broker.key })).toMatchObject({
        name: broker.name,
        address: broker.address,
        sparkplug: { mode: { type: "primary", hostId: "scada" } },
      }),
    );
  });

  it("should show the default port of the transport", async () => {
    const rack = await createRack();
    await renderModalOpener(MQTT.Broker.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    await screen.findByPlaceholderText("1883");
    await selectFromDropdown("Plaintext", "TLS");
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

  describe("advanced settings", () => {
    it("should hide the advanced settings until they are shown", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key);
      await openEdit(broker.key);
      await screen.findByDisplayValue(broker.name);
      expect(screen.queryByPlaceholderText("Auto")).toBeNull();
      fireEvent.click(screen.getByRole("button", { name: "Show" }));
      expect(await screen.findByPlaceholderText("Auto")).toBeTruthy();
      fireEvent.click(screen.getByRole("button", { name: "Hide" }));
      expect(screen.queryByPlaceholderText("Auto")).toBeNull();
    });

    it("should save a client ID to the broker", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key);
      await openAdvanced(broker.key, broker.name);
      fireEvent.change(await screen.findByPlaceholderText("Auto"), {
        target: { value: "plant-client" },
      });
      pressSubmit();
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
      expect(await screen.findByDisplayValue("stored-client")).toBeTruthy();
    });

    it("should store no client ID when the field is empty", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key, {
        clientId: "stored-client",
      });
      await openEdit(broker.key);
      fireEvent.change(await screen.findByDisplayValue("stored-client"), {
        target: { value: "" },
      });
      pressSubmit();
      await waitFor(async () =>
        expect(
          (await client.mqtt.brokers.retrieve({ key: broker.key })).clientId,
        ).toBeUndefined(),
      );
    });

    it("should keep the advanced settings open while a stored client ID is cleared", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key, {
        clientId: "stored-client",
      });
      await openEdit(broker.key);
      fireEvent.change(await screen.findByDisplayValue("stored-client"), {
        target: { value: "" },
      });
      expect(screen.getByPlaceholderText("Auto")).toBeTruthy();
      expect(screen.getByRole("button", { name: "Hide" })).toBeTruthy();
    });

    it("should save a keep alive to the broker", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key);
      await openAdvanced(broker.key, broker.name);
      commitFieldInput(await screen.findByDisplayValue<HTMLInputElement>("30s"), "45s");
      pressSubmit();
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
      expect(await screen.findByDisplayValue("45s")).toBeTruthy();
    });

    it("should read a keep alive typed as a number alone in seconds", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key);
      await openAdvanced(broker.key, broker.name);
      commitFieldInput(await screen.findByDisplayValue<HTMLInputElement>("30s"), "45");
      pressSubmit();
      await waitFor(async () =>
        expect(
          (await client.mqtt.brokers.retrieve({ key: broker.key })).keepAlive,
        ).toBe(Number(TimeSpan.seconds(45).valueOf())),
      );
    });

    it("should refuse a keep alive that is not a whole number of seconds", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key);
      await openAdvanced(broker.key, broker.name);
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
      await openAdvanced(broker.key, broker.name);
      const input = await screen.findByDisplayValue<HTMLInputElement>("30s");
      fireEvent.focus(input);
      fireEvent.change(input, { target: { value: "65536s" } });
      expect(
        await screen.findByText("Keep alive must be 18h 12min 15s or less"),
      ).toBeTruthy();
    });

    it("should show the advanced settings of a broker with a client ID", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key, {
        clientId: "stored-client",
      });
      await openEdit(broker.key);
      expect(await screen.findByDisplayValue("stored-client")).toBeTruthy();
      expect(screen.getByRole("button", { name: "Hide" })).toBeTruthy();
    });

    it("should save Sparkplug groups to the broker", async () => {
      const rack = await createRack();
      const broker = await createTypedBroker(client, rack.key);
      await openEdit(broker.key);
      await screen.findByDisplayValue(broker.name);
      commitFieldInput(
        screen.getByPlaceholderText<HTMLInputElement>("All groups"),
        "plant, line 2,",
      );
      pressSubmit();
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
      expect(await screen.findByDisplayValue("plant, line 2")).toBeTruthy();
    });
  });
});
