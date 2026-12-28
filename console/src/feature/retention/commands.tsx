// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { framer, retention } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access } from "@synnaxlabs/pluto";

import { Command } from "@/platform/command";
import { Retention } from "@/platform/retention";

const useSetRule = () => {
  const open = Retention.useRuleModal();
  return () => open(Retention.ALL_CHANNELS);
};

const useCanSetRule = (): boolean => {
  const canCreate = Access.useCreateGranted(retention.TYPE_RESOURCE_ID);
  const canDelete = Access.useDeleteGranted(framer.TYPE_RESOURCE_ID);
  return canCreate && canDelete;
};

const SetRuleCommand = Command.create({
  key: "retention_rule_set_all",
  name: "Set retention rule for all channels",
  icon: <Icon.Time />,
  useOnSelect: useSetRule,
  useVisible: useCanSetRule,
});

export const COMMANDS = [SetRuleCommand];
