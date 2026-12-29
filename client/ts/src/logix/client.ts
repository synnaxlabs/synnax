// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { logixController } from "@/logix/controller";

/** Client groups the clients of the Logix resources. */
export class Client {
  readonly controllers: logixController.Client;

  constructor(cfg: logixController.ClientConfig) {
    this.controllers = new logixController.Client(cfg);
  }
}
