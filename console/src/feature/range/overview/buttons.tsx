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

interface ActionButtonProps {
  onClick: () => void;
}

export const SaveButton = ({ onClick }: ActionButtonProps): ReactElement => (
  <Button.Button
    variant="text"
    size="small"
    textColor={9}
    tooltip="Save"
    onClick={onClick}
  >
    <Icon.Check />
  </Button.Button>
);

export const RemoveButton = ({ onClick }: ActionButtonProps): ReactElement => (
  <Button.Button
    variant="text"
    size="small"
    textColor={9}
    tooltip="Remove"
    onClick={onClick}
  >
    <Icon.Close />
  </Button.Button>
);
