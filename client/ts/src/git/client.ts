// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { gitRemote } from "@/git/remote";
import { gitUnit } from "@/git/unit";

/** Client groups the clients of the Git resources. */
export class Client {
  readonly remotes: gitRemote.Client;
  readonly units: gitUnit.Client;

  constructor(cfg: gitRemote.ClientConfig) {
    this.remotes = new gitRemote.Client(cfg);
    this.units = new gitUnit.Client(cfg);
  }
}
