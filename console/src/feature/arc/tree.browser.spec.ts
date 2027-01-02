// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc as clientArc, NotFoundError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Arc } from "@/feature/arc";
import { ProbeMosaic, probeText } from "@/feature/panel/testutil";
import { retrieveRootFolderID } from "@/platform/arc/testutil";
import { findButton } from "@/platform/modals/testutil";
import {
  expandTreeRow,
  findTreeRootDrop,
  findTreeRow,
  getTreeRow,
  openTreeRowContextMenu,
  renderLiveTree,
} from "@/platform/tree/testutil";
import {
  awaitTextEditingElement,
  commitTextEdit,
  dragOnto,
  getBySelector,
  resolveFocusedTab,
} from "@/testutil";

const client = createTestClient();

const createArcInFolder = async () => {
  const arcsID = await retrieveRootFolderID(client);
  const folder = await client.arcs.folders.create({
    parent: arcsID.key,
    name: uniqueName("folder"),
  });
  const root = clientArc.folder.resourceID(folder.key);
  const arc = await client.arcs.create({
    name: uniqueName("arc"),
    type: "automation",
    source: { mode: "text" },
  });
  await client.arcs.folders.move(root, clientArc.resourceID(arc.key));
  return { arc, root };
};

describe("arc/tree", () => {
  describe("icon", () => {
    it("should draw the icon of the Arc's type", async () => {
      const { arc, root } = await createArcInFolder();
      const mod = await client.arcs.create({
        name: uniqueName("mod"),
        type: "module",
        source: { mode: "text" },
      });
      await client.arcs.folders.move(root, clientArc.resourceID(mod.key));
      await renderLiveTree({ client, root, items: Arc.TREE_ITEMS });
      const iconOf = async (name: string, icon: string) =>
        (await findTreeRow(name)).querySelector(`.lyra-icon--${icon}`);
      await waitFor(async () => expect(await iconOf(arc.name, "arc")).not.toBeNull());
      expect(await iconOf(mod.name, "module")).not.toBeNull();
    });
  });

  describe("drag preview", () => {
    it("should picture the Arc with the icon of its type", async () => {
      const { root } = await createArcInFolder();
      const mod = await client.arcs.create({
        name: uniqueName("mod"),
        type: "module",
        source: { mode: "text" },
      });
      await client.arcs.folders.move(root, clientArc.resourceID(mod.key));
      await renderLiveTree({ client, root, items: Arc.TREE_ITEMS });
      const row = await findTreeRow(mod.name);
      await waitFor(() =>
        expect(row.querySelector(".lyra-icon--module")).not.toBeNull(),
      );
      fireEvent.dragStart(row, { dataTransfer: new DataTransfer() });
      const layer = document.querySelector(".lyra-haul__layer");
      expect(layer?.querySelector(".lyra-icon--module")).not.toBeNull();
      expect(layer?.textContent).toBe(`${mod.name}Arc`);
    });

    it("should picture a folder with its type name", async () => {
      const { root } = await createArcInFolder();
      const sub = await client.arcs.folders.create({
        parent: root.key,
        name: uniqueName("sub"),
      });
      await renderLiveTree({ client, root, items: Arc.TREE_ITEMS });
      fireEvent.dragStart(await findTreeRow(sub.name), {
        dataTransfer: new DataTransfer(),
      });
      const layer = document.querySelector(".lyra-haul__layer");
      expect(layer?.textContent).toBe(`${sub.name}Folder`);
    });
  });

  describe("onSelect", () => {
    it("should open the Arc as a tab when the row is double-clicked", async () => {
      const { arc, root } = await createArcInFolder();
      const { store } = await renderLiveTree({
        client,
        root,
        items: Arc.TREE_ITEMS,
      });
      fireEvent.doubleClick(await findTreeRow(arc.name));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource.key).toBe(arc.key);
    });

    it("should open the Arc as a tab when the row is dropped on the layout", async () => {
      const { arc, root } = await createArcInFolder();
      const { store } = await renderLiveTree({
        client,
        root,
        items: Arc.TREE_ITEMS,
        extra: createElement(ProbeMosaic, { types: ["arc"] }),
      });
      await screen.findByText("Create panel");
      await userEvent.dragAndDrop(
        await findTreeRow(arc.name),
        getBySelector(document, ".console-mosaic--empty"),
      );
      expect(await screen.findByText(probeText(arc.key))).toBeTruthy();
      const tab = await resolveFocusedTab(store, client);
      expect(tab).toMatchObject({
        variant: "resource",
        resource: clientArc.resourceID(arc.key),
      });
    });
  });

  describe("drop", () => {
    it("moves an Arc into a folder when dropped onto it", async () => {
      const { arc, root } = await createArcInFolder();
      const sub = await client.arcs.folders.create({
        parent: root.key,
        name: uniqueName("sub"),
      });
      await renderLiveTree({ client, root, items: Arc.TREE_ITEMS });
      await findTreeRow(sub.name);
      fireEvent.dragStart(await findTreeRow(arc.name), {
        dataTransfer: new DataTransfer(),
      });
      fireEvent.drop(getTreeRow(sub.name), { dataTransfer: new DataTransfer() });
      await waitFor(async () => {
        const res = await client.arcs.retrieve({ key: arc.key });
        expect(res.folder).toBe(sub.key);
      });
    });
  });

  describe("drop below the rows", () => {
    it("moves an Arc in a folder to the root folder", async () => {
      const { arc, root } = await createArcInFolder();
      const sub = await client.arcs.folders.create({
        parent: root.key,
        name: uniqueName("sub"),
      });
      await client.arcs.folders.move(
        clientArc.folder.resourceID(sub.key),
        clientArc.resourceID(arc.key),
      );
      await renderLiveTree({
        client,
        root,
        items: Arc.TREE_ITEMS,
        rootItems: { arc_folder: Arc.TREE_ITEMS.arc_folder },
      });
      await findTreeRow(sub.name);
      expandTreeRow(sub.name);
      await findTreeRow(arc.name);
      dragOnto(getTreeRow(arc.name), await findTreeRootDrop());
      await waitFor(async () => {
        const res = await client.arcs.retrieve({ key: arc.key });
        expect(res.folder).toBe(root.key);
      });
    });
  });

  describe("context menu", () => {
    it("should offer Reload Console", async () => {
      const { arc, root } = await createArcInFolder();
      await renderLiveTree({ client, root, items: Arc.TREE_ITEMS });
      await openTreeRowContextMenu(arc.name);
      expect(await screen.findByText("Reload Console")).toBeTruthy();
    });

    it("opens the Arc as a tab from Edit", async () => {
      const { arc, root } = await createArcInFolder();
      const { store } = await renderLiveTree({
        client,
        root,
        items: Arc.TREE_ITEMS,
      });
      await openTreeRowContextMenu(arc.name);
      fireEvent.click(await screen.findByText("Edit"));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource.key).toBe(arc.key);
    });

    it("offers only the shared actions when several Arcs are selected", async () => {
      const { arc, root } = await createArcInFolder();
      const other = await client.arcs.create({
        name: uniqueName("mod"),
        type: "module",
        source: { mode: "text" },
      });
      await client.arcs.folders.move(root, clientArc.resourceID(other.key));
      await renderLiveTree({ client, root, items: Arc.TREE_ITEMS });
      fireEvent.click(await findTreeRow(arc.name));
      fireEvent.click(getTreeRow(other.name), { ctrlKey: true });
      await openTreeRowContextMenu(other.name);
      expect(await screen.findByText("Delete")).toBeTruthy();
      expect(screen.queryByText("Edit")).toBeNull();
      expect(screen.queryByText("Rename")).toBeNull();
      expect(screen.queryByText("Copy link")).toBeNull();
    });

    it("renames the Arc in place without a confirmation prompt", async () => {
      const { arc, root } = await createArcInFolder();
      await renderLiveTree({ client, root, items: Arc.TREE_ITEMS });
      await openTreeRowContextMenu(arc.name);
      fireEvent.click(await screen.findByText("Rename"));
      const editor = await awaitTextEditingElement();
      const renamed = uniqueName("renamed");
      commitTextEdit(editor, renamed);
      await waitFor(async () =>
        expect((await client.arcs.retrieve(arc.key)).name).toBe(renamed),
      );
      expect(screen.queryByText(/Are you sure you want to rename/)).toBeNull();
    });

    it("deletes a folder only after confirmation", async () => {
      const { root } = await createArcInFolder();
      const createSub = async () =>
        await client.arcs.folders.create({ parent: root.key, name: uniqueName("sub") });
      const kept = await createSub();
      const deleted = await createSub();
      await renderLiveTree({ client, root, items: Arc.TREE_ITEMS });
      const openDelete = async (name: string) => {
        await openTreeRowContextMenu(name);
        fireEvent.click(await screen.findByText("Delete"));
        await screen.findByText(`Are you sure you want to delete ${name}?`);
      };
      await openDelete(kept.name);
      fireEvent.click(findButton("Cancel"));
      await waitFor(() => expect(screen.queryByText(/Are you sure/)).toBeNull());
      await openDelete(deleted.name);
      fireEvent.click(findButton("Delete"));
      await waitFor(async () => {
        await expect(client.arcs.folders.retrieve([deleted.key])).rejects.toSatisfy(
          (e) => NotFoundError.matches(e),
        );
      });
      // A delete that the cancel let through would be done by now.
      await expect(client.arcs.folders.retrieve([kept.key])).resolves.toHaveLength(1);
    });
  });
});
