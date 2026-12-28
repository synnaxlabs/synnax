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

/** What the user may do with the rule of a target. */
export interface Rights {
  /** Whether the user may create the rule, or change the one that the target has. */
  canSet: boolean;
  /** Whether the user may remove the rule that the target has. */
  canRemove: boolean;
}

/**
 * Checks the rights that the Core needs for the rule of a target. The Core lets only a
 * user who can delete the saved data have a rule do it.
 */
export const useRights = ({ id }: Target, own?: retention.Rule): Rights => {
  const target = id == null ? [] : [id];
  const rule = own == null ? [] : [retention.resourceID(own.key)];
  // Any channel can join a wider target later, so its rule needs all saved data.
  const data = framer.resourceID(id?.type === "channel" ? id.key : "");
  const canDeleteData = Access.useDeleteGranted(data);
  const canCreate = Access.useCreateGranted(retention.TYPE_RESOURCE_ID);
  const canUpdateTarget = Access.useUpdateGranted(target);
  const canUpdate = Access.useUpdateGranted(rule);
  const canDelete = Access.useDeleteGranted(rule);
  return {
    canSet: canDeleteData && (own == null ? canCreate && canUpdateTarget : canUpdate),
    canRemove: canDeleteData && own != null && canDelete && canUpdateTarget,
  };
};
