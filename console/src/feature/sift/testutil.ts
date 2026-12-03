// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { device, rack, secret, sift, Synnax } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

import { Device } from "@/feature/sift/device";
import { createTestDevice } from "@/platform/device/testutil";

export interface CreateSiftDeviceOptions {
  rack?: rack.Key;
  properties?: Partial<Device.Properties>;
}

/** Creates a stored secret that holds a Sift API key on the live Core. */
export const createAPIKey = async (client: Synnax): Promise<secret.Secret> =>
  await client.secrets.create({
    name: uniqueName("sift_api_key"),
    source: "stored",
    value: "key",
  });

/** Creates a Sift device on the live Core, with a new API key unless one is given. */
export const createSiftDevice = async (
  client: Synnax,
  { rack, properties }: CreateSiftDeviceOptions = {},
): Promise<device.Device> =>
  await createTestDevice(
    client,
    {
      name: uniqueName("sift"),
      make: Device.MAKE,
      model: "sift",
      rack,
      properties: {
        uri: "localhost:50051",
        apiKey: properties?.apiKey ?? (await createAPIKey(client)).key,
        ...properties,
      },
    },
    Device.SCHEMAS,
  );

/** Creates a rack that runs the Sift integration on the live Core. */
export const createRack = async (client: Synnax): Promise<rack.Rack> =>
  await client.racks.create({ name: uniqueName("sift_rack"), integrations: ["sift"] });

/** Creates a Sift environment on the live Core, with a new API key. */
export const createEnvironment = async (
  client: Synnax,
  rack: rack.Key,
): Promise<sift.environment.Environment> =>
  await client.sift.environments.create({
    rack,
    name: uniqueName("sift_env"),
    address: { host: "api.siftstack.com" },
    apiKey: (await createAPIKey(client)).key,
  });
