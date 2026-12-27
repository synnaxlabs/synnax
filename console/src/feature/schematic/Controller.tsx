// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { type Control, Schematic } from "@synnaxlabs/pluto";
import type { PropsWithChildren, ReactElement } from "react";

import { Vis } from "@/platform/vis";
import { Session } from "@/session";

export interface ControllerProps extends PropsWithChildren {}

export const Controller = ({ children }: ControllerProps): ReactElement => {
  const key = Schematic.useKey();
  const authority = Session.Schematic.useSelectAuthority();
  const { isCurrentlyEditable } = Session.Schematic.useSelectEditable();
  const name = Schematic.useName();
  const dispatch = Session.useDispatch();
  const { colors } = Session.Schematic.useSelectLegend();
  const handleStatusChange = (status: Control.Status) =>
    dispatch(Session.Schematic.setControlStatus({ key, status }));
  return (
    <Vis.Controller
      name={name}
      source={schematic.resourceID(key)}
      authority={authority}
      editable={isCurrentlyEditable}
      onStatusChange={handleStatusChange}
    >
      <Schematic.Control.Provider colors={colors}>
        {children}
      </Schematic.Control.Provider>
    </Vis.Controller>
  );
};
Controller.displayName = "Schematic.Controller";
