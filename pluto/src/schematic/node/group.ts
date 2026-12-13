// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { group } from "@synnaxlabs/client";
import type { Icon } from "@synnaxlabs/lyra/icon";

import { Control } from "@/schematic/node/control";
import { Cryogenics } from "@/schematic/node/cryogenics";
import { Fittings } from "@/schematic/node/fittings";
import { Flowmeters } from "@/schematic/node/flowmeters";
import { General } from "@/schematic/node/general";
import { Process } from "@/schematic/node/process";
import { Exchangers } from "@/schematic/node/process/exchangers";
import { Pumps } from "@/schematic/node/pumps";
import { Safety } from "@/schematic/node/safety";
import { Sensors } from "@/schematic/node/sensors";
import { Stands } from "@/schematic/node/stands";
import { Valves } from "@/schematic/node/valves";
import { Vessels } from "@/schematic/node/vessels";

export interface Group extends group.Group {
  Icon: Icon.FC;
  /** The keys of the toolbar symbols in the group: built-in names and node variants. */
  symbols: string[];
}

export const GROUPS: Group[] = [
  General.GROUP,
  Vessels.GROUP,
  Valves.GROUP,
  Pumps.GROUP,
  Flowmeters.GROUP,
  Sensors.GROUP,
  Control.GROUP,
  Stands.GROUP,
  Cryogenics.GROUP,
  Exchangers.GROUP,
  Process.GROUP,
  Safety.GROUP,
  Fittings.GROUP,
];
