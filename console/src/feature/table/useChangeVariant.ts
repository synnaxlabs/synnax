// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Table } from "@synnaxlabs/pluto";

import { useConfirmChange } from "@/feature/table/useConfirmLosses";

/**
 * @returns a function that changes cells to a type. It asks first when a cell loses
 * content, asks again if what the cells lose changes while it asks, and resolves false
 * when the user keeps the old type.
 */
export const useChangeVariant = () =>
  Table.useChangeVariant({ confirm: useConfirmChange() });
