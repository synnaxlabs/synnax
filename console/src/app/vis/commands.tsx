// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Panel } from "@synnaxlabs/pluto";

import { useSelectorVisible } from "@/app/vis/useSelectorVisible";
import { Command } from "@/platform/command";
import { Selector } from "@/platform/selector";
import { Vis } from "@/platform/vis";

const CreateCommand = Command.create({
  key: Panel.CREATE_TAB_COMMAND,
  name: "Create component",
  icon: <Icon.Add />,
  useOnSelect: Selector.useOpenTab,
  useVisible: useSelectorVisible,
  keys: ["Mod+T"],
});

export const COMMANDS = [CreateCommand, ...Vis.DIAGRAM_COMMANDS];
