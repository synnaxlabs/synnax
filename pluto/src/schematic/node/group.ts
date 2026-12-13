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

import { Agitators } from "@/schematic/node/agitators";
import { Controls } from "@/schematic/node/controls";
import { Cryogenics } from "@/schematic/node/cryogenics";
import { Exchangers } from "@/schematic/node/exchangers";
import { Fittings } from "@/schematic/node/fittings";
import { Flowmeters } from "@/schematic/node/flowmeters";
import { General } from "@/schematic/node/general";
import { Power } from "@/schematic/node/power";
import { Process } from "@/schematic/node/process";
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
  Controls.GROUP,
  Stands.GROUP,
  Cryogenics.GROUP,
  Power.GROUP,
  Exchangers.GROUP,
  Agitators.GROUP,
  Process.GROUP,
  Safety.GROUP,
  Fittings.GROUP,
];
