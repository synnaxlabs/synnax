// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import * as z from "zod";

import { type PlacedConfig, placedConfigZ, type Plan, planZ } from "@/link/copy/plan";

const PLAN_ENDPOINT = "/link/copy/plan";

const planReqZ = z.object({ config: placedConfigZ });

export interface ClientConfig {
  unary: UnaryClient;
}

/** Client plans the tasks that copy channels to a linked Core. */
export class Client {
  private readonly cfg: ClientConfig;

  constructor(cfg: ClientConfig) {
    this.cfg = cfg;
  }

  /**
   * Shows what the start of a copy task does on the other Core, and changes nothing.
   * @param config - The config of the task, saved or not.
   * @throws if the link of the config is down.
   */
  async plan(config: PlacedConfig): Promise<Plan> {
    return await this.cfg.unary.send(PLAN_ENDPOINT, { config }, planReqZ, planZ);
  }
}
