// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { udp } from "@synnaxlabs/client";

import { Device } from "@/platform/device";

const RESOURCE_NAME = "UDP socket";

export type RetrieveQuery = udp.socket.RetrieveSingleParams;

/** The UDP sockets, with their statuses. `use` suspends until one loads. */
export const { use, useRetrieve, useMultiple, useRename, useDelete } =
  Device.createQueries<
    udp.socket.Socket,
    udp.socket.RetrieveRequest,
    udp.socket.Action
  >({
    name: RESOURCE_NAME,
    pluralName: "UDP sockets",
    table: (client) => client.udp.sockets,
    set: udp.socket.set,
  });
