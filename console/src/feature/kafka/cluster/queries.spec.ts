// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { kafka, NotFoundError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Kafka } from "@/feature/kafka";
import { createRack, createTypedCluster } from "@/feature/kafka/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("Kafka cluster queries", async () => {
  const rack = await createRack(client);

  it("should retrieve the cluster with its status", async () => {
    const cluster = await createTypedCluster(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () => Kafka.Cluster.useRetrieve({ key: cluster.key }),
      {
        wrapper,
      },
    );
    await waitFor(() => expect(result.current.data?.key).toBe(cluster.key));
    expect(result.current.data?.status?.owner).toEqual(
      kafka.cluster.resourceID(cluster.key),
    );
  });

  it("should rename the cluster and keep its other fields", async () => {
    const name = uniqueName("Plant");
    const cluster = await createTypedCluster(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Kafka.Cluster.useRename(), { wrapper });
    await act(async () => {
      await result.current.updateAsync({ key: cluster.key, name });
    });
    const got = await client.kafka.clusters.retrieve({ key: cluster.key });
    expect(got.name).toBe(name);
    expect(got.brokers).toEqual(cluster.brokers);
    expect(got.transport).toEqual(cluster.transport);
  });

  it("should delete the cluster", async () => {
    const cluster = await createTypedCluster(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Kafka.Cluster.useDelete(), { wrapper });
    await act(async () => {
      await result.current.updateAsync(cluster.key);
    });
    await expect(client.kafka.clusters.retrieve({ key: cluster.key })).rejects.toThrow(
      NotFoundError,
    );
  });

  it("should edit a cluster that a create stored before its response was lost", async () => {
    const name = uniqueName("Recovered");
    const cluster = await createTypedCluster(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () =>
        Kafka.Cluster.useForm({
          query: null,
          initialValues: { ...cluster, name },
        }),
      { wrapper },
    );
    await act(async () => {
      expect(await result.current.saveAsync()).toBe(true);
    });
    const got = await client.kafka.clusters.retrieve({ key: cluster.key });
    expect(got.name).toBe(name);
    expect(got.brokers).toEqual(cluster.brokers);
  });

  it("should create a cluster under a key that an earlier failed create set", async () => {
    const key = uuid.create();
    const name = uniqueName("kafka_cluster");
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () =>
        Kafka.Cluster.useForm({
          query: null,
          initialValues: {
            ...Kafka.Cluster.ZERO_FORM_VALUES,
            key,
            rack: rack.key,
            name,
            brokers: [{ host: "kafka.example.com" }],
          },
        }),
      { wrapper },
    );
    await act(async () => {
      expect(await result.current.saveAsync()).toBe(true);
    });
    const got = await client.kafka.clusters.retrieve({ key });
    expect(got.name).toBe(name);
  });

  it("should reset an open form when another client renames the cluster", async () => {
    const cluster = await createTypedCluster(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () => Kafka.Cluster.useForm({ query: { key: cluster.key } }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.form.value().name).toBe(cluster.name));
    const renamed = uniqueName("renamed");
    await createTestClient().kafka.clusters.dispatch(
      cluster.key,
      kafka.cluster.set({ path: ["name"], value: renamed }),
    );
    await waitFor(() => expect(result.current.form.value().name).toBe(renamed));
  });
});
