// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mqtt, NotFoundError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { MQTT } from "@/feature/mqtt";
import { createRack, createTypedBroker } from "@/feature/mqtt/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("MQTT broker queries", async () => {
  const rack = await createRack(client);

  it("should retrieve the broker with its status", async () => {
    const broker = await createTypedBroker(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => MQTT.Broker.useRetrieve({ key: broker.key }), {
      wrapper,
    });
    await waitFor(() => expect(result.current.data?.key).toBe(broker.key));
    expect(result.current.data?.status?.owner).toEqual(
      mqtt.broker.resourceID(broker.key),
    );
  });

  it("should rename the broker and keep its other fields", async () => {
    const name = uniqueName("Plant");
    const broker = await createTypedBroker(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => MQTT.Broker.useRename(), { wrapper });
    await act(async () => {
      await result.current.updateAsync({ key: broker.key, name });
    });
    const got = await client.mqtt.brokers.retrieve({ key: broker.key });
    expect(got.name).toBe(name);
    expect(got.address).toEqual(broker.address);
    expect(got.transport).toEqual(broker.transport);
  });

  it("should delete the broker", async () => {
    const broker = await createTypedBroker(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => MQTT.Broker.useDelete(), { wrapper });
    await act(async () => {
      await result.current.updateAsync(broker.key);
    });
    await expect(client.mqtt.brokers.retrieve({ key: broker.key })).rejects.toThrow(
      NotFoundError,
    );
  });

  it("should edit a broker that a create stored before its response was lost", async () => {
    const name = uniqueName("Recovered");
    const broker = await createTypedBroker(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () =>
        MQTT.Broker.useForm({
          query: null,
          initialValues: { ...broker, auth: { type: "none" }, name },
        }),
      { wrapper },
    );
    await act(async () => {
      expect(await result.current.saveAsync()).toBe(true);
    });
    const got = await client.mqtt.brokers.retrieve({ key: broker.key });
    expect(got.name).toBe(name);
    expect(got.address).toEqual(broker.address);
  });

  it("should create a broker under a key that an earlier failed create set", async () => {
    const key = uuid.create();
    const name = uniqueName("mqtt_broker");
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () =>
        MQTT.Broker.useForm({
          query: null,
          initialValues: {
            ...MQTT.Broker.ZERO_FORM_VALUES,
            key,
            rack: rack.key,
            name,
            address: { host: "mqtt.example.com" },
          },
        }),
      { wrapper },
    );
    await act(async () => {
      expect(await result.current.saveAsync()).toBe(true);
    });
    const got = await client.mqtt.brokers.retrieve({ key });
    expect(got.name).toBe(name);
  });
});
