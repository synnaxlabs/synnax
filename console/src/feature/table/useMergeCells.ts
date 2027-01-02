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

import { useConfirmMerge } from "@/feature/table/useConfirmLosses";

export interface UseMergeCellsReturn extends Omit<Table.UseMergeCellsReturn, "merge"> {
  merge: () => void;
}

/**
 * @returns what can merge and unmerge cells. A merge asks first when more than one cell
 * has content.
 */
export const useMergeCells = (cellKeys: string[]): UseMergeCellsReturn => {
  const { merge, ...rest } = Table.useMergeCells({
    cellKeys,
    confirm: useConfirmMerge(),
  });
  const handleError = Status.useErrorHandler();
  return { ...rest, merge: () => handleError(merge, "Failed to merge cells") };
};
