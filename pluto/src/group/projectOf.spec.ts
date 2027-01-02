// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, project } from "@synnaxlabs/client";
import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Group } from "@/group";

const create = (parent?: group.Group["parent"]): group.Group =>
  group.groupZ.parse({ key: uuid.create(), name: "Group", scope: "channel", parent });

const byKey = (...groups: group.Group[]): Map<group.Key, group.Group> =>
  new Map(groups.map((g) => [g.key, g]));

describe("Group.projectOf", () => {
  it("should find the project above nested groups", () => {
    const key = uuid.create();
    const top = create(project.resourceID(key));
    const nested = create(group.resourceID(top.key));
    expect(Group.projectOf(nested, byKey(top, nested))).toBe(key);
  });

  it("should return undefined for a global group", () => {
    const top = create();
    const nested = create(group.resourceID(top.key));
    expect(Group.projectOf(nested, byKey(top, nested))).toBeUndefined();
  });

  it("should return undefined when a group above is absent", () => {
    expect(Group.projectOf(create(group.resourceID(uuid.create())), byKey())).toBe(
      undefined,
    );
  });

  it("should end at a cycle", () => {
    const a = create();
    const b = create(group.resourceID(a.key));
    a.parent = group.resourceID(b.key);
    expect(Group.projectOf(a, byKey(a, b))).toBeUndefined();
  });
});
