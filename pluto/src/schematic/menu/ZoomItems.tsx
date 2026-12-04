// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { useContext } from "@/schematic/menu/context";
import { Diagram } from "@/vis/diagram";

/**
 * Zoom to fit, and Zoom to 100% in edit mode, for the canvas. Renders nothing
 * otherwise.
 */
export const ZoomItems = (): ReactElement | null => {
  const { editable, target } = useContext();
  if (target !== "canvas") return null;
  return (
    <>
      <Diagram.Menu.ZoomItem command="fit" />
      {editable && <Diagram.Menu.ZoomItem command="actual" />}
    </>
  );
};
