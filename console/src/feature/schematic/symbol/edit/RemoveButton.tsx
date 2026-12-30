// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

export interface RemoveButtonProps {
  /** Names the button for a screen reader. */
  label: string;
  /** Defaults to the label. */
  tooltip?: string;
  onClick: () => void;
}

/** The button that removes an item of a list, which shows under the pointer. */
export const RemoveButton = ({
  label,
  tooltip = label,
  onClick,
}: RemoveButtonProps): ReactElement => (
  <Button.Button
    onClick={(e) => {
      // A click on the item selects it.
      e.stopPropagation();
      onClick();
    }}
    size="small"
    variant="text"
    tooltip={tooltip}
    aria-label={label}
    reveal
  >
    <Icon.Close />
  </Button.Button>
);
