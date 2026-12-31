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

import { Page } from "@/platform/page";

/** The key of the section of the Library that shows scales. */
export const LIBRARY_SECTION = "scales";

export interface OpenInLibraryProps {
  scale: scale.Key;
}

/** Opens the Library at a scale, with its calibration sheet and its uses. */
export const OpenInLibrary = ({ scale: item }: OpenInLibraryProps): ReactElement => {
  const handleClick = Page.useOpen("library", LIBRARY_SECTION, item);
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
