// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, type resource, type Synnax } from "@synnaxlabs/client";
import { record } from "@synnaxlabs/x";
import type { FC } from "react";

import { Tree } from "@/platform/tree";

const SCOPES = new Set<resource.Type>(
  Object.values(group.MEMBER_RULES).map(({ scope }) => scope),
);

/** Returns whether a tree holds groups. A tree root names its scope by type. */
export const isScope = (type: resource.Type): boolean => SCOPES.has(type);

/** Returns whether a group of the scope can hold a record of the type. */
export const canHold = (scope: resource.Type, type: resource.Type): boolean =>
  type === "group" ||
  record
    .entries(group.MEMBER_RULES)
    .some(([member, rule]) => member === type && rule.scope === scope);

export interface CreateItemsProps {
  /** The group that the new record sits in. */
  group: group.Key;
}

export interface SummaryProps {
  group: group.Key;
}

/** Lists the records of one type that sit in a group. */
export interface Member {
  type: group.MemberType;
  children: (client: Synnax, group: group.Key) => Tree.Source;
  /** The items of a group's menu that create records of the type in the group. */
  CreateItems?: FC<CreateItemsProps>;
  /** What the line of a group says about the records in it, after its name. */
  Summary?: FC<SummaryProps>;
}

interface GroupedQuery {
  where: { groups: group.Key[] };
}

/** Returns the member that lists the records a typed client finds in a group. */
export const createMember = <D extends record.KeyedNamed<record.Key>>(
  type: group.MemberType,
  retriever: (client: Synnax) => Tree.Retriever<GroupedQuery, D>,
): Member => ({
  type,
  children: (client, key) =>
    Tree.createSource(
      retriever(client),
      { where: { groups: [key] } },
      Tree.toResource(type),
    ),
});
