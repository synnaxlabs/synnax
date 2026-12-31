// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type group,
  NotFoundError,
  type panel,
  type project,
  type resource,
  type Synnax,
} from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import type { Icon } from "@synnaxlabs/lyra/icon";
import type { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, type Flux, Panel, Synnax as PSynnax } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";
import { type FC, lazy, type LazyExoticComponent, type ReactElement } from "react";
import { useStore } from "react-redux";

import { NameLine } from "@/platform/panel/Names";
import { useFocusedResource } from "@/platform/panel/useFocusedResource";
import type { Session } from "@/session";

export interface TabNameProps extends Pick<
  Text.TextProps,
  "level" | "weight" | "color"
> {
  /** Whether the render site permits renaming the tab in place. Defaults to true. */
  allowRename?: boolean;
}
export interface TabName extends FC<TabNameProps> {}
export interface TabIcon extends Icon.FC {}
export interface Toolbar extends FC<record.Empty> {}
export interface Content extends FC<record.Empty> {}

export interface RestoreParams {
  client: Synnax;
  resource: resource.ID;
}

export interface RetrieveProjectParams {
  client: Synnax;
  /** The key of the resource that the tab shows. */
  key: string;
}

export interface ResourceGuardProps {
  /** Rendered in place of children while the tab's resource is deleted. */
  FallbackComponent: FC<Flux.Tombstone>;
  children: ReactElement;
}

export interface Guard extends FC<ResourceGuardProps> {}

/** An entry of the shortcut sheet for a mouse gesture of a tab. */
export interface GestureEntry {
  key: string;
  name: string;
  bindings: Shortcut.Binding[];
}

export interface GesturesParams {
  state: Session.State;
  client: Synnax;
  /** The key of the resource that the tab shows. */
  key: string;
}

export interface Tab {
  /** What the tab shows, such as "Schematic". It names the keys of the tab. */
  title: string;
  Content: Content | LazyExoticComponent<Content>;
  Name: TabName;
  /** Represents the tab as a glyph alone, e.g. on the bottom toolbar button.
   * Rendered inside the tab's panel and tab scope. */
  Icon: TabIcon;
  /** Key of the pickable icon that a panel created to hold the tab takes. */
  iconKey?: string;
  Toolbar?: Toolbar | LazyExoticComponent<Toolbar>;
  /**
   * Re-creates the tab's deleted resource from the corpse held by the client's
   * cache. Corpses keep their original keys, so restoring re-registers the
   * document under the same key and every reference to it works again. Absent for
   * types that cannot be restored; their tombstones offer Close only.
   */
  restore?: (params: RestoreParams) => Promise<void>;
  /**
   * Retrieves the project that holds the tab's resource, or undefined when the
   * resource is global. Absent for types that no project holds.
   */
  retrieveProject?: (params: RetrieveProjectParams) => Promise<project.Key | undefined>;
  /**
   * Renders the fallback in place of children while the tab's resource is deleted.
   * Absent for view tabs, which address no resource of their own.
   */
  Guard?: Guard;
  /**
   * Lists the mouse gestures of the tab in its current mode, such as the drag that pans
   * a plot. Absent for types that take none.
   */
  gestures?: (params: GesturesParams) => GestureEntry[];
}

export interface Tabs extends Record<string, Tab> {}

/** A lazy component whose module can load before it first renders. */
export interface LazyComponent<
  P extends object = record.Empty,
  C extends FC<P> = FC<P>,
> extends LazyExoticComponent<FC<P>> {
  /** Loads the component. The module loads only once. */
  load: () => Promise<C>;
  /** Loads the module ahead of the first render. The module loads only once. */
  preload: () => Promise<void>;
}

/**
 * Returns a component that loads the export `name` of `load`'s module on first render,
 * keeping that module out of the startup bundle. Tabs render it inside a Suspense
 * boundary.
 */
export const lazyComponent = <
  K extends string,
  P extends object = record.Empty,
  C extends FC<P> = FC<P>,
>(
  load: () => Promise<Record<K, C & FC<P>>>,
  name: K,
): LazyComponent<P, C> => {
  let loaded: Promise<C> | undefined;
  const loadComponent = async (): Promise<C> => {
    loaded ??= load().then((module) => module[name]);
    return await loaded;
  };
  return Object.assign(
    lazy<FC<P>>(async () => ({ default: await loadComponent() })),
    {
      load: loadComponent,
      preload: async () => {
        await loadComponent();
      },
    },
  );
};

const [RendererContext, useRendererContext] = context.create<Tabs>({
  defaultValue: {},
  displayName: "Tabs.RendererContext",
});

export { RendererContext };

// useTab resolves the registered Tab for the active tab's type, sourced from the
// surrounding panel scope. Throws when no renderer is registered for the type.
export const useTab = (): Tab => {
  const type = Panel.useTabType({});
  const renderer = useRendererContext()[type];
  if (renderer == null) throw new NotFoundError(`no renderer for tab type ${type}`);
  return renderer;
};

/** Returns a function giving {@link Tab.retrieveProject} registered for a type. */
export const useGetRetrieveProject = (): ((
  type: resource.Type,
) => Tab["retrieveProject"]) => {
  const tabs = useRendererContext();
  return (type) => tabs[type]?.retrieveProject;
};

/** Returns a function giving the {@link Tab.iconKey} registered for a tab's type. */
export const useGetIconKey = (): ((tab: panel.Tab) => string | undefined) => {
  const tabs = useRendererContext();
  return (tab) =>
    tabs[tab.variant === "resource" ? tab.resource.type : tab.type]?.iconKey;
};

/**
 * @returns a getter for the mouse gestures of the focused tab of the selected panel, in
 * the tab's mode at the moment of the call.
 */
export const useGetFocusedGestures = (): (() => GestureEntry[]) => {
  const tabs = useRendererContext();
  const client = PSynnax.use();
  const store = useStore<Session.State>();
  const focused = useFocusedResource();
  return () => {
    if (focused == null || client == null) return [];
    const { gestures } = tabs[focused.type] ?? {};
    return gestures?.({ state: store.getState(), client, key: focused.key }) ?? [];
  };
};

export interface TombstoneService {
  useTombstone: (query: { key: string }) => Flux.Tombstone | null;
}

/** Builds a {@link Guard} that reads a domain's tombstone for the tab's resource. */
export const createGuard = ({ useTombstone }: TombstoneService): Guard => {
  const Guard: Guard = ({ FallbackComponent, children }) => {
    const { key } = Panel.useTabResource();
    const tombstone = useTombstone({ key });
    if (tombstone == null) return children;
    return <FallbackComponent {...tombstone} />;
  };
  return Guard;
};

/**
 * Renders children while the tab's resource exists and the fallback while it has
 * been deleted, swapping back on its own once the resource returns. A tab type
 * addressing no resource of its own always renders children.
 */
export const ResourceGuard = ({
  FallbackComponent,
  children,
}: ResourceGuardProps): ReactElement => {
  const { Guard } = useTab();
  if (Guard == null) return children;
  return <Guard FallbackComponent={FallbackComponent}>{children}</Guard>;
};

export interface CreateStaticTabNameParams {
  name: string;
  icon: Icon.ReactElement;
}

export const createStaticTabName = ({
  icon,
  name,
}: CreateStaticTabNameParams): TabName => {
  const Name: TabName = ({ level, weight, color }) => (
    <>
      {icon}
      <Text.Text overflow="fade" level={level} weight={weight} color={color}>
        {name}
      </Text.Text>
    </>
  );
  return Name;
};

/** tabNameID returns the DOM id of a tab's editable name, the target of Text.edit. */
export const tabNameID = (tabKey: string): string => `tab-name-${tabKey}`;

/**
 * editTabName starts an in-place edit of the tab's name. Tabs with static names carry
 * no id, so editing one is a no-op.
 */
export const editTabName = (tabKey: string): void => {
  const id = tabNameID(tabKey);
  if (document.getElementById(id) == null) return;
  Text.edit(id);
};

export interface EditableTabNameService {
  useEnsure: (args: { key: string }) => void;
  useName: (args: { key: string }) => string;
  useRename: () => {
    /** Renames the resource. A false resolve shows the old name again. */
    update: (args: { key: string; name: string }) => void | Promise<boolean>;
  };
  /** Returns the folder that holds the resource, or undefined for one at the top. */
  useGroup?: (key: string) => group.Key | null | undefined;
  /** Whether the resource keeps its name whatever the user's access. */
  useIsNameFixed?: (args: { key: string }) => boolean;
}

const notFixed = (): boolean => false;

const noGroup = (): undefined => undefined;

export const createEditableTabName = (
  {
    useEnsure,
    useName,
    useRename,
    useGroup = noGroup,
    useIsNameFixed = notFixed,
  }: EditableTabNameService,
  icon: Icon.ReactElement,
): TabName => {
  const Name: TabName = ({ allowRename = true, ...rest }) => {
    const tabKey = Panel.useTabKey();
    const resource = Panel.useTabResource();
    const { key } = resource;
    useEnsure({ key });
    const name = useName({ key });
    const { update } = useRename();
    const canUpdate = Access.useUpdateGranted(resource);
    const canRename = !useIsNameFixed({ key }) && canUpdate;
    const group = useGroup(key);
    return (
      <>
        {icon}
        <NameLine name={name} group={group}>
          <Text.MaybeEditable
            id={tabNameID(tabKey)}
            value={name}
            overflow="fade"
            disabled={!allowRename || !canRename}
            onChange={(name) => update({ key, name })}
            {...rest}
          />
        </NameLine>
      </>
    );
  };
  return Name;
};
