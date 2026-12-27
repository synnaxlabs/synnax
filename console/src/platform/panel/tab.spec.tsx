// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  panel,
  project,
  query,
  schematic,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { type Flux, Schematic } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from "@testing-library/react";
import { type PropsWithChildren, type ReactElement, Suspense } from "react";
import { describe, expect, it, vi } from "vitest";

import { Panel } from "@/platform/panel";
import {
  createPanelWrapper,
  createServerPanel,
  primePanel,
} from "@/platform/panel/testutil";
import {
  awaitTextEditing,
  awaitTextEditingElement,
  commitTextEdit,
  countEditableText,
  createTestClientWithGrants,
  findEditableText,
  renderWithConsole,
} from "@/testutil";

const client = createTestClient();

describe("Panel tab", () => {
  describe("useTab", () => {
    it("resolves the renderer registered for the active tab's type", async () => {
      const tabKey = uuid.create();
      const existing = await createServerPanel(client, {
        variant: "leaf",
        tabs: [{ variant: "view", key: tabKey, type: "custom_view" }],
      });
      const { wrapper: Base } = await createPanelWrapper({
        client,
        panelKey: existing.key,
        tabKey,
      });
      await primePanel(Base, existing.key);
      const renderer: Panel.Tab = {
        title: "Custom",
        Content: () => <>content</>,
        Name: () => <>name</>,
        Icon: () => <>icon</>,
      };
      const renderers: Panel.Tabs = { custom_view: renderer };
      const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
        <Base>
          <Panel.RendererContext value={renderers}>{children}</Panel.RendererContext>
        </Base>
      );
      const { result } = renderHook(() => Panel.useTab(), { wrapper: Wrapper });
      await waitFor(() => expect(result.current).toBe(renderer));
    });

    it("throws when no renderer is registered for the active tab's type", async () => {
      const tabKey = uuid.create();
      const existing = await createServerPanel(client, {
        variant: "leaf",
        tabs: [{ variant: "view", key: tabKey, type: "unregistered_view" }],
      });
      const { wrapper: Base } = await createPanelWrapper({
        client,
        panelKey: existing.key,
        tabKey,
      });
      await primePanel(Base, existing.key);
      const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
        <Base>
          <Panel.RendererContext value={{}}>{children}</Panel.RendererContext>
        </Base>
      );
      expect(() => renderHook(() => Panel.useTab(), { wrapper: Wrapper })).toThrow(
        "no renderer for tab type unregistered_view",
      );
    });
  });

  describe("ResourceGuard", () => {
    it("swaps to the tombstone once the resource is deleted, and back on restore", async () => {
      const { key: project } = await client.projects.create({
        name: uniqueName("project"),
      });
      const schem = await client.schematics.create({ project, name: "Guarded" });
      const tabKey = uuid.create();
      const existing = await createServerPanel(
        client,
        {
          variant: "leaf",
          tabs: [
            {
              variant: "resource",
              key: tabKey,
              resource: schematic.resourceID(schem.key),
            },
          ],
        },
        project,
      );
      const { wrapper: Base } = await createPanelWrapper({
        client,
        panelKey: existing.key,
        tabKey,
        project,
      });
      await primePanel(Base, existing.key);
      await client.schematics.retrieve(schem.key);

      const renderers: Panel.Tabs = {
        [schematic.TYPE_RESOURCE_ID.type]: {
          title: "Schematic",
          Content: () => <>content</>,
          Name: () => <>name</>,
          Icon: () => <>icon</>,
          Guard: Panel.createGuard(Schematic),
        },
      };
      const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
        <Base>
          <Panel.RendererContext value={renderers}>{children}</Panel.RendererContext>
        </Base>
      );
      Wrapper.displayName = "ResourceGuardWrapper";
      const Fallback = ({ name }: Flux.Tombstone): ReactElement => (
        <>{name} was deleted</>
      );
      render(
        <Panel.ResourceGuard FallbackComponent={Fallback}>
          <div>live content</div>
        </Panel.ResourceGuard>,
        { wrapper: Wrapper },
      );
      expect(await screen.findByText("live content")).toBeTruthy();

      await act(async () => await client.schematics.delete(schem.key));
      expect(await screen.findByText("Guarded was deleted")).toBeTruthy();
      expect(screen.queryByText("live content")).toBeNull();

      // Restoring re-creates from the corpse under the original key. The guard
      // re-reads its own query: no boundary reset and no refetch.
      const corpse = query.requireCorpse(
        client.schematics.watch(schem.key).getCached(),
      );
      await act(async () => {
        await client.schematics.create({ ...corpse, project });
      });
      expect(await screen.findByText("live content")).toBeTruthy();
    });
  });

  describe("createStaticTabName", () => {
    it("renders a component displaying the provided name", async () => {
      const Name = Panel.createStaticTabName({
        name: "Static Tab Name",
        icon: <Icon.Schematic />,
      });
      await renderWithConsole(<Name />);
      expect(screen.getByText("Static Tab Name")).toBeTruthy();
    });
  });

  describe("createEditableTabName", () => {
    const renderName = async (
      mount: (Name: Panel.TabName) => ReactElement = (Name) => <Name />,
      as: Client = client,
      overrides: Partial<Panel.EditableTabNameService> = {},
    ) => {
      const project = (await client.projects.create({ name: uniqueName("proj") })).key;
      const { key: resourceKey } = await client.schematics.create({
        name: uniqueName("schematic"),
        project,
      });
      const tabKey = uuid.create();
      const existing = await createServerPanel(
        client,
        {
          variant: "leaf",
          tabs: [
            {
              variant: "resource",
              key: tabKey,
              resource: schematic.resourceID(resourceKey),
            },
          ],
        },
        project,
      );
      const { wrapper: Base } = await createPanelWrapper({
        client: as,
        panelKey: existing.key,
        tabKey,
        project,
      });
      await primePanel(Base, existing.key);
      const ensureRetrieved = vi.fn();
      const rename = vi.fn();
      const service: Panel.EditableTabNameService = {
        useEnsure: ensureRetrieved,
        useName: () => "Resolved Name",
        useRename: () => ({ update: rename }),
        ...overrides,
      };
      const Name = Panel.createEditableTabName(service, <Icon.Schematic />);
      render(mount(Name), { wrapper: Base });
      await waitFor(() =>
        expect(screen.getAllByText("Resolved Name").length).toBeTruthy(),
      );
      return { resourceKey, tabKey, ensureRetrieved, rename };
    };

    it("renders the injected service's name for the tab's resource", async () => {
      const { resourceKey, ensureRetrieved } = await renderName();
      expect(ensureRetrieved).toHaveBeenCalledWith({ key: resourceKey });
    });

    it("commits a rename through the injected service", async () => {
      const { resourceKey, rename } = await renderName();
      fireEvent.doubleClick(screen.getByText("Resolved Name"));
      const editing = await awaitTextEditingElement();
      act(() => commitTextEdit(editing, "Renamed Tab"));
      await waitFor(() =>
        expect(rename).toHaveBeenCalledWith({ key: resourceKey, name: "Renamed Tab" }),
      );
    });

    it("shows the old name again when the service resolves false", async () => {
      const update = vi.fn(async () => false);
      await renderName(undefined, client, { useRename: () => ({ update }) });
      fireEvent.doubleClick(screen.getByText("Resolved Name"));
      const editing = await awaitTextEditingElement();
      act(() => commitTextEdit(editing, "Refused"));
      await waitFor(() => expect(update).toHaveBeenCalledOnce());
      expect(await screen.findByText("Resolved Name")).toBeTruthy();
    });

    it("renders static text for a resource that keeps its name", async () => {
      const { tabKey, resourceKey } = await renderName(undefined, client, {
        useIsNameFixed: ({ key }) => key !== "",
      });
      expect(resourceKey).not.toBe("");
      expect(countEditableText(Panel.tabNameID(tabKey))).toEqual(0);
    });

    it("renders static text that cannot be edited when renaming is not allowed", async () => {
      const { tabKey, rename } = await renderName((Name) => (
        <Name allowRename={false} />
      ));
      expect(() => findEditableText(Panel.tabNameID(tabKey))).toThrow();
      fireEvent.doubleClick(screen.getByText("Resolved Name"));
      expect(document.querySelector('[contenteditable="true"]')).toBeNull();
      expect(rename).not.toHaveBeenCalled();
    });

    it("renders static text for a subject who cannot update the resource", async () => {
      const { tabKey, rename } = await renderName(
        (Name) => <Name />,
        await createTestClientWithGrants(client, {
          retrieve: [
            panel.TYPE_RESOURCE_ID,
            project.TYPE_RESOURCE_ID,
            schematic.TYPE_RESOURCE_ID,
          ],
        }),
      );
      await act(async () => {});
      expect(countEditableText(Panel.tabNameID(tabKey))).toEqual(0);
      fireEvent.doubleClick(screen.getByText("Resolved Name"));
      expect(rename).not.toHaveBeenCalled();
    });

    it("routes editTabName to the renameable mount when the name renders twice", async () => {
      const { resourceKey, tabKey, rename } = await renderName((Name) => (
        <>
          <Name allowRename={false} />
          <Name />
        </>
      ));
      expect(screen.getAllByText("Resolved Name")).toHaveLength(2);
      expect(countEditableText(Panel.tabNameID(tabKey))).toEqual(1);
      act(() => Panel.editTabName(tabKey));
      const editing = await awaitTextEditing(Panel.tabNameID(tabKey));
      act(() => commitTextEdit(editing, "Renamed Twice"));
      await waitFor(() =>
        expect(rename).toHaveBeenCalledWith({
          key: resourceKey,
          name: "Renamed Twice",
        }),
      );
      expect(rename).toHaveBeenCalledTimes(1);
    });
  });

  describe("lazyComponent", () => {
    it("loads the named export on first render and renders it", async () => {
      const load = vi.fn(async () => ({ Content: () => <p>Loaded</p> }));
      const Content = Panel.lazyComponent(load, "Content");
      expect(load).not.toHaveBeenCalled();
      await act(async () => {
        render(
          <Suspense fallback={<p>Loading</p>}>
            <Content />
          </Suspense>,
        );
      });
      expect(await screen.findByText("Loaded")).toBeTruthy();
      expect(load).toHaveBeenCalledTimes(1);
    });

    it("shares one load between preload and the first render", async () => {
      const load = vi.fn(async () => ({ Content: () => <p>Loaded</p> }));
      const Content = Panel.lazyComponent(load, "Content");
      await Promise.all([Content.preload(), Content.preload()]);
      expect(load).toHaveBeenCalledTimes(1);
      await act(async () => {
        render(
          <Suspense fallback={<p>Loading</p>}>
            <Content />
          </Suspense>,
        );
      });
      expect(await screen.findByText("Loaded")).toBeTruthy();
      expect(load).toHaveBeenCalledTimes(1);
    });
  });
});
