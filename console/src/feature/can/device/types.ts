// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can, type device } from "@synnaxlabs/client";
import * as z from "zod";

export const MAKE = "can";

/** The name a rack lists in its integrations when its Driver runs this one. */
export const INTEGRATION_KEY = "can";
const makeZ = z.literal(MAKE);
const modelZ = z.literal(MAKE);

export const ZERO_PROPERTIES: can.Properties = {
  ...can.propertiesZ.omit({ port: true }).parse({}),
  port: "",
};

export interface Device extends device.Device<
  typeof can.propertiesZ,
  typeof makeZ,
  typeof modelZ
> {}

export const SCHEMAS = {
  properties: can.propertiesZ,
  make: makeZ,
  model: modelZ,
} as const satisfies device.DeviceSchemas<
  typeof can.propertiesZ,
  typeof makeZ,
  typeof modelZ
>;
