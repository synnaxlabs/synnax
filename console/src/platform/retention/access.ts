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

import type { Target } from "@/platform/retention/useScope";

/**
 * Reports whether the user may create the rule of the target, or change and remove its
 * own. The Core lets only a user who can delete the saved data have a rule do it.
 */
export const useCanEdit = ({ id }: Target, own?: retention.Rule): boolean => {
  const target = id == null ? [] : [id];
  const rule = own == null ? [] : [retention.resourceID(own.key)];
  // Any channel can join a wider target later, so its rule needs all saved data.
  const data = framer.resourceID(id?.type === "channel" ? id.key : "");
  const canCreate = Access.useCreateGranted(
    own == null ? retention.TYPE_RESOURCE_ID : [],
  );
  const canUpdate = Access.useUpdateGranted([...target, ...rule]);
  const canDelete = Access.useDeleteGranted([data, ...rule]);
  return canCreate && canUpdate && canDelete;
};
