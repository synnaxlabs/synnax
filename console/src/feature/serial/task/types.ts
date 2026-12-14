// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack, serial } from "@synnaxlabs/client";

import { Bus } from "@/platform/bus";

export const PREFIX = rack.integrationZ.enum.serial;

export const READ_TYPE = `${PREFIX}_read`;

export const READ_SCHEMAS = Bus.createSchemas(READ_TYPE, serial.readConfigZ);

export const WRITE_TYPE = `${PREFIX}_write`;

export const WRITE_SCHEMAS = Bus.createSchemas(WRITE_TYPE, serial.writeConfigZ);
