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

/** The start of the key of a status about a version that the Core refuses. */
export const CORE_REFUSED_KEY_PREFIX = "coreRefusesUpdate";

interface Notice {
  keyPrefix: string;
  description: string;
}

/**
 * @returns the notice that leads to the Core page in Settings, or null when only the
 * command can install the version.
 */
const describePage = async (
  client: Client | null,
  to: string,
): Promise<Notice | null> => {
  if (client == null) return null;
  try {
    const info = await client.installation.retrieve();
    if (info == null) return null;
    // The command refuses this version too, and the page says how to allow it again.
    if (info.refusedVersion === to)
      return {
        keyPrefix: CORE_REFUSED_KEY_PREFIX,
        description: "An update to this version failed. See the Core page in Settings.",
      };
    if (info.updateBlocks.length > 0) return null;
    return {
      keyPrefix: CORE_UPDATE_KEY_PREFIX,
      description: "Install it on the Core page in Settings.",
    };
  } catch (error) {
    // The command works also when the Console cannot tell.
    console.warn(error);
    return null;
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
      const { keyPrefix, description } = (await describePage(client, latest)) ?? {
        keyPrefix: "coreUpdate",
        description: `Run ${Status.inlineCode(`synnax update ${latest}`)} as an administrator on the computer that runs the Core. In Docker, or if the command fails, follow the update guide at ${UPDATE_GUIDE_URL}.`,
      };
      if (signal.aborted) return;
      addStatus({
        key: `${keyPrefix}-${latest}`,
        variant: "info",
        name: "Core",
        message: `Version ${format(latest)} available`,
        description,
      });
    },
    [client, target?.endpoint, target?.version, target?.latestGranted],
  );
  return null;
};
