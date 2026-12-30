// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, ethercat } from "@synnaxlabs/client";

import { SelectList } from "@/feature/ethercat/slave/Select";
import {
  getEntryLabel,
  type PDOType,
  usableEntries,
  WRITE_TYPE,
} from "@/feature/ethercat/task/types";
import type { Device } from "@/platform/device";

const KINDS: PDOType[] = ["inputs", "outputs"];

/** The PDO entries of EtherCAT slaves, which channels can move between. */
export const SOURCE_CONFIG: Device.SourceConfig = {
  List: SelectList,
  label: "Entry",
  addresses: {
    retrieve: async (client, key) => {
      const [slave, channels] = await Promise.all([
        client.ethercat.slaves.retrieve({ key }),
        client.channels.retrieve({
          where: { devices: [ethercat.slave.resourceID(key)] },
          includeUses: true,
        }),
      ]);
      const used = new Set(
        channels
          .flatMap(({ uses = [] }: channel.Channel) => uses)
          .flatMap(({ points }) => points)
          .filter(({ device }) => device?.key === key)
          .map(({ address }) => address),
      );
      return KINDS.flatMap((kind) =>
        usableEntries(slave, kind).map((entry) => {
          const address = ethercat.formatAddress(entry);
          return {
            address,
            terminal: address,
            label: getEntryLabel(entry),
            kind,
            free: !used.has(address),
          };
        }),
      );
    },
    kindOf: ({ taskType }) => (taskType === WRITE_TYPE ? "outputs" : "inputs"),
  },
};
