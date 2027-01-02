// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { location } from "@synnaxlabs/x";

import type { Places } from "@/schematic/node/common/places";
import { isJacket } from "@/schematic/node/vessels/tank/jacket";

/** The items that a tank can hold inside it. */
export const INSIDE: Places.Inside = ["label", "readout"];

// A jacket is behind its tank, which shows the level for both.
const reads = (config: schematic.TankNodeConfig): boolean =>
  config.channel !== 0 && !isJacket(config);

/** @returns whether the tank shows its level in a readout. */
export const showsReadout = (config: schematic.TankNodeConfig): boolean =>
  config.readoutVisible && reads(config);

/** @returns whether the tank shows a scale beside it. */
export const showsScale = (config: schematic.TankNodeConfig): boolean =>
  config.scaleVisible && reads(config);

/** The least width of a tank that starts its readout inside, in px. */
const MIN_INSIDE_WIDTH = 100;

/** @returns where the readout of the tank sits until a person moves it. */
export const readoutStart = ({
  dimensions: { width },
}: schematic.TankNodeConfig): location.Location =>
  width < MIN_INSIDE_WIDTH ? "top" : "center";
