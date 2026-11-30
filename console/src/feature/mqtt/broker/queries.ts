// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mqtt } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";

const RESOURCE_NAME = "MQTT broker";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = mqtt.broker.RetrieveSingleParams;

/** The MQTT broker with the key, with its status. */
export const { useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  mqtt.broker.Broker
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.mqtt.brokers.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.mqtt.brokers.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.mqtt.brokers.watch(query).getCached(),
});

export interface RenameParams extends Pick<mqtt.broker.Broker, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.mqtt.brokers.dispatch(
      key,
      mqtt.broker.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

export type DeleteParams = mqtt.broker.Key | mqtt.broker.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.mqtt.brokers.delete(data);
    return data;
  },
});
