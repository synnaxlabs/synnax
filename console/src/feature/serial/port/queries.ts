// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { serial } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";

const RESOURCE_NAME = "Serial port";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = serial.port.RetrieveSingleParams;

/** The serial port with the key, with its status, from the typed port table. */
export const { useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  serial.port.Port
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.serial.ports.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.serial.ports.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.serial.ports.watch(query).getCached(),
});

export type DeleteParams = serial.port.Key | serial.port.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.serial.ports.delete(data);
    return data;
  },
});
