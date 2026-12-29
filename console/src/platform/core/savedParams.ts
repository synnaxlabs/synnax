// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { SynnaxParams } from "@synnaxlabs/client";

import { readToken } from "@/platform/core/token";
import { Session } from "@/session";

/**
 * Retrieves the parameters of a client that resumes the session this Console saved for
 * a Core, or undefined when it saved none. The session outlives the client.
 * @throws {Error} if the saved session cannot be read.
 */
export const retrieveSavedParams = async (
  core: Session.Core.Core,
): Promise<SynnaxParams | undefined> => {
  const token = core.token ?? (await readToken(core));
  if (token == null) return undefined;
  return { ...Session.Core.reachParamsOf(core), token, sessionPersistent: true };
};
