// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { opcua } from "@synnaxlabs/client";

import type { ScanTarget } from "@/feature/opcua/device/scanCommand";
import { readNodeTimeout } from "@/feature/opcua/server/command";
import { use } from "@/feature/opcua/server/queries";

/** An OPC UA server that a task configures. */
export interface Target extends ScanTarget {
  configured: boolean;
}

const fromServer = ({ key, name, rack, connection }: opcua.server.Server): Target => ({
  key,
  name,
  rack,
  configured: true,
  readNodeTimeout: readNodeTimeout(connection),
});

/** The server with the key. Suspends until it resolves. */
export const useTarget = ({ key }: { key: string }): Target => fromServer(use({ key }));
