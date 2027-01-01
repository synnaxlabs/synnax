// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { MQTT } from "@/feature/mqtt";
import { createRack, createTypedBroker } from "@/feature/mqtt/testutil";
import { renderWithDeviceForm } from "@/platform/device/testutil";
import { Modals } from "@/platform/modals";
import { findDialogTrigger } from "@/testutil";

const client = createTestClient();

describe("MQTT.Broker.Select", async () => {
  const rack = await createRack(client);

  it("should show the selected broker in the trigger", async () => {
    const broker = await createTypedBroker(client, rack.key);
    await renderWithDeviceForm(<MQTT.Broker.Select />, {
      deviceKey: broker.key,
      client,
    });
    expect(screen.getByText("MQTT broker")).toBeTruthy();
    const trigger = await findDialogTrigger();
    await waitFor(() => expect(trigger.textContent).toContain(broker.name));
  });

  it("should list each broker with its address", async () => {
    const broker = await client.mqtt.brokers.create({
      rack: rack.key,
      name: `mqtt_broker_${rack.key}_listed`,
      address: { host: "listed.example.com", port: 8883 },
    });
    await renderWithDeviceForm(<MQTT.Broker.Select />, { deviceKey: "", client });
    fireEvent.click(await findDialogTrigger());
    fireEvent.change(await screen.findByPlaceholderText(/Search/), {
      target: { value: broker.name },
    });
    const name = await screen.findByText(broker.name);
    const item = name.closest("[class*='mqtt-broker-select__item']");
    expect(item?.textContent).toContain("listed.example.com");
    expect(item?.textContent).toContain("8883");
  });

  it("should bracket an IPv6 broker host before the port", async () => {
    const broker = await createTypedBroker(client, rack.key, {
      address: { host: "fe80::1", port: 1883 },
    });
    await renderWithDeviceForm(<MQTT.Broker.Select />, { deviceKey: "", client });
    fireEvent.click(await findDialogTrigger());
    fireEvent.change(await screen.findByPlaceholderText(/Search/), {
      target: { value: broker.name },
    });
    const name = await screen.findByText(broker.name);
    const item = name.closest("[class*='mqtt-broker-select__item']");
    expect(item?.textContent).toContain("[fe80::1]:1883");
  });

  it("should open the connect form from the footer", async () => {
    await renderWithDeviceForm(
      <>
        <MQTT.Broker.Select />
        <Modals.Stack />
      </>,
      { deviceKey: "", client },
    );
    fireEvent.click(await findDialogTrigger());
    fireEvent.click(await screen.findByText("Connect MQTT broker"));
    expect(await screen.findByPlaceholderText("Broker name")).toBeTruthy();
  });
});
