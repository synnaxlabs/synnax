// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/feature/device";
import { Kafka } from "@/feature/kafka";
import { createTypedCluster } from "@/feature/kafka/testutil";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { findOption } from "@/platform/picker/testutil";
import { createSecret } from "@/platform/secret/testutil";
import { selectFromDropdown } from "@/platform/task/testutil";
import { findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

// The modal saves only on a rack with a running Driver, and a heartbeat lasts one test.
const createRack = async () => await createRunningRack(client, "kafka");

const openEdit = async (key: string) =>
  await renderModalOpener(Kafka.Cluster.useConnectModal, [{ deviceKey: key }], {
    client,
  });

describe("Kafka.Cluster.useConnectModal", () => {
  it("should populate the form from an existing cluster", async () => {
    const rack = await createRack();
    const cluster = await createTypedCluster(client, rack.key);
    await openEdit(cluster.key);
    await screen.findByDisplayValue(cluster.name);
    expect(screen.getByDisplayValue(cluster.brokers[0].host)).toBeTruthy();
  });

  it("should require a broker host", async () => {
    const rack = await createRack();
    await renderModalOpener(Kafka.Cluster.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    await screen.findByRole("dialog");
    pressSubmit();
    expect(await screen.findByText("Host is required")).toBeTruthy();
  });

  it("should create a cluster with two brokers", async () => {
    const rack = await createRack();
    const name = uniqueName("kafka_cluster");
    await renderModalOpener(Kafka.Cluster.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(await screen.findByPlaceholderText("Cluster name"), {
      target: { value: name },
    });
    fireEvent.click(screen.getByText("Add broker"));
    const hosts = await screen.findAllByPlaceholderText("broker.example.com");
    fireEvent.change(hosts[0], { target: { value: "a.example.com" } });
    fireEvent.change(hosts[1], { target: { value: "b.example.com" } });
    pressSubmit();
    await waitFor(async () => {
      const [cluster] = await client.kafka.clusters.retrieve({
        where: { name: { eq: name } },
      });
      expect(cluster).toMatchObject({
        rack: rack.key,
        brokers: [{ host: "a.example.com" }, { host: "b.example.com" }],
        transport: { type: "plaintext" },
        auth: { mechanism: "none" },
      });
    });
  });

  it("should save an edit and keep the fields it did not change", async () => {
    const rack = await createRack();
    const cluster = await createTypedCluster(client, rack.key);
    await openEdit(cluster.key);
    const renamed = uniqueName("renamed");
    fireEvent.change(await screen.findByDisplayValue(cluster.name), {
      target: { value: renamed },
    });
    pressSubmit();
    await waitFor(async () =>
      expect(await client.kafka.clusters.retrieve({ key: cluster.key })).toMatchObject({
        name: renamed,
        brokers: cluster.brokers,
        transport: cluster.transport,
      }),
    );
  });

  it("should switch an edit to TLS and keep the other fields", async () => {
    const rack = await createRack();
    const cluster = await createTypedCluster(client, rack.key);
    await openEdit(cluster.key);
    await screen.findByDisplayValue(cluster.name);
    await selectFromDropdown("Plaintext", "TLS");
    pressSubmit();
    await waitFor(async () =>
      expect(await client.kafka.clusters.retrieve({ key: cluster.key })).toMatchObject({
        name: cluster.name,
        brokers: cluster.brokers,
        transport: { type: "tls", serverTrust: { type: "system_roots" } },
      }),
    );
  });

  it("should save SCRAM credentials with a password secret", async () => {
    const rack = await createRack();
    const cluster = await createTypedCluster(client, rack.key);
    const password = await createSecret(client, []);
    await openEdit(cluster.key);
    await screen.findByDisplayValue(cluster.name);
    await selectFromDropdown("None", "SCRAM-SHA-512");
    fireEvent.change(await screen.findByPlaceholderText("username"), {
      target: { value: "operator" },
    });
    fireEvent.click(await findDialogTriggerByText("Select a secret"));
    fireEvent.click(await findOption("secret", password.name));
    pressSubmit();
    await waitFor(async () =>
      expect(await client.kafka.clusters.retrieve({ key: cluster.key })).toMatchObject({
        auth: {
          mechanism: "scram_sha_512",
          username: "operator",
          password: password.key,
        },
      }),
    );
  });

  it("should focus a broker row that the user adds", async () => {
    const rack = await createRack();
    await renderModalOpener(Kafka.Cluster.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.click(await screen.findByText("Add broker"));
    await waitFor(() => {
      const hosts = screen.getAllByPlaceholderText("broker.example.com");
      expect(document.activeElement).toBe(hosts[1]);
    });
  });

  it("should focus the row that takes the place of a removed broker", async () => {
    const rack = await createRack();
    await renderModalOpener(Kafka.Cluster.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.click(await screen.findByText("Add broker"));
    fireEvent.click(screen.getByText("Add broker"));
    const hosts = await screen.findAllByPlaceholderText("broker.example.com");
    fireEvent.change(hosts[2], { target: { value: "c.example.com" } });
    fireEvent.click(screen.getAllByLabelText("Remove broker")[1]);
    await waitFor(() =>
      expect(document.activeElement).toBe(screen.getByDisplayValue("c.example.com")),
    );
  });
});

describe("Device.useConnectModal for Kafka", () => {
  it("should open the typed cluster form from the picker", async () => {
    const rack = await createRack();
    await renderModalOpener(
      Device.useConnectModal,
      [{ integration: "kafka", rack: rack.key }],
      { client },
    );
    expect(await screen.findAllByText("Transport")).not.toHaveLength(0);
  });
});
