// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ethercat } from "@synnaxlabs/client";
import { compare } from "@synnaxlabs/x";

import { isConfigured, isConnected } from "@/feature/ethercat/device/types";

type Slave = ethercat.slave.Slave;

/** A new slave, and the old slaves that it can take the place of. */
export interface Replacement {
  /** A connected slave that the user has not configured. */
  slave: Slave;
  /**
   * The configured, enabled, and disconnected slaves of its rack, master, vendor, and
   * product, in order of name.
   */
  old: Slave[];
}

const sameModel = (a: Slave, b: Slave): boolean =>
  a.rack === b.rack &&
  a.master === b.master &&
  a.vendorId === b.vendorId &&
  a.productCode === b.productCode;

/**
 * Returns whether the new slave can take the place of the old slave: the new slave is
 * connected and not configured, and the old slave is configured, enabled, and
 * disconnected, on the same rack and master, with the same vendor and product. The
 * revision does not count, since a slave on its other bus port gives another revision.
 */
export const canReplace = (old: Slave, slave: Slave): boolean =>
  isConnected(slave) &&
  !isConfigured(slave) &&
  isConfigured(old) &&
  !old.disabled &&
  !isConnected(old) &&
  sameModel(old, slave);

/** Orders slaves by name. */
export const byName = compare.by<Slave, string>((s) => s.name, compare.natural);

/**
 * Returns each new slave in slaves that can take the place of an old slave, with the
 * old slaves it can replace.
 */
export const findReplacements = (slaves: Slave[]): Replacement[] =>
  slaves
    .map((slave) => ({
      slave,
      old: slaves.filter((o) => canReplace(o, slave)).sort(byName),
    }))
    .filter(({ old }) => old.length > 0);
