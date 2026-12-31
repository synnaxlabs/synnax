// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Haul } from "@synnaxlabs/lyra/haul";

import { type Variant, variantZ } from "@/table/cells/registry";

const HAUL_TYPE = "table-cell-variant";

/** @returns the item that a drag of a cell variant carries. */
export const createHaulItem = (variant: Variant): Haul.Item => ({
  type: HAUL_TYPE,
  key: variant,
});

/** Accepts a drag that carries a cell variant. */
export const canDropVariant: Haul.CanDrop = Haul.canDropOfType(HAUL_TYPE);

/** @returns the cell variant that a drag carries, or undefined when it carries none. */
export const haulVariant = (items: Haul.Item[]): Variant | undefined =>
  variantZ.safeParse(items.find(({ type }) => type === HAUL_TYPE)?.key).data;
