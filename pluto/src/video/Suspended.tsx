// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { video } from "@synnaxlabs/client";
import type { PropsWithChildren, ReactElement } from "react";

import { useEnsure } from "@/video/queries";
import { Scope } from "@/video/scope";

export const useKey = Scope.use;

export interface SuspendedProps extends PropsWithChildren {
  videoKey: video.Key;
}

/** Suspends until the video view is in the cache, and names it to its children. */
export const Suspended = ({ videoKey, children }: SuspendedProps): ReactElement => {
  useEnsure({ key: videoKey });
  return <Scope.Provider value={videoKey}>{children}</Scope.Provider>;
};
