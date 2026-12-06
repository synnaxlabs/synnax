// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import { Command } from "@/platform/command";

// Bare keys, not Mod chords: a browser keeps Mod with = and - for its own zoom. A
// focused text field keeps bare keys, so these stay out of the name and handle fields.
/** The commands that zoom the drawing. The preview provides them while it has one. */
export const ZOOM_COMMANDS = {
  in: Command.create({
    key: "symbol_editor_zoom_in",
    name: "Zoom in on the drawing",
    icon: <Icon.Add />,
    keys: ["="],
  }),
  out: Command.create({
    key: "symbol_editor_zoom_out",
    name: "Zoom out of the drawing",
    icon: <Icon.Subtract />,
    keys: ["-"],
  }),
  fit: Command.create({
    key: "symbol_editor_zoom_fit",
    name: "Fit the drawing",
    icon: <Icon.Expand />,
    keys: ["0"],
  }),
};

export const COMMANDS = Object.values(ZOOM_COMMANDS);
