// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { etherCATMaster } from "@/ethercat/master";
import { etherCATSlave } from "@/ethercat/slave";

/** Client groups the clients of the EtherCAT resources. */
export class Client {
  readonly masters: etherCATMaster.Client;
  readonly slaves: etherCATSlave.Client;

  constructor(cfg: etherCATMaster.ClientConfig) {
    this.masters = new etherCATMaster.Client(cfg);
    this.slaves = new etherCATSlave.Client(cfg);
  }
}
