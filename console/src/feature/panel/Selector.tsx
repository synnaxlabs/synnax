// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/panel/Selector.css";

import { panel, type project, query } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { CSS as PCSS } from "@synnaxlabs/lyra/css";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import {
  Access,
  Color,
  Errors,
  type Flux,
  Mosaic,
  Panel,
  Synnax,
} from "@synnaxlabs/pluto";
import { array, location } from "@synnaxlabs/x";
import { type DragEvent, type ReactElement, useLayoutEffect, useState } from "react";
import { useDispatch } from "react-redux";

import { OPEN_WINDOW_COMMAND } from "@/feature/panel/commands";
import {
  createPillHaulItem,
  isPillHaulItem,
  PILL_HAUL_TYPE,
} from "@/feature/panel/haul";
import { IconPicker, openIconPicker } from "@/feature/panel/IconPicker";
import { useCreate } from "@/feature/panel/useCreate";
import { type Dwell, useDwell } from "@/feature/panel/useDwell";
import {
  type TabOrigin,
  useMoveTab,
  useMoveTabToNewPanel,
} from "@/feature/panel/useMoveTab";
import { useOpenWindow } from "@/feature/panel/useOpenWindow";
import { Appearance } from "@/platform/appearance";
import { ContextMenu as CMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Errors as PlatformErrors } from "@/platform/errors";
import { Handle } from "@/platform/handle";
import { Modals } from "@/platform/modals";
import { View } from "@/platform/view";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

const CONFIRM_DELETE = {
  type: "Panel",
  description:
    "This deletes only the layout, not the components in it. " +
    "This action cannot be undone.",
};

// A view tab, such as Settings or an explorer, opens again from its button or command.
// A draft of only view tabs holds nothing to lose, so it goes with no prompt, as it
// does when its last tab closes.
const isDisposable = ({ owner, root }: panel.Panel): boolean =>
  owner != null && panel.tabs(root).every(({ variant }) => variant === "view");

const ContextMenu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement | null => {
  const ids = panel.resourceID(keys);
  // The owner of a draft can change it with no access on it.
  const owned = Panel.useOwned({ key: keys.length === 1 ? keys[0] : null });
  const canUpdate = Access.useUpdateGranted(ids) || owned;
  const canDelete = Access.useDeleteGranted(ids) || owned;
  const confirm = Modals.useConfirmDelete(CONFIRM_DELETE);
  const dispatch = useDispatch();
  const client = Synnax.use();
  const openWindow = useOpenWindow();
  const selected = Session.Panel.useSelectSelected();
  const openProject = Session.Project.useSelectOptionalSelected();
  const move = Vis.useMove();
  const { update: del } = Panel.useDelete({
    beforeUpdate: async ({
      data,
    }: Flux.BeforeUpdateParams<panel.Key | panel.Key[]>) => {
      const panelKeys = array.toArray(data);
      if (panelKeys.length === 0) return false;
      const panels = panelKeys.map((key) => {
        const cached = client?.panels.watch(key).getCached();
        return query.isLive(cached) ? cached : undefined;
      });
      const disposable = panels.every((pan) => pan != null && isDisposable(pan));
      const items = panels.map((pan) => ({ name: pan?.name ?? "this panel" }));
      if (!disposable && !(await confirm(items))) return false;
      dispatch(Session.Panel.remove({ keys: panelKeys }));
      return data;
    },
  });
  if (keys.length === 0) return null;
  const [key] = keys;
  // A moved panel leaves the open project, so it leaves the session as a deleted one
  // does. A failed move leaves the strip as it was.
  const handleMove = (to: project.Key) =>
    move(
      ({ panels }) => panels.setProjectRequest(keys, to),
      () => dispatch(Session.Panel.remove({ keys })),
    );
  return (
    <CMenu.Menu>
      {canUpdate && keys.length === 1 && (
        <>
          <CMenu.RenameItem onClick={() => Text.edit(PCSS.B(`tab-${key}`))} />
          <Handle.ChangeMenuItem id={panel.resourceID(key)} />
        </>
      )}
      {canUpdate && keys.length === 1 && (
        <Menu.Item itemKey="change-icon" onClick={() => openIconPicker(key)}>
          <Icon.FillColor />
          Change icon
        </Menu.Item>
      )}
      {canUpdate && <Vis.MoveToProject current={openProject} onMove={handleMove} />}
      <Menu.Divider />
      {keys.length === 1 && Session.Runtime.ENGINE === "tauri" && (
        <Menu.Item
          itemKey="open-in-new-window"
          onClick={() => openWindow(key)}
          shortcut={key === selected ? OPEN_WINDOW_COMMAND : undefined}
        >
          <Icon.OpenInNewWindow />
          Open in new window
        </Menu.Item>
      )}
      <Menu.Divider />
      {canDelete && <CMenu.DeleteItem onClick={() => del(keys)} />}
      <Menu.Divider />
      <CMenu.ReloadConsoleItem />
    </CMenu.Menu>
  );
};

const contextMenu = Component.renderProp(ContextMenu);

// Only a tab dragged out of a mosaic can be dropped onto the strip. A pill dragged
// along the strip is a window gesture, resolved over the desktop.
const canDropTab: Haul.CanDrop = ({ items }) =>
  items.length === 1 && Mosaic.isTabDropHaulItem(items[0]);

// The strip has no drop indicators of its own, so a target that accepts a tab has to
// say so itself. The source panel's pill still takes the drag so a dwell can return to
// it, but it shows no highlight because a drop there does nothing.
const useTabDrop = (
  key: panel.Key | undefined,
  onDrop: (origin: TabOrigin) => void,
  onEnter?: () => void,
  enabled: boolean = true,
): Haul.UseDropTargetReturn => {
  const { items } = Haul.useDraggingState();
  const source = Panel.parseTabDragPayload(items[0]?.data)?.panel === key;
  const props = Haul.useDropTarget({
    type: "PanelSelector",
    key,
    canDrop: (props) => enabled && canDropTab(props),
    onDragOver: () => onEnter?.(),
    onDrop: ({ items }: Haul.OnDropProps) => {
      const origin = Panel.parseTabDragPayload(items[0]?.data);
      if (origin == null || origin.panel === key) return [];
      onDrop(origin);
      return items;
    },
  });
  if (!source) return props;
  return { ...props, "data-droppable": undefined, "data-drag-over": undefined };
};

const NAME_CLASS = CSS.BE("panel-selector", "name");
const DRAFT_CLASS = CSS.BE("panel-selector", "draft");
const draftShown = View.textShown(DRAFT_CLASS);

interface DraftTipProps {
  pill: HTMLElement | null;
  name: string;
}

// Mounts when the tooltip opens, so it measures the name at its width of that moment.
const DraftTip = ({ pill, name }: DraftTipProps): ReactElement => {
  const [cut] = useState(() => {
    const label = pill?.querySelector<HTMLElement>(`.${NAME_CLASS}`);
    return label != null && Tooltip.isCut(label);
  });
  return (
    <Flex.Box y gap="tiny">
      {cut && <Text.Text level="small">{name}</Text.Text>}
      <Text.Text level="small" color={cut ? 9 : 11}>
        Draft
      </Text.Text>
    </Flex.Box>
  );
};

interface RefusalProps {
  /** The pill whose new name the Core refused. */
  anchor: HTMLElement;
  message: string;
  onClose: () => void;
}

// A pill has no room for the reason, so it hangs below until the next click or key.
const Refusal = ({ anchor, message, onClose }: RefusalProps): ReactElement => {
  useLayoutEffect(() => {
    const events = ["pointerdown", "keydown"];
    events.forEach((e) => window.addEventListener(e, onClose, true));
    return () => events.forEach((e) => window.removeEventListener(e, onClose, true));
  }, [onClose]);
  return (
    <Tooltip.Frame
      anchor={anchor}
      location={location.BOTTOM_CENTER}
      onAnchorLost={onClose}
    >
      <Text.Text level="small" status="error" role="alert">
        {message}
      </Text.Text>
    </Tooltip.Frame>
  );
};

interface TabProps {
  tabKey: panel.Key;
  dwell: Dwell;
  onAnchorChange: Appearance.SetAnchor;
  /** Whether the pill shows the mark of a resource the user points at. */
  marked: boolean;
}

// A pill whose panel vanished between the list answer and the retrieve
// renders nothing; the by-project subscription evicts the key right after.
const TabFallback = (): null => null;

const Tab = (props: TabProps): ReactElement => (
  <Errors.SuspenseBoundary loading={null} FallbackComponent={TabFallback}>
    <TabContent {...props} />
  </Errors.SuspenseBoundary>
);

const TabContent = ({
  tabKey,
  dwell,
  onAnchorChange,
  marked,
}: TabProps): ReactElement => {
  Panel.useEnsure({ key: tabKey });
  const name = Panel.useName({ key: tabKey });
  const icon = Panel.useIcon({ key: tabKey });
  const resolve = Color.useResolve();
  const ref = Panel.useColor({ key: tabKey });
  const color = resolve(ref);
  const draft = Panel.useDraft({ key: tabKey });
  const canEdit = Panel.useCanEdit({ key: tabKey });
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const [pill, setPill] = useState<HTMLDivElement | null>(null);
  const [refusal, setRefusal] = useState<string | null>(null);
  const handleChange = async (next: string): Promise<boolean> => {
    if (client == null) return false;
    try {
      await client.panels.rename(tabKey, next);
      return true;
    } catch (e) {
      const reason = PlatformErrors.nameRefusal(e);
      if (reason != null) setRefusal(reason);
      else
        addStatus(Status.fromException(e, { name, message: "Failed to rename panel" }));
      return false;
    }
  };
  const { startDrag, onDragEnd } = Haul.useDrag({ type: "PanelSelector" });
  const handleDragStart = (event: DragEvent<HTMLDivElement>) =>
    startDrag({
      event,
      items: [createPillHaulItem(tabKey)],
      preview: <Haul.Copy of={event.currentTarget} />,
      anchor: "grab",
    });
  const moveTab = useMoveTab();
  const handleMove = (origin: TabOrigin) => moveTab(origin, tabKey);
  const handleDwell = () => dwell.enter(tabKey);
  const { onDragLeave, ...dropProps } = useTabDrop(
    tabKey,
    handleMove,
    handleDwell,
    canEdit,
  );
  const handleDragLeave = (e: DragEvent<HTMLElement>) => {
    onDragLeave(e);
    dwell.leave(tabKey);
  };
  const handleRef = (el: HTMLDivElement | null) => {
    setPill(el);
    onAnchorChange(tabKey, el);
  };
  return (
    <>
      <Tabs.Tab
        ref={handleRef}
        className={CSS.cls(CSS.BE("panel-selector", "tab"), draft && CSS.M("draft"))}
        itemKey={tabKey}
        // A full strip hides the badge, also from a screen reader.
        aria-label={draft ? `${name}, Draft` : undefined}
        tooltip={draft ? <DraftTip pill={pill} name={name} /> : undefined}
        hideTooltip={draftShown}
        draggable
        onDragStart={handleDragStart}
        onDragEnd={onDragEnd}
        onDragLeave={handleDragLeave}
        {...dropProps}
      >
        {Appearance.renderIcon({ icon, color, fallback: Icon.Panel })}
        <Text.MaybeEditable
          id={PCSS.B(`tab-${tabKey}`)}
          className={NAME_CLASS}
          value={name}
          overflow="fade"
          onChange={handleChange}
          disabled={!canEdit}
        />
        {draft && <Badge.Badge className={DRAFT_CLASS}>Draft</Badge.Badge>}
        {marked && <span className={CSS.BE("panel-selector", "mark")} />}
      </Tabs.Tab>
      {pill != null && refusal != null && (
        <Refusal anchor={pill} message={refusal} onClose={() => setRefusal(null)} />
      )}
    </>
  );
};

// The create button doubles as a drop target: releasing a tab on it mints a panel to
// hold the tab, the drag twin of the picker's "Create panel" entry.
const CreateButton = (): ReactElement | null => {
  const selected = Session.Panel.useSelectSelected();
  const canCreate = Access.useCreateGranted(panel.TYPE_RESOURCE_ID);
  const handleCreate = useCreate();
  const moveToNewPanel = useMoveTabToNewPanel();
  const dropProps = useTabDrop(undefined, moveToNewPanel);
  if (!canCreate) return null;
  return (
    <Button.Button variant="text" textColor={9} onClick={handleCreate} {...dropProps}>
      <Icon.Add />
      {selected == null && "Create panel"}
    </Button.Button>
  );
};

const Internal = (): ReactElement => {
  const dispatch = useDispatch();
  const selected = Session.Panel.useSelectSelected();
  const ordered = Session.Panel.useSelectOrderedKeys();
  // The mosaic marks the tabs of the selected panel, so its pill needs no mark.
  const marked = Session.Panel.useSelectMarked() ?? null;
  const holding = Session.Panel.useKeysHolding(marked);
  const dwell = useDwell();

  const handleSelect = (key: string) => dispatch(Session.Panel.select({ key }));

  const handleDrop = ({ items, index }: Tabs.SelectorOnDropParams): Haul.Item[] => {
    const pills = items.filter(isPillHaulItem);
    if (pills.length > 0) dispatch(Session.Panel.reorder({ key: pills[0].key, index }));
    return pills;
  };

  const menuProps = Menu.useContextMenu();

  const [anchors, setAnchor] = Appearance.useAnchors();

  return (
    <>
      <Menu.ContextMenu menu={contextMenu} {...menuProps}>
        <Tabs.Frame
          className={CSS.B("panel-selector")}
          value={selected ?? ""}
          onChange={handleSelect}
          x
          align="center"
          empty={false}
          gap="small"
        >
          <Tabs.Selector
            size="medium"
            variant="pill"
            haulType={PILL_HAUL_TYPE}
            onDrop={handleDrop}
            onContextMenu={menuProps.open}
          >
            {ordered.map((key) => (
              <Tab
                key={key}
                tabKey={key}
                dwell={dwell}
                onAnchorChange={setAnchor}
                marked={key !== selected && holding.includes(key)}
              />
            ))}
          </Tabs.Selector>
          <CreateButton />
        </Tabs.Frame>
      </Menu.ContextMenu>
      {Object.entries(anchors).map(([key, anchor]) => (
        <IconPicker key={key} panel={key} anchor={anchor} />
      ))}
    </>
  );
};

// The strip is nav chrome with no room for a diagnostic, and a disconnected
// client throws straight out of the query, so every failure shows no strip.
const SelectorFallback = (): null => null;

export const Selector = (): ReactElement => (
  <Errors.SuspenseBoundary FallbackComponent={SelectorFallback}>
    <Internal />
  </Errors.SuspenseBoundary>
);
