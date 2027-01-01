// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/command/ChoiceMenu.css";

import { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement } from "react";

import { CSS } from "@/css";

export interface Choice {
  key: string;
  name: string;
  onSelect: () => void;
}

export interface ChoiceMenuProps {
  "aria-label": string;
  choices: Choice[];
}

/** ChoiceMenu is the content of a dialog that asks which of several values to send. */
export const ChoiceMenu = ({ choices, ...rest }: ChoiceMenuProps): ReactElement => (
  <Menu.Dialog {...rest} className={CSS.B("command-choice-menu")}>
    <Menu.Menu onChange={Object.fromEntries(choices.map((c) => [c.key, c.onSelect]))}>
      {choices.map(({ key, name }) => (
        <Menu.Item key={key} itemKey={key}>
          {name}
        </Menu.Item>
      ))}
    </Menu.Menu>
  </Menu.Dialog>
);
