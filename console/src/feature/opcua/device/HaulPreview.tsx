// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import type { ScannedNode } from "@/feature/opcua/device/scan";
import { Device } from "@/platform/device";

const ICONS: Record<string, ReactElement> = {
  VariableType: <Icon.Type />,
  Variable: <Icon.Variable />,
  ObjectType: <Icon.Type />,
  Object: <Icon.Group />,
};

/** Returns the icon of an OPC UA node, which follows its node class. */
export const resolveIcon = (node: ScannedNode): ReactElement | undefined =>
  node.isArray ? <Device.ArrayVariableIcon /> : ICONS[node.nodeClass];

export interface HaulPreviewProps {
  node: ScannedNode;
  /** How many nodes the drag carries. */
  count?: number;
}

/** The drag preview of an OPC UA node: its name, data type, and node ID. */
export const HaulPreview = ({ node, count }: HaulPreviewProps): ReactElement => {
  const facts = [node.dataType, node.nodeId].filter((fact) => fact !== "");
  return (
    <Haul.Preview
      icon={resolveIcon(node)}
      name={node.name}
      facts={facts}
      count={count}
    />
  );
};
