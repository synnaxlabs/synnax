// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import { LinePlot, Ranger } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Download } from "@/feature/lineplot/download";
import { Sift } from "@/feature/sift";
import { Range } from "@/platform/range";

export interface RangeMenuProps extends Pick<
  Range.ContextMenuProps,
  "primaryMenuItems" | "editName"
> {
  rangeKey: ranger.Key;
}

/** The range menu on a plot. It downloads a range with the channels of the plot. */
export const RangeMenu = ({
  rangeKey,
  primaryMenuItems,
  editName,
}: RangeMenuProps): ReactElement => {
  const range = Ranger.useResult({ key: rangeKey }).data;
  const lines = Download.useLines(LinePlot.useKey());
  const download = Download.use();
  return (
    <Range.ContextMenu
      keys={[rangeKey]}
      primaryMenuItems={primaryMenuItems}
      editName={editName}
      onDownload={(ranges) =>
        download({ ranges: ranges.map((r) => r.key), lines, name: ranges[0].name })
      }
      extraMenuItems={
        range != null && (
          <Sift.Range.UploadMenuItem rangeKey={rangeKey} rangeName={range.name} />
        )
      }
    />
  );
};
