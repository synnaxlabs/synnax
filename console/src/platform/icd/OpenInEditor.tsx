// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import { Panel } from "@/platform/panel";
import { Session } from "@/session";

export interface OpenInEditorProps {
  icdKey: icd.Key;
  /** The message the editor selects. */
  message: icd.MessageKey;
  /** A field of the message for the editor to focus. */
  field?: icd.FieldKey;
  /** Shows only the icon, for a row with little room. */
  iconOnly?: boolean;
  className?: string;
}

/** Opens the ICD editor at a message, and at a field of it when given one. */
export const OpenInEditor = ({
  icdKey,
  message,
  field,
  iconOnly = false,
  className,
}: OpenInEditorProps): ReactElement => {
  const openResource = Panel.useOpenResource();
  const dispatch = Session.useDispatch();
  const handleClick = () => {
    dispatch(
      Session.ICD.setSelected({ key: icdKey, selected: [message], focused: field }),
    );
    openResource({ id: icd.resourceID(icdKey) });
  };
  return (
    <Button.Button
      variant="text"
      size="small"
      className={className}
      tooltip="Open in the ICD editor"
      aria-label={iconOnly ? "Open in editor" : undefined}
      onClick={handleClick}
    >
      <Icon.Library />
      {!iconOnly && "Open in editor"}
    </Button.Button>
  );
};
