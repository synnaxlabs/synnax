// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { ethercat } from "@/ethercat";
import { group } from "@/group";
import { opcua } from "@/opcua";
import { project } from "@/project";
import { rack } from "@/rack";
import { resource } from "@/resource";
import { schematic } from "@/schematic";

const deviceResourceID = resource.createIDFactory<string>("device");
const DEVICE_TYPE_RESOURCE_ID = deviceResourceID("");

describe("canMove", () => {
  const destination = group.resourceID("g");

  it("should move a rack or project only into a group at the top", () => {
    const cases: [resource.ID, resource.ID, resource.ID][] = [
      [rack.resourceID(2), DEVICE_TYPE_RESOURCE_ID, rack.resourceID(1)],
      [project.resourceID("b"), project.TYPE_RESOURCE_ID, project.resourceID("a")],
    ];
    for (const [id, root, holder] of cases) {
      const moved = [{ id, ancestors: [root] }];
      expect(group.canMove({ root, destination, ancestors: [root], moved })).toBe(true);
      expect(
        group.canMove({ root, destination, ancestors: [holder, root], moved }),
      ).toBe(false);
    }
  });

  describe("device", () => {
    const root = DEVICE_TYPE_RESOURCE_ID;
    const canMove = (from: resource.ID[], to: resource.ID[]): boolean =>
      group.canMove({
        root,
        destination,
        ancestors: [...to, root],
        moved: [{ id: deviceResourceID("d"), ancestors: [...from, root] }],
      });

    it("should keep a device under its rack", () => {
      expect(canMove([rack.resourceID(1)], [rack.resourceID(1)])).toBe(true);
      expect(canMove([rack.resourceID(1)], [rack.resourceID(2)])).toBe(false);
    });

    it("should keep a device held by another device in place", () => {
      const from = [deviceResourceID("p"), rack.resourceID(1)];
      expect(canMove(from, [rack.resourceID(1)])).toBe(false);
    });
  });

  describe("group", () => {
    const root = DEVICE_TYPE_RESOURCE_ID;
    const canMove = (from: resource.ID[], to: resource.ID[]): boolean =>
      group.canMove({
        root,
        destination,
        ancestors: [...to, root],
        moved: [{ id: group.resourceID("h"), ancestors: [...from, root] }],
      });

    it("should move a group within its rack", () => {
      expect(canMove([rack.resourceID(1)], [rack.resourceID(1)])).toBe(true);
    });

    it("should keep a group under its rack", () => {
      expect(canMove([rack.resourceID(1)], [rack.resourceID(2)])).toBe(false);
    });
  });

  describe("typed device", () => {
    const root = DEVICE_TYPE_RESOURCE_ID;
    const canMove = (id: resource.ID, from: resource.ID[], to: resource.ID[]) =>
      group.canMove({
        root,
        destination,
        ancestors: [...to, root],
        moved: [{ id, ancestors: [...from, root] }],
      });

    it("should keep a typed device under its rack", () => {
      const id = opcua.server.resourceID("s");
      expect(canMove(id, [rack.resourceID(1)], [rack.resourceID(1)])).toBe(true);
      expect(canMove(id, [rack.resourceID(1)], [rack.resourceID(2)])).toBe(false);
    });

    it("should move a typed device out of one group into another", () => {
      const id = opcua.server.resourceID("s");
      const from = [group.resourceID("h"), rack.resourceID(1)];
      expect(canMove(id, from, [rack.resourceID(1)])).toBe(true);
    });

    it("should keep a typed device held by another record in place", () => {
      const r = rack.resourceID(1);
      const slave = ethercat.slave.resourceID("s");
      expect(canMove(slave, [ethercat.master.resourceID("m"), r], [r])).toBe(false);
    });
  });

  it("should move a record that is not pinned into a group under a project", () => {
    const root = project.TYPE_RESOURCE_ID;
    const ancestors = [project.resourceID("a"), root];
    const canMove = (id: resource.ID): boolean =>
      group.canMove({
        root,
        destination,
        ancestors,
        moved: [{ id, ancestors: [root] }],
      });
    expect(canMove(schematic.resourceID("s"))).toBe(true);
    expect(canMove(project.resourceID("b"))).toBe(false);
  });
});
