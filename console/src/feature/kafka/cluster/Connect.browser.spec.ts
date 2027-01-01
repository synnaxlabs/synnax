// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack, task } from "@synnaxlabs/client";
import { createRunningRack, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Kafka } from "@/feature/kafka";
import { createTypedCluster } from "@/feature/kafka/testutil";
import { createTestSink } from "@/platform/analytics/testutil";
import { Device } from "@/platform/device";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { findOption } from "@/platform/picker/testutil";
import { createSecret } from "@/platform/secret/testutil";
import { answerNextCommand } from "@/platform/task/testutil";
import { findDialogTriggerByText, getInputBounds, resizePage } from "@/testutil";

const client = createTestClient();

// The modal saves only on a rack with a running Driver, and a heartbeat lasts one test.
const createRack = async () => await createRunningRack(client, "kafka");

/** Submits the form, then passes its connection test on the rack. */
const submitAndPass = async (rackKey: rack.Key): Promise<task.Command> => {
  const rack = await client.racks.retrieve({ key: rackKey });
  const scan = await rack.createTask({
    name: uniqueName("kafka_scan"),
    type: Kafka.Cluster.SCAN_TYPE,
    config: {},
  });
  const { answered } = await answerNextCommand(client, scan, {
    type: Device.TEST_CONNECTION_COMMAND_TYPE,
  });
  pressSubmit();
  return await answered;
};

const openEdit = async (key: string) =>
  await renderModalOpener(Kafka.Cluster.useConnectModal, [{ deviceKey: key }], {
    client,
  });

const middle = (el: HTMLElement): number => {
  const { top, height } = el.getBoundingClientRect();
  return top + height / 2;
};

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

  it("should keep Remove broker on the line of the host when it needs a host", async () => {
    const rack = await createRack();
    await renderModalOpener(Kafka.Cluster.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.click(await screen.findByText("Add broker"));
    const [host] = await screen.findAllByLabelText(/^Host/);
    const [remove] = screen.getAllByRole("button", { name: "Remove broker" });
    const offset = (): number => middle(remove) - middle(host);
    const before = offset();
    // The small button ends on the bottom edge of the host.
    expect(Math.abs(before)).toBeLessThanOrEqual(2);
    pressSubmit();
    expect(await screen.findAllByText("Host is required")).toHaveLength(2);
    expect(offset()).toBe(before);
  });

  it("should create a cluster with two brokers and report it", async () => {
    const rack = await createRack();
    const analytics = createTestSink();
    const name = uniqueName("kafka_cluster");
    await renderModalOpener(Kafka.Cluster.useConnectModal, [{ rack: rack.key }], {
      client,
      analytics,
    });
    fireEvent.change(await screen.findByPlaceholderText("Cluster name"), {
      target: { value: name },
    });
    fireEvent.click(screen.getByText("Add broker"));
    const hosts = await screen.findAllByLabelText(/^Host/);
    fireEvent.change(hosts[0], { target: { value: "a.example.com" } });
    fireEvent.change(hosts[1], { target: { value: "b.example.com" } });
    const { args } = await submitAndPass(rack.key);
    expect(args).toEqual({
      cluster: {
        name,
        rack: rack.key,
        brokers: [{ host: "a.example.com" }, { host: "b.example.com" }],
        transport: { type: "plaintext" },
        auth: { mechanism: "none" },
      },
    });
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
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("device_connected", {
        integration: "kafka",
      }),
    );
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
    fireEvent.click(screen.getByRole("button", { name: "TLS" }));
    await submitAndPass(rack.key);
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
    fireEvent.click(screen.getByRole("button", { name: "SCRAM-SHA-512" }));
    fireEvent.change(await screen.findByLabelText(/^Username/), {
      target: { value: "operator" },
    });
    fireEvent.click(await findDialogTriggerByText("Select a secret"));
    fireEvent.click(await findOption("secret", password.name));
    const { args } = await submitAndPass(rack.key);
    expect(args).toEqual({ grant: expect.any(String) });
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

  it("should lay out the login equally wide on one line", async () => {
    await resizePage(1280, 1000);
    await renderModalOpener(Kafka.Cluster.useConnectModal, [{}], { client });
    await screen.findByRole("dialog");
    fireEvent.click(screen.getByRole("button", { name: "PLAIN" }));
    const passwordSelect = await findDialogTriggerByText("Select a secret");
    // The modal moves as it grows, so both boxes are read at one time.
    const password = passwordSelect.getBoundingClientRect();
    const username = getInputBounds(screen.getByLabelText(/^Username/));
    expect(password.top).toBeCloseTo(username.top, 0);
    expect(password.width).toBeCloseTo(username.width, 0);
    expect(screen.getByText("Password").textContent).toBe("Password *");
  });

  it("should focus a broker row that the user adds", async () => {
    const rack = await createRack();
    await renderModalOpener(Kafka.Cluster.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.click(await screen.findByText("Add broker"));
    await waitFor(() => {
      const hosts = screen.getAllByLabelText(/^Host/);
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
    const hosts = await screen.findAllByLabelText(/^Host/);
    fireEvent.change(hosts[2], { target: { value: "c.example.com" } });
    fireEvent.click(screen.getAllByLabelText("Remove broker")[1]);
    await waitFor(() =>
      expect(document.activeElement).toBe(screen.getByDisplayValue("c.example.com")),
    );
  });
});
