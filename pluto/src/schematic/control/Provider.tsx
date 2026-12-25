// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type ReactElement, useState } from "react";

import { PlacementContext, PlacementStore } from "@/schematic/control/placementStore";
import { Control } from "@/telem/control";

export interface ProviderProps extends Control.Parts.ProviderProps {}

/**
 * Provider follows who has control of each symbol of a schematic, and where the icons
 * of the symbols draw. It sits inside the controller of the schematic, around the
 * schematic and its legend.
 */
export const Provider = (props: ProviderProps): ReactElement => {
  const [placement] = useState(() => new PlacementStore());
  return (
    <PlacementContext value={placement}>
      <Control.Parts.Provider {...props} />
    </PlacementContext>
  );
};
