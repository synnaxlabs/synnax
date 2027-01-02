// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type resource, retention } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Group, Project } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Retention } from "@/platform/retention";

interface Owner {
  name: string;
  icon: Icon.ReactElement;
}

/** Names what a rule belongs to: a folder, a project, or the whole Core. */
const useOwner = (target?: resource.ID): Owner => {
  const folder = Group.useResultList(
    target?.type === "group" ? { key: [target.key] } : null,
  );
  const project = Project.useResult(
    target?.type === "project" ? { key: target.key } : null,
  );
  if (target?.type === "group")
    return { name: folder.data?.[0]?.name ?? "its folder", icon: <Icon.Group /> };
  if (target?.type === "project")
    return { name: project.data?.name ?? "its project", icon: <Icon.Project /> };
  return { name: "all channels", icon: <Icon.Core /> };
};

export interface RuleProps {
  ch: channel.Channel;
}

const Base = ({ ch }: RuleProps): ReactElement | null => {
  const open = Retention.useRuleModal();
  const applied = Retention.useApplied(ch);
  const owner = useOwner(applied?.rule?.target);
  if (applied == null) return null;
  const { rule, own } = applied;
  const inherited = rule != null && !own;
  return (
    <Button.Button
      variant="text"
      size="small"
      level="small"
      textColor={9}
      tooltip={inherited ? `Same as ${owner.name}` : "Retention rule"}
      onClick={() =>
        open({ id: channel.resourceID(ch.key), name: channel.displayName(ch) })
      }
    >
      {inherited && owner.icon}
      {rule?.keep == null
        ? "Kept forever"
        : `Deletes after ${Retention.nameKeep(rule.keep)}`}
    </Button.Button>
  );
};

/** Says how long the data stays, and opens the rule that says so. */
export const Rule = ({ ch }: RuleProps): ReactElement | null => {
  const canRead = Access.useRetrieveGranted(retention.TYPE_RESOURCE_ID);
  if (!canRead) return null;
  return <Base ch={ch} />;
};
