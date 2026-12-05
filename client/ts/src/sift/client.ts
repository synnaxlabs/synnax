// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { siftEnvironment as environment } from "@/sift/environment";

/** Client groups the clients of the Sift resources. */
export class Client {
  readonly environments: environment.Client;

  constructor(cfg: environment.ClientConfig) {
    this.environments = new environment.Client(cfg);
  }
}
