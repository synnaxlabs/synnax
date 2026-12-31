// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { semver } from "@synnaxlabs/x";
import { useState } from "react";
import * as z from "zod";

import { isDev } from "@/platform/version/build";

const RELEASE_URL = "https://docs.synnaxlabs.com/releases/core/latest.json";

const releaseZ = z.object({ version: semver.versionZ });

/**
 * Reads the newest stable Core release from the docs site.
 * @returns its version when it is newer than current, else null. A dev build has no
 * newer release.
 * @throws if the docs site cannot be reached, or its answer is not a release.
 */
export const fetchNewerCore = async (
  current: string,
  signal: AbortSignal,
): Promise<string | null> => {
  if (isDev(current)) return null;
  const res = await fetch(RELEASE_URL, { signal });
  if (!res.ok) throw new Error(`${RELEASE_URL} returned ${res.status}`);
  const { version } = releaseZ.parse(await res.json());
  return semver.newer(version, current) ? version : null;
};

interface NewerCoreResult {
  /** The newest release, or null when there is none that is newer. */
  version: string | null;
  /** Whether the last check failed, so that a newer release can exist. */
  failed: boolean;
  /** Whether the first check has no answer yet. */
  pending: boolean;
}

export interface UseNewerCoreReturn extends NewerCoreResult {
  /** Checks again. */
  check: () => void;
}

/** @returns the newest Core release when it is newer than the version current. */
export const useNewerCore = (current: string): UseNewerCoreReturn => {
  const [result, setResult] = useState<NewerCoreResult>({
    version: null,
    failed: false,
    pending: true,
  });
  const [attempt, setAttempt] = useState(0);
  useAsyncEffect(
    async (signal) => {
      let version: string | null;
      try {
        version = await fetchNewerCore(current, signal);
      } catch (error) {
        if (signal.aborted) return;
        // A network with no internet access cannot reach the docs site.
        console.warn(error);
        setResult({ version: null, failed: true, pending: false });
        return;
      }
      if (!signal.aborted) setResult({ version, failed: false, pending: false });
    },
    [current, attempt],
  );
  const { version, failed, pending } = result;
  return {
    // After an update, the last answer is still the one for the old version.
    version: version != null && semver.newer(version, current) ? version : null,
    failed,
    pending,
    check: () => setAttempt((prev) => prev + 1),
  };
};
