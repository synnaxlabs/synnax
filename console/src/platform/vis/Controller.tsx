// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Control, User } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Framer } from "@/platform/framer";

export interface ControllerProps extends Pick<
  Control.ControllerProps,
  "source" | "authority" | "onStatusChange" | "children"
> {
  /** The name of the visualization, which its writer shows beside the user's name. */
  name: string;
  /** Whether the tab is in edit mode, where it never takes control. */
  editable: boolean;
}

/** Takes control for a visualization, as the current user. */
export const Controller = ({
  name,
  editable,
  ...rest
}: ControllerProps): ReactElement => {
  const canCommand = Framer.useCanCommand();
  const { data: userName } = User.useResultName({});
  return (
    <Control.Controller
      name={userName != null ? `${name} (${userName})` : name}
      disabled={editable || !canCommand}
      {...rest}
    />
  );
};
Controller.displayName = "Vis.Controller";
