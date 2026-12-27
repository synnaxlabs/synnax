// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/used-by/Summary.css";

import { resource } from "@synnaxlabs/client";
import { Description } from "@synnaxlabs/lyra/description";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Resource } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Tree } from "@/platform/tree";
import { groupResolved, resolve, type Use } from "@/platform/used-by/uses";

// The most names one direction shows before it counts the rest.
const SHOWN = 4;

interface NameProps {
  resource: resource.Resource;
}

const Name = ({ resource: r }: NameProps): ReactElement => {
  const items = Tree.useItems();
  // A calculation has no tree item.
  const icon =
    r.id.type === "calculation" ? (
      <Icon.Calculation />
    ) : (
      (items[r.id.type] ?? Tree.DefaultItem).icon(r)
    );
  return (
    <Text.Text level="small" color={10} gap="small" overflow="fade">
      {icon}
      {r.name}
    </Text.Text>
  );
};

interface NamesProps {
  resources: resource.Resource[];
}

const Names = ({ resources }: NamesProps): ReactElement => {
  // One name takes no more room than the line that counts it.
  const count = resources.length === SHOWN + 1 ? SHOWN + 1 : SHOWN;
  const rest = resources.length - count;
  return (
    <Flex.Box y gap="small">
      {resources.slice(0, count).map((r) => (
        <Name key={resource.idToString(r.id)} resource={r} />
      ))}
      {rest > 0 && (
        <Text.Text level="small" color={9}>
          and {rest} more
        </Text.Text>
      )}
    </Flex.Box>
  );
};

export interface SummaryProps {
  /** The resources that use the item. */
  uses: Use[];
}

/**
 * Names the resources that use an item, as the items of a {@link Description.List}: one
 * item for each direction, with the first names and a count of the rest. It shows
 * nothing until the names load.
 */
export const Summary = ({ uses }: SummaryProps): ReactElement => {
  const { data = [] } = Resource.useResultMultiple(
    uses.length > 0 ? { ids: uses.map(({ id }) => id) } : null,
  );
  return (
    <>
      {groupResolved(resolve(uses, data)).map(({ title = "Used by", items }) => (
        <Description.Item key={title} className={CSS.BE("used-by", "summary")}>
          <Description.Label>{title}</Description.Label>
          <Description.Value>
            <Names resources={items.map(({ resource: r }) => r)} />
          </Description.Value>
        </Description.Item>
      ))}
    </>
  );
};
