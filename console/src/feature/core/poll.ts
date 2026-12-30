// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { AccessDeniedError, type installation, type Synnax } from "@synnaxlabs/client";
import { errors } from "@synnaxlabs/x";

import { Core } from "@/platform/core";

/**
 * Reads the state of the service of the Core. The answer is null for a Core that does
 * not run as a service, and for a user who may not see it.
 */
export const retrieveInfo = async (
  client: Synnax,
): Promise<installation.Info | null> => {
  try {
    return await client.installation.retrieve();
  } catch (e) {
    if (AccessDeniedError.matches(e)) return null;
    throw errors.fromUnknown(e);
  }
};

/** @returns the state of the service of the Core, or null when there is none yet. */
export const useInfo = (): installation.Info | null => Core.usePoll(retrieveInfo).data;
