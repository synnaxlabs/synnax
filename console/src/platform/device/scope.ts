// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";

/**
 * The root of the device tree and the object of its access checks: the `device` group
 * scope, which holds the racks and the device groups.
 */
export const SCOPE_RESOURCE_ID: resource.ID = { type: "device", key: "" };
