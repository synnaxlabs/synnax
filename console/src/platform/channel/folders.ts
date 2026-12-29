// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { group } from "@synnaxlabs/client";

/** Selects the folders of channels. */
export const FOLDERS = { scope: { eq: "channel" } } as const;

/** Lists folders by name. */
export const BY_NAME: group.Order = { field: "name", descending: false };
