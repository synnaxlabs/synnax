// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Control, Problem, Table } from "@synnaxlabs/pluto";
import type { PropsWithChildren, ReactElement } from "react";

import { useView } from "@/feature/table/view";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

/** The authority that a table takes control with, the lowest that holds a channel. */
const AUTHORITY = 1;

export interface ControllerProps extends PropsWithChildren {}

export const Controller = ({ children }: ControllerProps): ReactElement => {
  const key = Table.useKey();
  const name = Table.useName();
  const { editing } = useView();
  const visible = Session.Panel.useSelectIsTabVisible();
  const dispatch = Session.useDispatch();
  const handleStatusChange = (status: Control.Status) =>
    dispatch(Session.Table.setControlStatus({ key, status }));
  return (
    <Vis.Controller
      name={name}
      source={table.resourceID(key)}
      authority={AUTHORITY}
      editable={editing}
      onStatusChange={handleStatusChange}
    >
      <Control.Parts.Provider>
        <Problem.Provider visible={visible} editable={editing}>
          {children}
        </Problem.Provider>
      </Control.Parts.Provider>
    </Vis.Controller>
  );
};
Controller.displayName = "Table.Controller";
