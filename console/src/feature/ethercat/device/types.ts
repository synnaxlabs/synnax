// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type ethercat, rack, type Synnax } from "@synnaxlabs/client";

import { SCAN_TYPE } from "@/feature/ethercat/types";

export const MAKE = "ethercat";

/** The name a rack lists in its integrations when its Driver runs this one. */
export const INTEGRATION_KEY = rack.integrationZ.enum.ethercat;

export const SLAVE_MODEL = "slave";

/** @returns whether the last scan found the slave on the bus. */
export const isConnected = ({
  status,
}: Pick<ethercat.slave.Slave, "status">): boolean => status?.details.connected === true;

/** @returns whether the user has given the slave an identifier. */
export const isConfigured = ({
  identifier,
}: Pick<ethercat.slave.Slave, "identifier">): boolean => identifier !== "";

/** The EtherCAT scanner for the task notification rule. A rack has a configured slave
 * once one of its slaves has an identifier. */
export const SCANNER = {
  scanType: SCAN_TYPE,
  hasConfiguredDevice: async (client: Synnax, rack: rack.Key): Promise<boolean> =>
    (await client.ethercat.slaves.retrieve({ where: { rack: { eq: rack } } })).some(
      isConfigured,
    ),
};
