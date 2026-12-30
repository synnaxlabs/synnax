// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

export { useAlign } from "@/table/align";
export { Borders } from "@/table/borders";
export * from "@/table/cells";
export { type ConfirmLosses, type Loss, useChangeVariant } from "@/table/change";
export * from "@/table/clipboard";
export * from "@/table/commands";
export { useFit } from "@/table/fit";
export {
  type CellFormat,
  type RowFormat,
  setCellAlign,
  setCellFillColor,
  setFillColor,
  setGridlines,
} from "@/table/format";
export { useFreeze } from "@/table/freeze";
export * from "@/table/Icons";
export * from "@/table/layout";
export { Menu } from "@/table/menu";
export { Merge } from "@/table/merge";
export { useMergeCells, type UseMergeCellsReturn } from "@/table/mergeCells";
export type { ChooseList, NameList } from "@/table/paste/useText";
export * from "@/table/queries";
export { Scope } from "@/table/scope";
export type { Sized } from "@/table/sizing";
export type { FreeSpace } from "@/table/surface";
export * from "@/table/Suspended";
export * from "@/table/Table";
