// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { COMMANDS } from "@/app/command/commands";
import { Command } from "@/feature/command";
import type { Palette } from "@/platform/palette";

export const List = (props: Palette.ListProps<Command.Command>): ReactElement => (
  <Command.List commands={COMMANDS} {...props} />
);

/**
 * Provides the window's commands, so their keys and menu items work. Mount one per
 * window.
 */
export const Handlers = ({
  menu,
}: Pick<Command.HandlersProps, "menu">): ReactElement => (
  <Command.Handlers commands={COMMANDS} menu={menu} />
);
