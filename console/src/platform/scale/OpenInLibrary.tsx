// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import { Panel } from "@/platform/panel";
import { Session } from "@/session";

export interface OpenInLibraryProps {
  scale: scale.Key;
}

/** Opens the Library at a scale, with its calibration sheet and its uses. */
export const OpenInLibrary = ({ scale: item }: OpenInLibraryProps): ReactElement => {
  const openTab = Panel.useOpenTab();
  const dispatch = Session.useDispatch();
  const handleClick = (): void => {
    dispatch(Session.Nav.selectSection({ page: "library", section: "scales", item }));
    openTab(
      { variant: "view", type: "library" },
      { singleton: true, draft: { name: "Library" } },
    );
  };
  return (
    <Button.Button
      variant="text"
      tooltip="Open in the Library"
      aria-label="Open in the Library"
      onClick={handleClick}
    >
      <Icon.Library />
    </Button.Button>
  );
};
