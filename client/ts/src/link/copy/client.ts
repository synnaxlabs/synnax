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

import { type Config, configZ, type Plan, planZ } from "@/link/copy/types.gen";

/** The type of the task that copies channels to a linked Core. */
export const TASK_TYPE = "link_copy";

const PLAN_ENDPOINT = "/link/copy/plan";

const planReqZ = z.object({ config: configZ });

export interface ClientConfig {
  unary: UnaryClient;
}

/** Client plans the tasks of the type `link_copy`, which copy channels to a Core. */
export class Client {
  private readonly cfg: ClientConfig;

  constructor(cfg: ClientConfig) {
    this.cfg = cfg;
  }

  /**
   * Shows what the start of a copy task does on the other Core, and changes nothing.
   * @param config - The config of the task, saved or not.
   * @throws {AccessDeniedError} if the caller lacks permission to create tasks or to
   * retrieve the link.
   * @throws {NotFoundError} if the link does not exist.
   * @throws {LinkDownError} if the link is down.
   * @throws {ValidationError} if a task cannot copy with the config.
   */
  async plan(config: Config): Promise<Plan> {
    return await this.cfg.unary.send(PLAN_ENDPOINT, { config }, planReqZ, planZ);
  }
}
