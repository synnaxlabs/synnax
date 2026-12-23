// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel, project } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Panel } from "@/feature/panel";
import { Project } from "@/feature/project";
import {
  createGroupItem,
  expandTreeRow,
  findTreeRow,
  renderLiveTree,
} from "@/platform/tree/testutil";

const client = createTestClient();

// The project lists no panels at its top, so each panel here sits in a group.
const GROUP_ITEM = createGroupItem({
  children: ({ client: c, id }) => [Panel.GROUP_MEMBER.children(c, id.key)],
});

const renderPanelTree = async (
  appearance: Pick<panel.New, "icon" | "color"> = {},
): Promise<panel.Panel> => {
  const { key } = await client.projects.create({ name: uniqueName("project") });
  const g = await client.groups.create({
    parent: project.resourceID(key),
    name: uniqueName("group"),
  });
  const pan = await client.panels.create({
    ...appearance,
    name: uniqueName("panel"),
    project: key,
  });
  await client.batch.send(client.panels.setGroupRequest(pan.key, g.key));
  await renderLiveTree({
    client,
    root: project.resourceID(key),
    items: { ...Project.TREE_ITEMS, ...Panel.TREE_ITEMS, group: GROUP_ITEM },
  });
  await waitFor(() => expandTreeRow(g.name));
  return pan;
};

const findRowIcon = async (
  pan: panel.Panel,
  icon: string,
): Promise<SVGElement | null> =>
  (await findTreeRow(pan.name)).querySelector<SVGElement>(`.lyra-icon--${icon}`);

describe("panel tree item", () => {
  it("should draw the default panel icon for a panel with none", async () => {
    const pan = await renderPanelTree();
    expect(await findRowIcon(pan, "panel")).not.toBeNull();
  });

  it("should draw the icon of the panel in its color", async () => {
    const pan = await renderPanelTree({
      icon: "valve",
      color: { type: "fixed", value: "#dc136c" },
    });
    const icon = await findRowIcon(pan, "valve");
    expect(icon?.style.getPropertyValue("--pluto-symbol-color")).toEqual(
      "220, 19, 108",
    );
  });

  it("should redraw the icon when another client changes it", async () => {
    const pan = await renderPanelTree();
    await findRowIcon(pan, "panel");
    const writer = createTestClient();
    await writer.panels.retrieve(pan.key);
    await writer.panels.dispatch(pan.key, panel.setIcon({ icon: "valve" }));
    await waitFor(async () => expect(await findRowIcon(pan, "valve")).not.toBeNull());
  });

  it("should picture a dragged panel with its icon", async () => {
    const pan = await renderPanelTree({ icon: "valve" });
    await waitFor(async () => expect(await findRowIcon(pan, "valve")).not.toBeNull());
    fireEvent.dragStart(await findTreeRow(pan.name), {
      dataTransfer: new DataTransfer(),
    });
    const layer = document.querySelector(".lyra-haul__layer");
    expect(layer?.querySelector(".lyra-icon--valve")).not.toBeNull();
    expect(layer?.textContent).toBe(`${pan.name}Panel`);
  });

  it("should picture a dragged panel in the named color of its icon", async () => {
    const named = await client.colors.create({
      name: uniqueName("color"),
      light: "#123456",
    });
    const pan = await renderPanelTree({
      icon: "valve",
      color: { type: "named", key: named.key },
    });
    await waitFor(async () =>
      expect(
        (await findRowIcon(pan, "valve"))?.style.getPropertyValue(
          "--pluto-symbol-color",
        ),
      ).toEqual("18, 52, 86"),
    );
    fireEvent.dragStart(await findTreeRow(pan.name), {
      dataTransfer: new DataTransfer(),
    });
    const icon = document
      .querySelector(".lyra-haul__layer")
      ?.querySelector<SVGElement>(".lyra-icon--valve");
    expect(icon?.style.getPropertyValue("--pluto-symbol-color")).toEqual("18, 52, 86");
  });

  // Each tab shows a record that the tree lists in its own place.
  it("should not expand into the records its tabs display", async () => {
    const pan = await renderPanelTree();
    expect((await findTreeRow(pan.name)).getAttribute("aria-expanded")).toBeNull();
  });
});
