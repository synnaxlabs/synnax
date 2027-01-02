// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import * as z from "zod";

import { type Load, loadZ } from "@/metrics/types.gen";

export interface ClientParams {
  unary: UnaryClient;
}

export class Client {
  private readonly unary: UnaryClient;

  constructor({ unary }: ClientParams) {
    this.unary = unary;
  }

  /**
   * Retrieves how much of its computer the Core uses. The Topology page of the Console
   * asks for it every few seconds.
   * @throws {AccessDeniedError} if the caller lacks permission to read the metrics.
   * @internal
   */
  async retrieveLoad(): Promise<Load> {
    return await this.unary.send("/metrics/load/retrieve", undefined, z.void(), loadZ);
  }
}
