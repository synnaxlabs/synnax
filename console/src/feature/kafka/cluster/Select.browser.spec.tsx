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

import { Kafka } from "@/feature/kafka";
import { createRack, createTypedCluster } from "@/feature/kafka/testutil";
import { renderWithDeviceForm } from "@/platform/device/testutil";
import { Modals } from "@/platform/modals";
import { findDialogTrigger } from "@/testutil";

const client = createTestClient();

describe("Kafka.Cluster.Select", async () => {
  const rack = await createRack(client);

  it("should show the selected cluster in the trigger", async () => {
    const cluster = await createTypedCluster(client, rack.key);
    await renderWithDeviceForm(<Kafka.Cluster.Select />, {
      deviceKey: cluster.key,
      client,
    });
    expect(screen.getByText("Kafka cluster")).toBeTruthy();
    const trigger = await findDialogTrigger();
    await waitFor(() => expect(trigger.textContent).toContain(cluster.name));
  });

  it("should bracket an IPv6 broker host before the port", async () => {
    const cluster = await createTypedCluster(client, rack.key, {
      brokers: [
        { host: "fe80::1", port: 9093 },
        { host: "kafka.example.com", port: 9092 },
      ],
    });
    await renderWithDeviceForm(<Kafka.Cluster.Select />, { deviceKey: "", client });
    fireEvent.click(await findDialogTrigger());
    fireEvent.change(await screen.findByPlaceholderText(/Search/), {
      target: { value: cluster.name },
    });
    const name = await screen.findByText(cluster.name);
    const item = name.closest("[class*='kafka-cluster-select__item']");
    expect(item?.textContent).toContain("[fe80::1]:9093");
  });

  it("should open the connect form from the footer", async () => {
    await renderWithDeviceForm(
      <>
        <Kafka.Cluster.Select />
        <Modals.Stack />
      </>,
      { deviceKey: "", client },
    );
    fireEvent.click(await findDialogTrigger());
    fireEvent.click(await screen.findByText("Connect Kafka cluster"));
    expect(await screen.findByPlaceholderText("Cluster name")).toBeTruthy();
  });
});
