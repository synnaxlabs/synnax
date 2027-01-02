// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, rack, type resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import {
  createBaseProps,
  createResource,
  createSelection,
  createState,
} from "@/platform/tree/testutil";
import { createConsoleWrapper, createTestStore } from "@/testutil";

const client = createTestClient();

const root = Device.SCOPE_RESOURCE_ID;
const rackA = rack.resourceID(1);
const rackB = rack.resourceID(2);
const deviceA: resource.ID = { type: "ni_device", key: "a" };
const deviceB: resource.ID = { type: "ni_device", key: "b" };
const deviceC: resource.ID = { type: "ni_device", key: "c" };

// Renders the item for the top items, each with its ancestors, under the nearest
// common ancestor.
const renderItem = async (
  ancestorID: resource.ID,
  selected: { id: resource.ID; ancestors: resource.ID[] }[],
) => {
  const store = await createTestStore();
  const { wrapper } = await createConsoleWrapper({ client, store });
  const ids = selected.map(({ id }) => id);
  const props = {
    ...createBaseProps({ client, store }),
    selection: {
      ...createSelection({ ids, rootID: root, parentID: null, ancestorID }),
      topAncestors: selected.map(({ ancestors }) => ancestors),
    },
    state: createState(ids.map((id) => createResource(id, id.key))),
  };
  return render(
    <>
      <span>rendered</span>
      <Group.CreateFromSelectionItem {...props} />
    </>,
    { wrapper },
  );
};

describe("Group.CreateFromSelectionItem", () => {
  it("should offer to group devices under one rack", async () => {
    await renderItem(rackA, [
      { id: deviceA, ancestors: [rackA, root] },
      { id: deviceC, ancestors: [rackA, root] },
    ]);
    expect(await screen.findByText("Move to new folder")).toBeTruthy();
  });

  it("should offer to group a loose device with a device in a group on its rack", async () => {
    const folder = group.resourceID(id.create());
    await renderItem(rackA, [
      { id: deviceA, ancestors: [rackA, root] },
      { id: deviceC, ancestors: [folder, rackA, root] },
    ]);
    expect(await screen.findByText("Move to new folder")).toBeTruthy();
  });

  it("should not offer to group devices under different racks", async () => {
    await renderItem(root, [
      { id: deviceA, ancestors: [rackA, root] },
      { id: deviceB, ancestors: [rackB, root] },
    ]);
    await waitFor(() => expect(screen.getByText("rendered")).toBeTruthy());
    expect(screen.queryByText("Move to new folder")).toBeNull();
  });

  it("should offer to group racks at the top of the tree", async () => {
    await renderItem(root, [
      { id: rackA, ancestors: [root] },
      { id: rackB, ancestors: [root] },
    ]);
    expect(await screen.findByText("Move to new folder")).toBeTruthy();
  });
});
