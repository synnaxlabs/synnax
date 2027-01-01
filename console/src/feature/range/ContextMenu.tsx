// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Ranger } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Sift } from "@/feature/sift";
import { Range } from "@/platform/range";

export interface ContextMenuProps extends Omit<
  Range.ContextMenuProps,
  "extraMenuItems"
> {}

/** The range menu on every surface of the Ranges feature, with the upload to Sift. */
export const ContextMenu = (props: ContextMenuProps): ReactElement => {
  const { keys } = props;
  const single = Ranger.useResult(keys.length === 1 ? { key: keys[0] } : null).data;
  return (
    <Range.ContextMenu
      {...props}
      extraMenuItems={
        single != null && (
          <Sift.Range.UploadMenuItem rangeKey={single.key} rangeName={single.name} />
        )
      }
    />
  );
};
