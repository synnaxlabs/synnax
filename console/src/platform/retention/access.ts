// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { framer, retention } from "@synnaxlabs/client";
import { Access } from "@synnaxlabs/pluto";

/**
 * Reports whether the user may set rules. The Core lets only a user who can delete
 * saved data have a rule do it.
 */
export const useCanEdit = (): boolean => {
  const canCreate = Access.useCreateGranted(retention.TYPE_RESOURCE_ID);
  const canDelete = Access.useDeleteGranted(framer.TYPE_RESOURCE_ID);
  return canCreate && canDelete;
};
