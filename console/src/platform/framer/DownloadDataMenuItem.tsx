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
import type { ReactElement } from "react";

import {
  type DownloadModalParams,
  useDownloadModal,
} from "@/platform/framer/useDownloadModal";

export interface DownloadDataMenuItemProps extends Omit<
  DownloadModalParams,
  "ranges" | "timeRanges"
> {}

export const DownloadDataMenuItem = (
  props: DownloadDataMenuItemProps,
): ReactElement => {
  const open = useDownloadModal();
  return (
    <Menu.Item itemKey="download" onClick={() => open(props)}>
      <Icon.DownloadData />
      Download data
    </Menu.Item>
  );
};
