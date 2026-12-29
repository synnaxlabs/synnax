// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

export const VARIANT = "group_box" as const;

/** PADDING is the gap between a group box's edge and its members' bounds. */
export const PADDING = 20;

/** TOP_PADDING is the larger gap above the members' bounds. */
export const TOP_PADDING = 40;

export type Config = schematic.GroupBoxNodeConfig;

/** isConfig returns whether the config is that of a group box. */
export const isConfig = (c: schematic.ElementConfig | undefined): c is Config =>
  c?.variant === VARIANT;

/** isAssembly returns whether the group box holds a tank and its accessories. */
export const isAssembly = (c: schematic.ElementConfig | undefined): boolean =>
  isConfig(c) && c.assembly === true;

/** Container is the config of a group box that a wall makes a container. */
export interface Container extends Config {
  wall: schematic.Wall;
}

/** isContainer returns whether a wall makes the config a container. */
export const isContainer = (c: schematic.ElementConfig | undefined): c is Container =>
  isConfig(c) && c.wall != null;
