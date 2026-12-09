// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { PropsWithChildren, ReactElement } from "react";

import type { Action } from "@/ui/useAction";

export interface SubmitProps extends PropsWithChildren {
  action: Action;
}

/** Submit is a form's primary button. It runs `action` on click or on Mod+Enter. */
export const Submit = ({ action, children }: SubmitProps): ReactElement => (
  <Button.Button
    variant="filled"
    onClick={action.run}
    status={action.loading ? "loading" : undefined}
    command={Shortcut.SUBMIT_COMMAND}
    shortcut
  >
    {children}
  </Button.Button>
);
