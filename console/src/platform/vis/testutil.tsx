// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, type project, type Synnax } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { Canvas } from "@synnaxlabs/pluto";
import { aether, canvas } from "@synnaxlabs/pluto/ether";
import type { record } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ComponentType, FC } from "react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { findModalButton, renderResourceMenu } from "@/platform/tree/testutil";
import type { ContextMenuProps } from "@/platform/vis/ContextMenu";
import { CaptureStatuses, openSubmenu } from "@/testutil";

const pointerStateZ = z.looseObject({});

class PointerStub extends aether.Leaf<typeof pointerStateZ> {
  static readonly TYPE = canvas.Pointer.TYPE;
  override schema = pointerStateZ;
}

const controllerStateZ = z.looseObject({
  status: z.enum(["acquired", "released"]).optional(),
  needsControlOf: z.number().array().default([]),
  disabled: z.boolean().default(false),
});

const controllerMethodsZ = {
  acquire: z.function({ input: z.tuple([]), output: z.void() }),
  release: z.function({ input: z.tuple([]), output: z.void() }),
};

/**
 * Stubs the control workers of a view that sends commands to the channels. It takes and
 * returns control at once, returns it when the view disables control, and opens no
 * writer.
 */
export const createControlRegistry = (
  ...needsControlOf: number[]
): aether.ComponentRegistry => {
  class ControllerStub
    extends aether.Composite<
      typeof controllerStateZ,
      object,
      aether.Component,
      typeof controllerMethodsZ
    >
    implements aether.HandlersFromSchema<typeof controllerMethodsZ>
  {
    override schema = controllerStateZ;
    override methods = controllerMethodsZ;

    override afterUpdate(): void {
      if (this.state.needsControlOf.length !== needsControlOf.length)
        this.setState((prev) => ({ ...prev, needsControlOf }));
      if (this.state.disabled && this.state.status === "acquired") this.release();
    }

    acquire(): void {
      this.setState((prev) => ({ ...prev, status: "acquired" }));
    }

    release(): void {
      this.setState((prev) => ({ ...prev, status: "released" }));
    }
  }
  return { Controller: ControllerStub, ControlStates: PointerStub };
};

/** The Aether component that {@link inPointer} mounts. */
export const POINTER_REGISTRY: aether.ComponentRegistry = {
  [PointerStub.TYPE]: PointerStub,
};

const BODY = { current: document.body };

/**
 * Puts a component in a pointer scope that covers the page. A visualization measures
 * itself from the canvas that holds it, and most specs have none.
 */
export const inPointer = (Component: ComponentType): ComponentType => {
  const InPointer = () => (
    <Canvas.Pointer container={BODY}>
      <Component />
    </Canvas.Pointer>
  );
  return InPointer;
};

/** @returns the opacity that a person sees the element at. */
export const opacityOf = (el: Element | null): number => {
  let opacity = 1;
  for (; el != null; el = el.parentElement)
    opacity *= Number(getComputedStyle(el).opacity);
  return opacity;
};

type Visualization = record.KeyedNamed<string> & project.Member;

export interface DescribeContextMenuParams<R extends Visualization> {
  /** The namespace of the menu, which names the suite, such as "LinePlot". */
  namespace: string;
  /** What a test title calls the visualization, such as "line plot". */
  noun: string;
  ContextMenu: FC<ContextMenuProps<string, R>>;
  /** Creates a visualization with the name in the project. */
  create: (client: Synnax, project: string, name: string) => Promise<R>;
  retrieve: (client: Synnax, key: string) => Promise<R>;
}

/** Tests the menu that `Vis.createContextMenu` creates for a visualization type. */
export const describeContextMenu = <R extends Visualization>({
  namespace,
  noun,
  ContextMenu,
  create,
  retrieve,
}: DescribeContextMenuParams<R>): void => {
  const client = createTestClient();
  const roles = new RoleClients(client);
  const createProject = async () =>
    await client.projects.create({ name: uniqueName("project") });
  const createIn = async (project: string) =>
    await create(client, project, uniqueName("vis"));
  const createInProject = async () => await createIn((await createProject()).key);
  const findProject = async (name: string): Promise<HTMLElement> => {
    const menu = await openSubmenu("Move to project");
    fireEvent.change(within(menu).getByPlaceholderText("Search projects..."), {
      target: { value: name },
    });
    // Until the search answers, the list can unmount a row of its first page.
    return await waitFor(() => {
      const list = within(menu).getByRole("listbox");
      const [option, ...rest] = within(list).queryAllByRole("option");
      if (option?.textContent?.includes(name) !== true || rest.length > 0)
        throw new Error(`the search for ${name} has not answered`);
      return option;
    });
  };

  describe(`${namespace}.ContextMenu`, () => {
    it(`should act on the ${noun} from its key alone`, async () => {
      const created = await createInProject();
      const onRename = vi.fn();
      await renderResourceMenu(
        <ContextMenu keys={[created.key]} onRename={onRename} />,
        { client },
      );
      fireEvent.click(await screen.findByText("Rename"));
      expect(onRename).toHaveBeenCalledWith(
        expect.objectContaining({ key: created.key }),
      );
      for (const item of [
        "Change handle",
        "Copy",
        "Export",
        "Copy link",
        "Copy as JSON",
        "Delete",
      ])
        expect(screen.getByText(item)).toBeTruthy();
    });

    it(`should delete the ${noun} from the Core after confirmation`, async () => {
      const created = await createInProject();
      await renderResourceMenu(<ContextMenu keys={[created.key]} />, { client });
      fireEvent.click(await screen.findByText("Delete"));
      await screen.findByText(`Are you sure you want to delete ${created.name}?`);
      fireEvent.click(findModalButton("Delete"));
      await waitFor(async () => {
        await expect(retrieve(client, created.key)).rejects.toSatisfy((e) =>
          NotFoundError.matches(e),
        );
      });
    });

    it(`should move the ${noun} to the picked project`, async () => {
      const created = await createInProject();
      const to = await createProject();
      await renderResourceMenu(<ContextMenu keys={[created.key]} />, { client });
      fireEvent.click(await findProject(to.name));
      await waitFor(async () =>
        expect((await retrieve(client, created.key)).project).toBe(to.key),
      );
    });

    it(`should say why the Core refuses to move the ${noun} to a taken name`, async () => {
      const created = await createInProject();
      const to = await createProject();
      await create(client, to.key, created.name);
      let statuses: Status.NotificationSpec[] = [];
      await renderResourceMenu(
        <>
          <ContextMenu keys={[created.key]} />
          <CaptureStatuses onStatuses={(s) => (statuses = s)} />
        </>,
        { client },
      );
      fireEvent.click(await findProject(to.name));
      await waitFor(() =>
        expect(statuses).toEqual([
          expect.objectContaining({
            message: "Failed to move to project",
            description: `A ${noun} named ${created.name} already exists`,
          }),
        ]),
      );
      expect((await retrieve(client, created.key)).project).toBe(created.project);
    });

    it(`should show the project that holds the ${noun} checked and disabled`, async () => {
      const from = await createProject();
      await createProject();
      const created = await createIn(from.key);
      await renderResourceMenu(<ContextMenu keys={[created.key]} />, { client });
      const current = await findProject(from.name);
      expect(current.getAttribute("aria-selected")).toBe("true");
      expect(current.getAttribute("aria-disabled")).toBe("true");
    });

    it("should withhold Rename, Change handle, and Delete from a viewer", async () => {
      const created = await createInProject();
      await renderResourceMenu(
        <ContextMenu keys={[created.key]} onRename={() => {}} />,
        { client: await roles.get("Viewer") },
      );
      expect(await screen.findByText("Copy link")).toBeTruthy();
      expect(screen.queryByText("Rename")).toBeNull();
      expect(screen.queryByText("Change handle")).toBeNull();
      expect(screen.queryByText("Delete")).toBeNull();
    });
  });
};
