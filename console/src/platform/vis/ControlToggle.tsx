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
import { Control } from "@synnaxlabs/pluto";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Framer } from "@/platform/framer";

/**
 * Takes and returns control of everything in a view that sends commands. Nothing when
 * no part of the view sends a command and the view holds no control.
 */
export const ControlToggle = (): ReactElement | null => {
  const { status, acquire, release } = Control.useContext();
  const needed = Control.useNeeded();
  const canCommand = Framer.useCanCommand();
  if (!needed || !canCommand) return null;
  const isAcquired = status === "acquired";
  return (
    <Button.Toggle
      value={isAcquired}
      onChange={(v: boolean) => (v ? acquire() : release())}
      tooltipLocation={location.BOTTOM_LEFT}
      size="small"
      tooltip={`${isAcquired ? "Release" : "Acquire"} control`}
    >
      <Icon.Circle />
    </Button.Toggle>
  );
};
