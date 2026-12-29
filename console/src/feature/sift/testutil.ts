// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack, type secret, sift, type Synnax, type task } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

import { createRunningRack } from "@/platform/device/testutil";

/** Creates a stored secret that holds a Sift API key on the live Core. */
export const createAPIKey = async (client: Synnax): Promise<secret.Secret> =>
  await client.secrets.create({
    name: uniqueName("sift_api_key"),
    source: "stored",
    value: "key",
  });

/** Creates a rack that runs the Sift integration on the live Core. */
export const createRack = async (client: Synnax): Promise<rack.Rack> =>
  await client.racks.create({
    name: uniqueName("sift_rack"),
    integrations: [rack.integrationZ.enum.sift],
  });

export interface ScanTask {
  rack: rack.Rack;
  scan: task.Task;
}

/** Creates a running rack with a Sift scan task that a spec answers itself. */
export const createScanTask = async (client: Synnax): Promise<ScanTask> => {
  const rack = await createRunningRack(client, "sift");
  const scan = await rack.createTask({
    name: uniqueName("sift_scan"),
    type: sift.SCAN_TYPE,
    config: {},
  });
  return { rack, scan };
};

/** Creates a Sift environment on the live Core, with a new API key. */
export const createEnvironment = async (
  client: Synnax,
  rack: rack.Key,
  overrides: Partial<sift.environment.New> = {},
): Promise<sift.environment.Environment> =>
  await client.sift.environments.create({
    rack,
    name: uniqueName("sift_env"),
    address: { host: "api.siftstack.com" },
    apiKey: (await createAPIKey(client)).key,
    ...overrides,
  });

export interface CreateSiftEnvironmentOptions {
  /** The rack of the environment. A new rack that runs Sift when absent. */
  rack?: rack.Key;
}

/**
 * Creates a Sift environment at a local address on the live Core, with a new API key.
 */
export const createSiftEnvironment = async (
  client: Synnax,
  { rack }: CreateSiftEnvironmentOptions = {},
): Promise<sift.environment.Environment> =>
  await client.sift.environments.create({
    rack: rack ?? (await createRack(client)).key,
    name: uniqueName("sift"),
    address: { host: "localhost", port: 50051 },
    transport: { type: "plaintext" },
    apiKey: (await createAPIKey(client)).key,
  });
