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
import { errors } from "@synnaxlabs/x";

import { deleteToken, readToken } from "@/platform/core/token";
import { Session } from "@/session";

// The delete reports its own failure, so the token still ends its session.
const takeToken = async (
  core: Session.Core.Core,
  handleError: Status.ErrorHandler,
): Promise<string | undefined> => {
  try {
    return core.token ?? (await readToken(core));
  } finally {
    handleError(async () => await deleteToken(core), "Failed to forget the session");
  }
};

/**
 * Removes a saved Core, forgets its session token, and ends its session. The Core
 * leaves the list at once, and the token goes even when the Core does not answer. A
 * session the Core cannot be asked to end idles out.
 */
export const useRemove = (): ((core: Session.Core.Core) => void) => {
  const dispatch = Session.useDispatch();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  return (core) => {
    dispatch(Session.Core.remove(core.key));
    handleError(async () => {
      const token = await takeToken(core, handleError);
      if (token == null) return;
      const client = auth.createTokenlessClient(Session.Core.reachParamsOf(core));
      try {
        await auth.endSession(client, token);
      } catch (e) {
        addStatus({
          variant: "error",
          name: core.name,
          message: "Failed to end session",
          description: `The session stays open on the Core until it is idle for too long. ${errors.fromUnknown(e).message}`,
        });
      }
    }, "Failed to read the saved session");
  };
};
