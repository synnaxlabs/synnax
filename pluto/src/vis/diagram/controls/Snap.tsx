// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { TOGGLE_SNAP_COMMAND } from "@/vis/diagram/Commands";
import { useContext } from "@/vis/diagram/Context";
import { snap } from "@/vis/diagram/snap";

export interface ToggleSnapProps extends Omit<
  Button.ToggleProps,
  "value" | "onChange" | "children"
> {}

/** Turns snapping on or off. Renders nothing when the diagram does not snap. */
export const ToggleSnap = (props: ToggleSnapProps): ReactElement | null => {
  const { snap: state, onSnapChange } = useContext();
  if (state == null) return null;
  return (
    <Button.Toggle
      tooltipLocation={location.BOTTOM_LEFT}
      size="small"
      tooltip={
        <Shortcut.Text command={TOGGLE_SNAP_COMMAND} level="small">
          {`Turn snapping ${state.disabled ? "on" : "off"}`}
        </Shortcut.Text>
      }
      aria-label="Snap"
      {...props}
      value={!state.disabled}
      onChange={(on) => onSnapChange({ ...state, disabled: !on })}
    >
      <Icon.Snap />
    </Button.Toggle>
  );
};

interface Mode {
  icon: ReactElement;
  label: string;
  description: string;
}

const MODES: Record<snap.Mode, Mode> = {
  box: {
    icon: <Icon.Corner />,
    label: "Box",
    description: "Snap the top left corner of the symbol",
  },
  handles: {
    icon: <Icon.Handles />,
    label: "Handles",
    description: "Snap the handles of the symbol",
  },
  partner: {
    icon: <Icon.Connect />,
    label: "Partner",
    description: "Snap the handles, and line up with a connected handle first",
  },
};

const ModeMenu = (): ReactElement | null => {
  const { snap: state, onSnapChange } = useContext();
  const { close } = Dialog.useContext();
  if (state == null) return null;
  const handleChange = (key: string): void => {
    onSnapChange({ ...state, mode: snap.modeZ.parse(key) });
    close();
  };
  return (
    <Menu.Menu level="small" gap="small" value={state.mode} onChange={handleChange}>
      {snap.modeZ.options.map((key) => (
        <Menu.Item
          key={key}
          itemKey={key}
          tooltip={MODES[key].description}
          tooltipLocation="left"
        >
          {MODES[key].icon}
          {MODES[key].label}
        </Menu.Item>
      ))}
    </Menu.Menu>
  );
};

export interface SnapModeProps extends Pick<
  Dialog.FrameProps,
  "visible" | "onVisibleChange" | "className"
> {}

/**
 * The snap mode, as a button that shows the icon of the current mode and opens the
 * modes. Renders nothing while snapping is off, so place it before {@link ToggleSnap}
 * to keep the toggle in place.
 */
export const SnapMode = (props: SnapModeProps): ReactElement | null => {
  const { snap: state } = useContext();
  if (state == null || state.disabled) return null;
  const { icon, label } = MODES[state.mode];
  return (
    <Dialog.Frame pack {...props}>
      <Dialog.Trigger
        hideCaret
        size="small"
        tooltip={`Snap mode: ${label}`}
        tooltipLocation={location.BOTTOM_LEFT}
        aria-label="Snap mode"
      >
        {icon}
      </Dialog.Trigger>
      <Menu.Dialog aria-label="Snap mode">
        <ModeMenu />
      </Menu.Dialog>
    </Dialog.Frame>
  );
};
