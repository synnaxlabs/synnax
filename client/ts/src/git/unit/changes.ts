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

import { type Changes, changesZ } from "@/git/unit/types.gen";

const RETRIEVE_ENDPOINT = "/git/change/retrieve";

const retrieveResZ = z.object({ units: changesZ.array() });

/** ChangesClient tells what the Core changed since the last commit to Git. */
export class ChangesClient {
  constructor(private readonly unary: UnaryClient) {}

  /**
   * Retrieves the changed files of each project, and of the Global tier. It leaves out
   * a unit with no change, and each file with a record, or a link to one, that the
   * caller may not retrieve.
   * @throws {NotFoundError} if the Core has no Git remote.
   */
  async retrieve(): Promise<Changes[]> {
    const { units } = await this.unary.send(
      RETRIEVE_ENDPOINT,
      undefined,
      z.void(),
      retrieveResZ,
    );
    return units;
  }
}
