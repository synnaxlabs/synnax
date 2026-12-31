// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Status } from "@synnaxlabs/lyra/status";
import { Table } from "@synnaxlabs/pluto";

import { useConfirmChange } from "@/feature/table/useConfirmLosses";

export type ChangeVariant = (
  cells: string[],
  variant: Table.Cell.Variant,
  /** Runs once the cells have the type. It does not when the user keeps the old one. */
  onChanged?: () => void,
) => void;

/**
 * @returns a function that changes cells to a type. It asks first when a cell loses
 * content, and asks again if what the cells lose changes while it asks.
 */
export const useChangeVariant = (): ChangeVariant => {
  const change = Table.useChangeVariant({ confirm: useConfirmChange() });
  const handleError = Status.useErrorHandler();
  return (cells, variant, onChanged) =>
    handleError(async () => {
      if (await change(cells, variant)) onChanged?.();
    }, "Failed to change cell type");
};
