// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ni, Synnax } from "@synnaxlabs/client";
import { primitive } from "@synnaxlabs/x";

import { useTypedByKeys } from "@/feature/ni/device/queries";

/** The fields of an NI device that task forms read, from either device table. */
export interface View extends Pick<
  ni.device.Device,
  "rack" | "name" | "model" | "identifier" | "hardware"
> {
  key: ni.device.Key;
  /** The DAQmx alias of the device. */
  location: string;
}

/** The view of a device from the typed device table. */
export const fromTyped = ({
  key,
  rack,
  name,
  model,
  identifier,
  hardware,
  alias,
}: ni.device.Device): View => ({
  key,
  rack,
  name,
  model,
  location: alias,
  identifier,
  hardware,
});

/** The views of the devices the keys name, or undefined until they resolve. */
export const useViews = (keys: ni.device.Key[]): View[] | undefined =>
  useTypedByKeys(keys)?.map(fromTyped);

/** Retrieves the views of the devices the keys name. */
export const retrieveViews = async (
  client: Synnax,
  keys: ni.device.Key[],
): Promise<View[]> => (await client.ni.devices.retrieve(keys)).map(fromTyped);

const NO_KEYS: ni.device.Key[] = [];

/** The view of the device with the key, or undefined for an empty key. */
export const useView = (key: ni.device.Key): View | undefined =>
  useViews(primitive.isNonZero(key) ? [key] : NO_KEYS)?.[0];
