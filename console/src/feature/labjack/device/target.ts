// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type labjack,
  NotFoundError,
  type rack,
  type Synnax,
} from "@synnaxlabs/client";

import { type Model, MODELS } from "@/feature/labjack/device/types";

/** A LabJack device that a task configures. */
export interface Target {
  key: labjack.device.Key;
  name: string;
  rack: rack.Key;
  model: Model;
  identifier: string;
  configured: boolean;
}

/**
 * Retrieves the device that a task configures.
 * @throws {NotFoundError} if the key is absent or the device does not exist.
 */
export const retrieveTarget = async (
  client: Synnax,
  key: labjack.device.Key | undefined,
): Promise<Target> => {
  if (key == null) throw new NotFoundError("The task has no LabJack device");
  const { name, rack, model, identifier } = await client.labjack.devices.retrieve({
    key,
  });
  return {
    key,
    name,
    rack,
    model: MODELS[model],
    identifier,
    configured: identifier !== "",
  };
};
