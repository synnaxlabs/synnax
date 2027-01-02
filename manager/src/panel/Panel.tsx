// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/panel/Panel.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useCombinedRefs, useResize } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { isMoveKey, moveIndex } from "@synnaxlabs/lyra/util";
import { box } from "@synnaxlabs/x";
import {
  Fragment,
  type KeyboardEvent,
  type ReactElement,
  useEffect,
  useRef,
} from "react";

import { Action } from "@/action";
import { Activity } from "@/activity";
import { Change } from "@/change";
import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Reveal } from "@/reveal";

const Processes = (): ReactElement => (
  <>
    {Core.listProcesses(Native.useCore()).map(({ key, progress, failure }) =>
      progress != null ? (
        <Change.Progress
          key={key}
          className={CSS.BE("panel", "progress")}
          {...progress}
        />
      ) : (
        <Status.Summary
          key={key}
          level="small"
          variant="error"
          message={failure}
          center={false}
          overflow="fade"
        />
      ),
    )}
  </>
);

const Header = (): ReactElement => {
  const core = Native.useCore();
  const { variant, title, reason, detail } = Core.describe(core);
  const { condition, state } = core;
  const address = state?.addresses.at(0);
  return (
    <Flex.Box y gap="small" className={CSS.BE("panel", "body")}>
      <Flex.Box x align="center" justify="between" gap="medium">
        <Text.Text weight={500} color={11} overflow="fade">
          {Core.formatName(state)}
        </Text.Text>
        <Status.Summary
          variant={variant}
          message={title}
          className={CSS.BE("panel", "state")}
        />
      </Flex.Box>
      {condition === "running" && state != null && address != null && (
        <Reveal.Frame className={CSS.BE("panel", "line")}>
          <Flex.Box x align="center" gap="small" className={CSS.BE("panel", "address")}>
            <Text.Text level="small" color={9} overflow="fade">
              {Core.formatAddress(address)}
            </Text.Text>
            <Reveal.Tools>
              <Button.Copy
                variant="text"
                size="tiny"
                textColor={8}
                text={Core.formatAddress(address)}
                tooltip="Copy address"
              />
            </Reveal.Tools>
          </Flex.Box>
          <Telem.Text.TimeSpanSince level="small" color={9} format="semantic">
            {state.started}
          </Telem.Text.TimeSpanSince>
        </Reveal.Frame>
      )}
      {reason.length > 0 && (
        <Text.Text
          level="small"
          overflow="fade"
          color={variant === "error" ? undefined : 9}
          status={variant === "error" ? "error" : undefined}
        >
          {reason}
        </Text.Text>
      )}
      {Core.isDiskFull(core) && (
        <Status.Description level="small" color={9} overflow="wrap">
          {detail}
        </Status.Description>
      )}
      <Processes />
      <Change.Failure hideError center={false} overflow="fade" />
    </Flex.Box>
  );
};

const ICONS: Partial<Record<Core.ActionKey, ReactElement>> = {
  start: <Icon.Play />,
  console: <Icon.Browser />,
  update: <Icon.Download />,
  cancel_update: <Icon.Time />,
  restart: <Icon.Refresh />,
  stop: <Icon.Stop />,
  check: <Icon.Refresh />,
  window: <Icon.OpenInNewWindow />,
  hide: <Icon.Hidden />,
};

const MODIFIERS: Partial<Record<Core.ActionKey, string>> = {
  update: "update",
  cancel_update: "update",
  stop: "stop",
};

interface ActionProps {
  action: Core.Action;
  onPick: (key: Core.ActionKey) => void;
}

const MainAction = ({ action, onPick }: ActionProps): ReactElement => {
  const core = Native.useCore();
  const { key, label, disabled, change } = action;
  // The cause of a failure, or a hold, is there to read before another start.
  const quiet = key === "retry" || core.condition === "held";
  return (
    <Button.Button
      role="menuitem"
      size="small"
      grow
      justify="center"
      variant={quiet ? "outlined" : "filled"}
      disabled={disabled}
      onClick={() => onPick(key)}
    >
      {change != null && Core.needsAdministrator(change, core) && <Change.Shield />}
      {ICONS[key]}
      {label}
    </Button.Button>
  );
};

const Item = ({ action, onPick }: ActionProps): ReactElement => {
  const core = Native.useCore();
  const { key, label, note, disabled, change } = action;
  const modifier = MODIFIERS[key];
  const shield = change != null && Core.needsAdministrator(change, core);
  return (
    <Menu.Item
      itemKey={key}
      disabled={disabled}
      className={CSS.cls(
        note != null && CSS.BE("panel", "noted"),
        modifier != null && CSS.BE("panel", modifier),
      )}
      onClick={() => onPick(key)}
    >
      {ICONS[key]}
      <span className={CSS.BE("panel", "label")}>
        {label}
        {note != null && (
          <Text.Text el="span" level="small" color={9}>
            {note}
          </Text.Text>
        )}
      </span>
      {shield && <Change.Shield />}
    </Menu.Item>
  );
};

/** What a click on the icon opens on Windows: the state of the Core and its actions. */
export const Panel = (): ReactElement => {
  const { closePanel, resizePanel } = Native.useBridge();
  const core = Native.useCore();
  const { title } = Core.describe(core);
  const { condition, state } = core;
  const { main, groups } = Core.listActions(core);
  const pick = Action.usePick();
  Action.useFailureAlert();

  // A dialog, a window, or a question of Windows would open behind the panel.
  const handlePick = (key: Core.ActionKey): void => {
    closePanel();
    pick(key);
  };

  const ref = useRef<HTMLDivElement>(null);
  const resizeRef = useResize<HTMLDivElement>((b) => resizePanel(box.height(b)));
  const combinedRef = useCombinedRefs(ref, resizeRef);

  // The page stays while the panel is closed. Each time that it opens, the keys go to
  // the menu, with no item in focus until an arrow key.
  useEffect(() => {
    const handleOpen = (): void => ref.current?.focus();
    handleOpen();
    window.addEventListener("focus", handleOpen);
    return () => window.removeEventListener("focus", handleOpen);
  }, []);

  const handleKeyDown = (e: KeyboardEvent): void => {
    if (e.key === "Escape") return closePanel();
    if (!isMoveKey(e.key)) return;
    e.preventDefault();
    const items = [
      ...(ref.current?.querySelectorAll<HTMLElement>("[role=menuitem]") ?? []),
    ];
    const at = items.findIndex((item) => item === document.activeElement);
    const next = moveIndex(e.key, at, items.length, e.repeat);
    if (next != null) items[next]?.focus();
  };

  return (
    <div
      ref={combinedRef}
      role="menu"
      tabIndex={-1}
      aria-label={`Synnax Core Manager: ${title}`}
      className={CSS.B("panel")}
      onKeyDown={handleKeyDown}
    >
      <Header />
      {main.length > 0 && (
        <Flex.Box x gap="small" className={CSS.BE("panel", "actions")}>
          {main.map((action) => (
            <MainAction key={action.key} action={action} onPick={handlePick} />
          ))}
        </Flex.Box>
      )}
      <Menu.Menu>
        {condition === "running" && state != null && (
          <>
            <Menu.Divider />
            <Activity.List
              activities={state.activities}
              diskFull={Core.isDiskFull(core)}
              className={CSS.BE("panel", "activities")}
            />
          </>
        )}
        {groups.map((group) => (
          <Fragment key={group[0].key}>
            <Menu.Divider />
            {group.map((action) => (
              <Item key={action.key} action={action} onPick={handlePick} />
            ))}
          </Fragment>
        ))}
      </Menu.Menu>
    </div>
  );
};
