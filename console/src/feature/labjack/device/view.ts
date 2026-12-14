// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { labjack, rack } from "@synnaxlabs/client";

import { useSuspended } from "@/feature/labjack/device/queries";
import {
  type Model,
  T4_MODEL,
  T7_MODEL,
  T8_MODEL,
} from "@/feature/labjack/device/types";

/** The fields of a LabJack device that task forms read. */
export interface View {
  key: labjack.device.Key;
  rack: rack.Key;
  name: string;
  model: Model;
  identifier: string;
  configured: boolean;
}

const MODELS: Record<labjack.device.Model, Model> = {
  t4: T4_MODEL,
  t7: T7_MODEL,
  t8: T8_MODEL,
};

// A device is configured once it has an identifier.
const toView = ({
  key,
  rack,
  name,
  model,
  identifier,
}: labjack.device.Device): View => ({
  key,
  rack,
  name,
  model: MODELS[model],
  identifier,
  configured: identifier !== "",
});

/** The view of the device with the key. Suspends until the device resolves. */
export const useView = (query: { key: labjack.device.Key }): View =>
  toView(useSuspended(query));
