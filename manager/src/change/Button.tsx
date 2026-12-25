// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button as Base } from "@synnaxlabs/lyra/button";
import type { ReactElement } from "react";

import { Lock } from "@/change/Lock";
import { Core } from "@/core";
import { Native } from "@/native";

export interface ButtonProps extends Omit<Base.ButtonProps, "onClick"> {
  change: Core.Change;
  /** Called with the click, after the request. */
  onAsk?: () => void;
}

/** Asks the system for the change. It waits while the system works on another one. */
export const Button = ({
  change,
  onAsk,
  status,
  disabled = false,
  children,
  ...rest
}: ButtonProps): ReactElement => {
  const bridge = Native.useBridge();
  const core = Native.useCore();
  const waiting = Core.isWaiting(core);
  const mine = waiting && core.request?.change.type === change.type;
  return (
    <Base.Button
      status={mine ? "loading" : status}
      disabled={waiting || disabled}
      onClick={() => {
        bridge.change(change);
        onAsk?.();
      }}
      {...rest}
    >
      {children}
      {Core.needsAdministrator(change, core) && <Lock />}
    </Base.Button>
  );
};
