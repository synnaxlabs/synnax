// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement } from "react";

import { Control as SchematicControl } from "@/schematic/control";
import { useContext } from "@/schematic/menu/context";
import { Control } from "@/telem/control";

interface PartItemsProps {
  part: string;
}

const PartItems = ({ part }: PartItemsProps): ReactElement | null => {
  const { holder } = SchematicControl.useSnapshot(part);
  const commands = SchematicControl.useRead((s) => s.has(part));
  const { disabled, takeParts, returnParts } = SchematicControl.useActions();
  if (commands !== true || disabled) return null;
  const mine = holder?.mine === true;
  const absolute = holder?.absolute === true;
  return (
    <>
      {!mine && !SchematicControl.isLocked(holder) && (
        <Menu.Item itemKey="takeControl" onClick={() => takeParts([part])}>
          <Icon.Control />
          Take control
        </Menu.Item>
      )}
      {!absolute && (
        <Menu.Item
          itemKey="takeAbsoluteControl"
          onClick={() => takeParts([part], true)}
        >
          <Icon.Lock />
          Take absolute control
        </Menu.Item>
      )}
      {mine && (
        <Menu.Item itemKey="returnControl" onClick={() => returnParts([part])}>
          <Icon.Control />
          Return control
        </Menu.Item>
      )}
    </>
  );
};

/**
 * Take control, Take absolute control, and Return control, for a symbol that sends
 * commands. Anywhere else, the one item that acts on the whole schematic.
 */
export const ControlItems = (): ReactElement | null => {
  const { editable, target, keys } = useContext();
  if (editable || target !== "symbol") return <Control.Menu.ToggleItem />;
  return <PartItems part={keys[0]} />;
};
