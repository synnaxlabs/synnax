// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { retention } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useRuleModal } from "@/platform/retention/useRuleModal";
import type { Target } from "@/platform/retention/useScope";

/** Opens the retention rule of the item. Absent when the user cannot see rules. */
export const RuleMenuItem = (target: Target): ReactElement | null => {
  const open = useRuleModal();
  const canSee = Access.useRetrieveGranted(retention.TYPE_RESOURCE_ID);
  if (!canSee) return null;
  return (
    <Menu.Item itemKey="retentionRule" onClick={() => open(target)}>
      <Icon.Time />
      Retention rule
    </Menu.Item>
  );
};
