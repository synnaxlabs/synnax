// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax as Client } from "@synnaxlabs/client";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import type { Target } from "@/platform/version/check";
import { format } from "@/platform/version/format";
import { fetchNewerCore } from "@/platform/version/latestCore";
import { Session } from "@/session";

/** The page of the docs that says how to update a Core on each system. */
export const UPDATE_GUIDE_URL =
  "https://docs.synnaxlabs.com/reference/enterprise/upgrade";

/** The start of the key of a status about a Core that the Console can update. */
export const CORE_UPDATE_KEY_PREFIX = "coreUpdateFromConsole";

const canUpdateHere = async (client: Client | null, to: string): Promise<boolean> => {
  if (client == null) return false;
  try {
    const info = await client.installation.retrieve();
    if (info == null) return false;
    return info.updateBlocks.length === 0 && info.undoneVersion !== to;
  } catch (error) {
    // The command works also when the Console cannot tell.
    console.warn(error);
    return false;
  }
};

interface CoreNoticeProps {
  target: Target | null;
}

/**
 * Adds a status when the newest stable Core release is newer than the Core at target
 * and the user may take the Console past it. It checks again when the Core, its
 * version, or the grant changes. Renders nothing.
 */
export const CoreNotice = ({ target }: CoreNoticeProps): ReactElement | null => {
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  useAsyncEffect(
    async (signal) => {
      if (Session.Runtime.CORE_EMBEDDED || target == null || !target.latestGranted)
        return;
      let latest: string | null;
      try {
        latest = await fetchNewerCore(target.version, signal);
      } catch (error) {
        // A network with no internet access cannot reach the docs site.
        if (!signal.aborted) console.warn(error);
        return;
      }
      if (signal.aborted || latest == null) return;
      const here = await canUpdateHere(client, latest);
      if (signal.aborted) return;
      addStatus({
        key: `${here ? CORE_UPDATE_KEY_PREFIX : "coreUpdate"}-${latest}`,
        variant: "info",
        name: "Core",
        message: `Version ${format(latest)} available`,
        description: here
          ? "Install it on the Core page in Settings."
          : `Run ${Status.inlineCode(`synnax update ${latest}`)} as an administrator on the computer that runs the Core. In Docker, or if the command fails, follow the update guide at ${UPDATE_GUIDE_URL}.`,
      });
    },
    [client, target?.endpoint, target?.version, target?.latestGranted],
  );
  return null;
};
