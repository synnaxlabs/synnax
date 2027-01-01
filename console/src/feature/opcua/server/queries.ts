// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua } from "@synnaxlabs/client";

import { Device } from "@/platform/device";

const RESOURCE_NAME = "OPC UA server";

export type RetrieveQuery = opcua.server.RetrieveSingleParams;

/** The OPC UA servers, with their statuses. `use` suspends until one loads. */
export const { use, useRetrieve, useMultiple, useRename, useDelete } =
  Device.createQueries<
    opcua.server.Server,
    opcua.server.RetrieveRequest,
    opcua.server.Action
  >({
    name: RESOURCE_NAME,
    pluralName: "OPC UA servers",
    table: (client) => client.opcua.servers,
    set: opcua.server.set,
  });
