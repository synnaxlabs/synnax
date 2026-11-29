// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type ReactElement, useEffect } from "react";

import { Lines } from "@/schematic/edge/common/lines";
import type { Diagram } from "@/vis/diagram";

/**
 * ConnectionLine hands the line a person drags out of a handle to the line store, where
 * the pen previews it as the pipe it will become. It draws nothing itself.
 */
export const ConnectionLine = ({
  source,
  target,
  sourceNode,
  sourceParam,
  targetNode,
  targetParam,
}: Diagram.ConnectionLineProps): ReactElement => {
  const lines = Lines.useStore("Edge.ConnectionLine");
  useEffect(() => {
    lines.setConnection({
      source: { node: sourceNode, handle: source },
      param: sourceParam,
      cursor: target.position,
      target:
        targetNode == null || targetParam == null
          ? null
          : { node: targetNode, handle: target, param: targetParam },
    });
  });
  useEffect(() => () => lines.setConnection(null), [lines]);
  return <g />;
};
