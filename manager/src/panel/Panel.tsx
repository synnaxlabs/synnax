// Copyright 2026 Synnax Labs, Inc.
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
import { type KeyboardEvent, type ReactElement, useRef } from "react";

import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";

/** What a click on the icon opens: the state of the Core, and what to do with it. */
export const Panel = (): ReactElement => {
  const { closePanel, openWindow, resizePanel } = Native.useBridge();
  const core = Native.useCore();
  const { variant, title, reason } = Core.describe(core);
  const { host, condition, state } = core;
  const running = condition === "running" && state != null;
  const address = state?.addresses.at(0)?.host;

  const ref = useRef<HTMLDivElement>(null);
  const resizeRef = useResize<HTMLDivElement>((b) => void resizePanel(box.height(b)));
  const combinedRef = useCombinedRefs(ref, resizeRef);

  const handleKeyDown = (e: KeyboardEvent): void => {
    if (e.key === "Escape") return void closePanel();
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
      className={CSS.B("panel")}
      onKeyDown={handleKeyDown}
    >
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
        {running ? (
          <Flex.Box x align="center" justify="between" gap="medium">
            {address != null && (
              <Flex.Box x align="center" gap="small">
                <Text.Text level="small" color={9}>
                  {address}
                </Text.Text>
                <Button.Copy
                  variant="text"
                  size="tiny"
                  textColor={8}
                  text={address}
                  tooltip="Copy address"
                />
              </Flex.Box>
            )}
            <Telem.Text.TimeSpanSince level="small" color={9} format="semantic">
              {state.started}
            </Telem.Text.TimeSpanSince>
          </Flex.Box>
        ) : (
          <Text.Text
            level="small"
            color={variant === "error" ? undefined : 9}
            status={variant === "error" ? "error" : undefined}
          >
            {reason}
          </Text.Text>
        )}
      </Flex.Box>
      <Menu.Menu>
        {running && (
          <>
            <Menu.Divider />
            {state.activities.map(({ type, name }) => (
              <Text.Text
                key={`${type}:${name}`}
                color={10}
                gap="medium"
                className={CSS.BE("panel", "activity")}
              >
                <Icon.Database />
                <Text.Text el="span" color={10} overflow="fade" grow>
                  {name}
                </Text.Text>
              </Text.Text>
            ))}
            {state.activities.length === 0 && (
              <Text.Text color={9} gap="medium" className={CSS.BE("panel", "activity")}>
                <Icon.DatabaseOff />
                Nothing recording
              </Text.Text>
            )}
          </>
        )}
        <Menu.Divider />
        <Menu.Item itemKey="window" onClick={() => void openWindow()}>
          <Icon.OpenInNewWindow />
          Open Synnax Core
        </Menu.Item>
      </Menu.Menu>
    </div>
  );
};
