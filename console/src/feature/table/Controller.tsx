// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Access, Control, Table, User } from "@synnaxlabs/pluto";
import type { PropsWithChildren, ReactElement } from "react";

import { Framer } from "@/platform/framer";
import { Session } from "@/session";

/** The authority that a table takes control with, the lowest that holds a channel. */
const AUTHORITY = 1;

export interface ControllerProps extends PropsWithChildren {}

export const Controller = ({ children }: ControllerProps): ReactElement => {
  const key = Table.useKey();
  const name = Table.useName();
  const editable = Session.Table.useSelectEditable();
  const hasUpdatePermission = Access.useUpdateGranted(table.resourceID(key));
  const canCommand = Framer.useCanCommand();
  const dispatch = Session.useDispatch();
  const { data: userName } = User.useResultName({});
  // Taking control of the whole table leaves edit mode, where no control acts.
  const handleStatusChange = (status: Control.Status) => {
    if (status === "acquired")
      dispatch(Session.Table.setEditable({ key, editable: false }));
  };
  return (
    <Control.Controller
      name={userName != null ? `${name} (${userName})` : name}
      source={table.resourceID(key)}
      authority={AUTHORITY}
      onStatusChange={handleStatusChange}
      disabled={(hasUpdatePermission && editable) || !canCommand}
    >
      <Control.Parts.Provider>{children}</Control.Parts.Provider>
    </Control.Controller>
  );
};
Controller.displayName = "Table.Controller";
