// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { auth } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";

import { deleteToken, readToken } from "@/platform/core/token";
import { Session } from "@/session";

const endSession = async (core: Session.Core.Core): Promise<void> => {
  let { token } = core;
  try {
    token ??= await readToken(core);
  } finally {
    await deleteToken(core);
  }
  if (token == null) return;
  const client = auth.createTokenlessClient(Session.Core.reachParamsOf(core));
  await auth.endSession(client, token);
};

/**
 * Removes a saved Core, forgets its session token, and ends its session. The Core
 * leaves the list at once, and the token goes even when the Core does not answer. A
 * session the Core cannot be asked to end idles out.
 */
export const useRemove = (): ((core: Session.Core.Core) => void) => {
  const dispatch = Session.useDispatch();
  const handleError = Status.useErrorHandler();
  return (core) => {
    dispatch(Session.Core.remove(core.key));
    handleError(
      async () => await endSession(core),
      `Failed to end the session on ${core.name}`,
    );
  };
};
