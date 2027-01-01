// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Access, Table } from "@synnaxlabs/pluto";

import { Session } from "@/session";

/** Says why edit mode is not available while the table holds control. */
export const CONTROLLED_TOOLTIP = "Release control to edit";

/** How this window shows the table, with the actions that change it. */
export interface View {
  /** Whether the user may change the table at all. */
  canEdit: boolean;
  /** Whether the table is in edit mode. */
  editing: boolean;
  /** Whether the table holds control, which locks edit mode. */
  isAcquired: boolean;
  centered: boolean;
  indicatorsVisible: boolean;
  toggleEditing: () => void;
  toggleCentered: () => void;
  toggleIndicators: () => void;
}

/** @returns how this window shows the table in scope. */
export const useView = (): View => {
  const key = Table.useKey();
  const dispatch = Session.useDispatch();
  const canEdit = Access.useUpdateGranted(table.resourceID(key));
  const editable = Session.Table.useSelectEditable();
  const isAcquired = Session.Table.useSelectControlIsAcquired();
  const indicatorsVisible = Session.Table.useSelectIndicatorsVisible();
  const centered = Session.Table.useSelectPosition() === "center";
  return {
    canEdit,
    editing: canEdit && editable,
    isAcquired,
    centered,
    indicatorsVisible,
    toggleEditing: () => dispatch(Session.Table.setEditable({ key })),
    toggleCentered: () =>
      dispatch(
        Session.Table.setPosition({ key, position: centered ? "top_left" : "center" }),
      ),
    toggleIndicators: () =>
      dispatch(
        Session.Table.setIndicatorsVisible({
          key,
          indicatorsVisible: !indicatorsVisible,
        }),
      ),
  };
};
