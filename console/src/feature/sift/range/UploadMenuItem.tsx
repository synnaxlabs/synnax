// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger, TimeRange } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";

import { Environment } from "@/feature/sift/environment";
import { useUploadModal } from "@/feature/sift/range/useUploadModal";

export interface UploadMenuItemProps {
  rangeKey: ranger.Key;
  rangeName: string;
}

/**
 * Opens a modal that uploads the data of a range to Sift. It renders nothing while the
 * Core has no Sift environment.
 */
export const UploadMenuItem = ({ rangeKey, rangeName }: UploadMenuItemProps) => {
  const open = useUploadModal();
  const connected = Environment.useConnected();
  if (!connected) return null;
  return (
    <Menu.Item
      itemKey="siftUpload"
      onClick={() => open({ name: rangeName, source: rangeKey })}
    >
      <Icon.Logo.Sift />
      Upload to Sift
    </Menu.Item>
  );
};

export interface UploadRegionMenuItemProps {
  /** The name the modal and its statuses show, such as the name of a plot. */
  name: string;
  /** Resolves the time span to upload, such as a plot selection. */
  getTimeRange: () => Promise<TimeRange>;
}

/**
 * Opens a modal that uploads a plain time span to Sift. It renders nothing while the
 * Core has no Sift environment.
 */
export const UploadRegionMenuItem = ({
  name,
  getTimeRange,
}: UploadRegionMenuItemProps) => {
  const open = useUploadModal();
  const handleError = Status.useErrorHandler();
  const connected = Environment.useConnected();
  const handleClick = () =>
    handleError(async () => {
      const tr = await getTimeRange();
      open({ name, source: tr.numeric });
    }, "Failed to upload region to Sift");
  if (!connected) return null;
  return (
    <Menu.Item itemKey="siftUpload" onClick={handleClick}>
      <Icon.Logo.Sift />
      Upload region to Sift
    </Menu.Item>
  );
};
