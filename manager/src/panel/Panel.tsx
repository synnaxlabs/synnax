// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/panel/Panel.css";

import { installation } from "@synnaxlabs/client/installation/internal";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useCombinedRefs, useResize } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Progress } from "@synnaxlabs/lyra/progress";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { isMoveKey, moveIndex } from "@synnaxlabs/lyra/util";
import { box } from "@synnaxlabs/x";
import { type KeyboardEvent, type ReactElement, useEffect, useRef } from "react";

import { Activity } from "@/activity";
import { Change } from "@/change";
import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";

const Update = (): ReactElement | null => {
  const { condition, update } = Native.useCore();
  if (update?.phase === "failed")
    return (
      <Status.Summary
        level="small"
        variant="error"
        message={installation.describeUpdateFailure(update)}
        center={false}
        overflow="fade"
      />
    );
  if (condition !== "updating" || update == null) return null;
  const { value, label } = installation.measureUpdate(update);
  return (
    <Flex.Box y gap="medium" className={CSS.BE("panel", "progress")}>
      <Progress.Progress value={value} aria-label={label} />
      <Text.Text level="small" color={9}>
        {label}
      </Text.Text>
    </Flex.Box>
  );
};

const Header = (): ReactElement => {
  const core = Native.useCore();
  const { variant, title, reason, detail } = Core.describe(core);
  const { host, condition, state } = core;
  const address = state?.addresses.at(0);
  return (
    <Flex.Box y gap="small" className={CSS.BE("panel", "body")}>
      <Flex.Box x align="center" justify="between" gap="medium">
        <Text.Text weight={500} color={10} overflow="fade">
          {host}
        </Text.Text>
        <Status.Summary
          variant={variant}
          message={title}
          className={CSS.BE("panel", "state")}
        />
      </Flex.Box>
      {condition === "running" && state != null && address != null && (
        <Flex.Box x align="center" justify="between" gap="medium">
          <Flex.Box x align="center" gap="small" className={CSS.BE("panel", "address")}>
            <Text.Text level="small" color={9} overflow="fade">
              {Core.formatAddress(address)}
            </Text.Text>
            <Button.Copy
              variant="text"
              size="tiny"
              textColor={8}
              text={Core.formatAddress(address)}
              tooltip="Copy address"
            />
          </Flex.Box>
          <Telem.Text.TimeSpanSince level="small" color={9} format="semantic">
            {state.started}
          </Telem.Text.TimeSpanSince>
        </Flex.Box>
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
      <Update />
      <Change.Failure hideError center={false} overflow="fade" />
    </Flex.Box>
  );
};

/** What a person most likely wants now. Empty when the Core needs nothing. */
const Actions = (): ReactElement | null => {
  const { closePanel, openConsole, openWindow } = Native.useBridge();
  const core = Native.useCore();
  const { condition } = core;
  const buttonProps = {
    role: "menuitem",
    size: "small",
    grow: true,
    justify: "center",
  } as const;
  switch (condition) {
    case "running":
      if (!Core.isSetupLeft(core)) return null;
      return (
        <Flex.Box x className={CSS.BE("panel", "actions")}>
          <Button.Button
            {...buttonProps}
            variant="filled"
            onClick={() => {
              closePanel();
              openWindow();
            }}
          >
            Finish setup
          </Button.Button>
        </Flex.Box>
      );
    case "starting":
    case "stopping":
    case "updating":
      return null;
    case "held":
    case "stopped":
    case "crashed":
      return (
        <Flex.Box x className={CSS.BE("panel", "actions")}>
          <Change.Button
            {...buttonProps}
            change={{ type: "start" }}
            variant={condition === "held" ? "outlined" : "filled"}
          >
            <Icon.Play />
            Start Core
          </Change.Button>
        </Flex.Box>
      );
    case "failed":
      return (
        <Flex.Box x gap="small" className={CSS.BE("panel", "actions")}>
          <Change.Button {...buttonProps} change={{ type: "start" }}>
            Try again
          </Change.Button>
          <Button.Button
            {...buttonProps}
            variant="filled"
            onClick={() => {
              closePanel();
              openWindow();
            }}
          >
            See how to fix it
          </Button.Button>
        </Flex.Box>
      );
    case "unknown":
      return (
        <Flex.Box x className={CSS.BE("panel", "actions")}>
          <Button.Button
            {...buttonProps}
            variant="filled"
            onClick={() => {
              closePanel();
              openConsole();
            }}
          >
            <Icon.Browser />
            Open Console
          </Button.Button>
        </Flex.Box>
      );
  }
};

/** What a click on the icon opens: the state of the Core, and what to do with it. */
export const Panel = (): ReactElement => {
  const {
    platform,
    change,
    check,
    closePanel,
    hideIcon,
    openConsole,
    openWindow,
    resizePanel,
  } = Native.useBridge();
  const core = Native.useCore();
  const { title } = Core.describe(core);
  const { condition, state, latest, update } = core;
  const running = condition === "running";
  const waiting = Core.isWaiting(core);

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
      aria-label={`Synnax Core: ${title}`}
      className={CSS.cls(CSS.B("panel"), CSS.BM("panel", platform))}
      onKeyDown={handleKeyDown}
    >
      <Header />
      <Actions />
      <Menu.Menu onChange={closePanel}>
        {running && (
          <>
            {state != null && (
              <>
                <Menu.Divider />
                <Activity.List
                  activities={state.activities}
                  diskFull={Core.isDiskFull(core)}
                  className={CSS.BE("panel", "activities")}
                />
              </>
            )}
            <Menu.Divider />
            <Menu.Item itemKey="console" onClick={openConsole}>
              <Icon.Browser />
              Open Console
            </Menu.Item>
            {Core.isUpdateWaiting(core) ? (
              <Menu.Item
                itemKey="cancel_update"
                disabled={waiting}
                className={CSS.BE("panel", "update")}
                onClick={() => change({ type: "cancel_update" })}
              >
                <Icon.Time />
                Cancel update to {update?.to}
                <span className={CSS.BE("panel", "end")}>
                  <Text.Text el="span" level="small" color={9}>
                    Waiting
                  </Text.Text>
                  <Change.Lock />
                </span>
              </Menu.Item>
            ) : (
              Core.canAsk("update", core) && (
                <Menu.Item
                  itemKey="update"
                  disabled={waiting}
                  className={CSS.BE("panel", "update")}
                  onClick={() => openWindow("update")}
                >
                  <Icon.Download />
                  Update to {latest}…
                </Menu.Item>
              )
            )}
            <Menu.Divider />
            <Menu.Item
              itemKey="restart"
              disabled={waiting}
              onClick={() => openWindow("restart")}
            >
              <Icon.Refresh />
              Restart Core…
              <span className={CSS.BE("panel", "end")}>
                <Change.Lock />
              </span>
            </Menu.Item>
            <Menu.Item
              itemKey="stop"
              disabled={waiting}
              className={CSS.BE("panel", "stop")}
              onClick={() => openWindow("stop")}
            >
              <Icon.Stop />
              Stop Core…
              <span className={CSS.BE("panel", "end")}>
                <Change.Lock />
              </span>
            </Menu.Item>
          </>
        )}
        {condition === "unknown" && (
          <>
            <Menu.Divider />
            <Menu.Item itemKey="check" onClick={check}>
              <Icon.Refresh />
              Check again
            </Menu.Item>
          </>
        )}
        <Menu.Divider />
        <Menu.Item itemKey="window" onClick={() => openWindow()}>
          <Icon.OpenInNewWindow />
          Open Core Manager
        </Menu.Item>
        <Menu.Item itemKey="hide" onClick={hideIcon}>
          <Icon.Hidden />
          Hide this icon
          {running && (
            <Text.Text
              el="span"
              level="small"
              color={9}
              className={CSS.BE("panel", "end")}
            >
              Core keeps running
            </Text.Text>
          )}
        </Menu.Item>
      </Menu.Menu>
    </div>
  );
};
