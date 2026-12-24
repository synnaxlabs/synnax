// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Control, Schematic, User } from "@synnaxlabs/pluto";
import type { PropsWithChildren, ReactElement } from "react";

import { Framer } from "@/platform/framer";
import { Session } from "@/session";

export interface ControllerProps extends PropsWithChildren {}

export const Controller = ({ children }: ControllerProps): ReactElement => {
  const key = Schematic.useKey();
  const authority = Session.Schematic.useSelectAuthority();
  const { isCurrentlyEditable } = Session.Schematic.useSelectEditable();
  const canCommand = Framer.useCanCommand();
  const name = Schematic.useName();
  const dispatch = Session.useDispatch();
  const { data: userName } = User.useResultName({});
  const { colors } = Session.Schematic.useSelectLegend();
  const controlName = userName != null ? `${name} (${userName})` : name;
  const handleStatusChange = (status: Control.Status) =>
    dispatch(Session.Schematic.setControlStatus({ key, status }));
  return (
    <Control.Controller
      onStatusChange={handleStatusChange}
      name={controlName}
      source={schematic.resourceID(key)}
      authority={authority}
      disabled={isCurrentlyEditable || !canCommand}
    >
      <Schematic.Control.Provider authority={authority} colors={colors}>
        {children}
      </Schematic.Control.Provider>
    </Control.Controller>
  );
};
Controller.displayName = "Schematic.Controller";
