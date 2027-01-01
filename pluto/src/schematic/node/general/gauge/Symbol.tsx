// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { ReactElement } from "react";

import { Gauge } from "@/schematic/node/common/gauge";
import type { NodeProps } from "@/schematic/node/spec";

const GRID = { allowRotate: false };

export const Symbol = (props: NodeProps<schematic.GaugeNodeConfig>): ReactElement => {
  const { shape, scaleVisible } = props.config;
  return (
    <Gauge.Gauge
      {...props}
      track={{ variant: "round", shape }}
      numbered={scaleVisible}
      grid={GRID}
    />
  );
};
