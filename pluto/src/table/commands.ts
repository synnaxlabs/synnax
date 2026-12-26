// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** Erases the selected cells of a table. */
export const ERASE_COMMAND = "table_erase_cells";

/** Edits the text of the selected cell in place. */
export const EDIT_TEXT_COMMAND = "table_edit_text";

/** Clears the selection of a table. */
export const CLEAR_SELECTION_COMMAND = "table_clear_selection";

/** Selects every cell of a table. */
export const SELECT_ALL_COMMAND = "table_select_all";

/** Adds every cell of the types in the selection to it. */
export const SELECT_VARIANT_COMMAND = "table_select_variant";

/** Makes the text of the selected cells bold, or regular when all of it is bold. */
export const BOLD_COMMAND = "table_bold";
