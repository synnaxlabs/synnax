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

// Forgets the saved token once it is read, or once the read fails.
const endSession = async (
  core: Session.Core.Core,
  forgetToken: () => void,
): Promise<void> => {
  let token: string | undefined;
  try {
    token = core.token ?? (await readToken(core));
  } finally {
    forgetToken();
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
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  return (core) => {
    const { key, name } = core;
    dispatch(Session.Core.remove(key));
    const forgetToken = (): void =>
      handleError(async () => await deleteToken(core), {
        name,
        message: "Failed to forget the session",
      });
    endSession(core, forgetToken).catch((e: unknown) =>
      addStatus({
        variant: "error",
        name,
        message: "Failed to end session",
        description: `The session stays open on the Core until it is idle for too long. ${errors.fromUnknown(e).message}`,
      }),
    );
  };
};
