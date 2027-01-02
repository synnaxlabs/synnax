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

import { Parts } from "@/telem/control/parts";

export interface PartItemsProps extends Pick<Menu.ItemProps, "size"> {
  /** part is the key of the part that the menu acts on. */
  part: string;
}

/**
 * Take control, Take absolute control, and Return control, for a part of a view that
 * sends commands. Nothing for any other part, or for one that the user may not command.
 */
export const PartItems = ({ part, size }: PartItemsProps): ReactElement | null => {
  const { holder } = Parts.useSnapshot(part);
  const commands = Parts.useRead((s) => s.has(part));
  const { disabled, isDenied, takeParts, returnParts } = Parts.useActions();
  if (commands !== true || disabled || isDenied([part])) return null;
  const mine = holder?.mine === true;
  const absolute = holder?.absolute === true;
  return (
    <>
      {!mine && !Parts.isLocked(holder) && (
        <Menu.Item size={size} itemKey="takeControl" onClick={() => takeParts([part])}>
          <Icon.Control />
          Take control
        </Menu.Item>
      )}
      {!absolute && (
        <Menu.Item
          size={size}
          itemKey="takeAbsoluteControl"
          onClick={() => takeParts([part], true)}
        >
          <Icon.Lock />
          Take absolute control
        </Menu.Item>
      )}
      {mine && (
        <Menu.Item
          size={size}
          itemKey="returnControl"
          onClick={() => returnParts([part])}
        >
          <Icon.Control />
          Return control
        </Menu.Item>
      )}
    </>
  );
};
