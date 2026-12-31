// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { Empty } from "@/platform/empty";

export interface NotEditableProps {
  /** The name of the visualization. */
  name: string;
  /** Whether the user may edit it, which offers the action. */
  canEdit: boolean;
  /** Whether this tab holds control, which editing releases. */
  controlled: boolean;
  onEdit: () => void;
}

/** What the toolbar of a visualization shows while the tab is not in edit mode. */
export const NotEditable = ({
  name,
  canEdit,
  controlled,
  onEdit,
}: NotEditableProps): ReactElement => {
  const action = controlled ? "Release control and enable editing" : "Enable editing";
  return (
    <Empty.Action
      message={`${name} is not editable`}
      action={canEdit ? action : undefined}
      onClick={onEdit}
    />
  );
};
