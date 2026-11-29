// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { device, labjack, rack } from "@synnaxlabs/client";

import { use, useSuspended } from "@/feature/labjack/device/queries";
import {
  type Device,
  type Model,
  T4_MODEL,
  T7_MODEL,
  T8_MODEL,
} from "@/feature/labjack/device/types";
import { FLAGS } from "@/flags";

/** The fields of a LabJack device that task forms read, from either device table. */
export interface View {
  key: device.Key;
  rack: rack.Key;
  name: string;
  model: Model;
  identifier: string;
  configured: boolean;
}

/** The view of a device from the generic device table. */
export const toView = ({
  key,
  rack,
  name,
  model,
  configured,
  properties: { identifier },
}: Device): View => ({ key, rack, name, model, identifier, configured });

const MODELS: Record<labjack.device.Model, Model> = {
  t4: T4_MODEL,
  t7: T7_MODEL,
  t8: T8_MODEL,
};

/** The view of a device from the typed device table. A typed device is configured
 * once it has an identifier. */
export const fromTyped = ({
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

const useGenericView = (query: { key: device.Key }): View => toView(use(query));

const useTypedView = (query: { key: device.Key }): View =>
  fromTyped(useSuspended(query));

/**
 * The view of the device with the key. Suspends until the device resolves. Reads the
 * typed device table when `typedLabJackDevices` is on.
 */
export const useView = FLAGS.typedLabJackDevices ? useTypedView : useGenericView;
