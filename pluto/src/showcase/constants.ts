// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

export const PADDING_STYLE = { padding: "5rem" };

export const DISPLAY = [
  "text",
  "button",
  "input",
  "preview",
  "select",
  "menu",
  "note",
  "tag",
  "tabs",
  "schematic",
  "motion",
  "flex",
  "breadcrumb",
  "divider",
  "nav",
  "header",
];

/** Keys the showcase prints beside its buttons and menu items. No command runs them. */
export const SHORTCUT_BINDINGS: Record<string, string[]> = {
  auto: ["T"],
  cancel: ["Escape"],
  confirm: ["Enter"],
  delete: ["Mod+D"],
  new: ["Mod+N"],
  open: ["Mod+O"],
  quit: ["Mod+Q"],
  refresh: ["F5"],
  save: ["Mod+S"],
  save_as: ["Mod+Shift+S"],
};
