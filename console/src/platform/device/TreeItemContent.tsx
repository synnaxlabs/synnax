// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/device/Row.css";

import { status } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { Location, Status } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Tree } from "@/platform/tree";

export interface TreeItemContentProps extends Omit<Tree.ContentProps, "icon"> {
  /** The logo of the device's integration. */
  logo: ReactElement;
  deviceStatus?: Status.IndicatorProps["status"];
  /** Whether nothing checks the device, so its status holds in an outage. */
  connectionless?: boolean;
  /** Where the device sits. Hidden when empty. */
  location: string;
  locationFormat?: Location.Format;
  /** Shows before the location while the device is open, such as {@link FreePorts}. */
  ports?: ReactElement;
  /** Whether a rename can edit the name in the row. */
  renameable?: boolean;
}

/** The row of a device in the resource tree: logo, name, location, and status. */
export const TreeItemContent = ({
  resource,
  className,
  logo,
  deviceStatus,
  connectionless,
  location,
  locationFormat,
  ports,
  renameable = false,
  ...rest
}: TreeItemContentProps): ReactElement => {
  const highlight = Tree.useHighlight();
  const { nodes } = PTree.useContext("Device.TreeItemContent");
  return (
    <PTree.Item className={CSS.cls(className, CSS.B("device-tree-item"))} {...rest}>
      <Flex.Box x grow align="center" className={CSS.B("name-location")}>
        <span className={CSS.B("device-icon")}>{logo}</span>
        <Text.MaybeEditable
          id={List.itemNameID(rest.itemKey)}
          className={CSS.B("name")}
          allowDoubleClick={false}
          value={resource.name}
          onChange={renameable}
          overflow="fade"
          status={status.keepVariants(deviceStatus?.variant, "disabled")}
          highlight={highlight}
        />
        <Tree.MatchGroup itemKey={resource.key} />
        {nodes[rest.index].expanded && ports}
        {location !== "" && (
          <Location.Location
            value={location}
            format={locationFormat}
            className={CSS.B("device-location")}
          />
        )}
      </Flex.Box>
      <Status.Indicator status={deviceStatus} connectionless={connectionless} />
    </PTree.Item>
  );
};
