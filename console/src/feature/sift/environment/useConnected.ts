// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useRetrieveMultiple } from "@/feature/sift/environment/queries";

const QUERY = { limit: 1 } as const;

/** @returns whether the Core has a Sift environment. False while it loads. */
export const useConnected = (): boolean =>
  (useRetrieveMultiple(QUERY).data?.length ?? 0) > 0;
