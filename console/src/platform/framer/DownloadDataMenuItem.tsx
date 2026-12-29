// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  type DownloadModalParams,
  useDownloadModal,
} from "@/platform/framer/useDownloadModal";

/** What the download starts from. The user sets the times in its dialog. */
const SPAN = TimeSpan.HOUR;

export interface DownloadDataMenuItemProps extends Omit<
  DownloadModalParams,
  "timeRanges"
> {}

/** Opens the download dialog on the last hour. */
export const DownloadDataMenuItem = (
  props: DownloadDataMenuItemProps,
): ReactElement => {
  const open = useDownloadModal();
  const handleClick = (): void => {
    const now = TimeStamp.now();
    open({ ...props, timeRanges: [new TimeRange(now.sub(SPAN), now)] });
  };
  return (
    <Menu.Item itemKey="download" onClick={handleClick}>
      <Icon.DownloadData />
      Download data
    </Menu.Item>
  );
};
