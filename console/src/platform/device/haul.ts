// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Tree } from "@/platform/tree";

/**
 * Hauls a device tree item as an item of its resource type, which a device select of
 * that type takes.
 */
export const haulItems: Tree.HaulItems = ({ id: { type, key } }) => [{ type, key }];
