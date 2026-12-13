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
import * as z from "zod";

import { Agitators } from "@/schematic/node/agitators";
import { Controls } from "@/schematic/node/controls";
import { Cryogenics } from "@/schematic/node/cryogenics";
import { Exchangers } from "@/schematic/node/exchangers";
import { Fittings } from "@/schematic/node/fittings";
import { Flowmeters } from "@/schematic/node/flowmeters";
import { General } from "@/schematic/node/general";
import { Iso } from "@/schematic/node/iso";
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

const FULL: Group[] = [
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

/**
 * symbolSetZ names a set of built-in symbols. The library holds two: the full design,
 * which is the default, and the ISO symbols. A person picks one when placing a symbol.
 */
export const symbolSetZ = z.enum(["full", "iso"]);
export type SymbolSet = z.infer<typeof symbolSetZ>;

/** SET_NAMES maps each set to the name the symbols toolbar shows for it. */
export const SET_NAMES: Record<SymbolSet, string> = { full: "Full", iso: "ISO" };

/**
 * SET_GROUPS maps each set to the groups the symbols toolbar shows while it is picked.
 * Both sets start with the general group, whose widgets have no ISO drawing.
 */
export const SET_GROUPS: Record<SymbolSet, Group[]> = {
  full: FULL,
  iso: [General.GROUP, ...Iso.GROUPS],
};

/** GROUPS are the groups of every set. */
export const GROUPS: Group[] = [...FULL, ...Iso.GROUPS];

const STATIC_KEYS: ReadonlySet<string> = new Set(GROUPS.map(({ key }) => key));

/**
 * @returns the key of the group the symbols toolbar shows when a person picks set with
 * the group of key selected. A group the set holds, or a group of custom symbols,
 * stays. Another group of built-ins gives way to its twin in the set, else to the set's
 * first group.
 */
export const groupIn = (set: SymbolSet, key: string): string => {
  const groups = SET_GROUPS[set];
  if (!STATIC_KEYS.has(key) || groups.some((g) => g.key === key)) return key;
  const twin =
    set === "iso"
      ? `${Iso.PREFIX}${key}`
      : key.startsWith(Iso.PREFIX)
        ? key.slice(Iso.PREFIX.length)
        : key;
  return groups.find((g) => g.key === twin)?.key ?? groups[0].key;
};
