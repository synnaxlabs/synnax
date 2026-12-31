// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Synnax } from "@synnaxlabs/pluto";
import {
  type ComponentType,
  type PropsWithChildren,
  type ReactNode,
  useState,
} from "react";

import { Splash } from "@/feature/project/Splash";
import { Session } from "@/session";

/** Props of the Settings view that the splash opens. */
export interface SettingsProps {
  /** Returns to the splash. */
  onBack: () => void;
  /** The badge that the splash shows. */
  badge?: ReactNode;
}

/**
 * Holds whether Settings shows in place of the splash. It outlives the guard's
 * remounts. Selecting a project or a new session closes it, so the next splash lists
 * the projects.
 * @param initial - Whether Settings shows at first.
 */
export const useSettingsOpen = (
  initial: boolean | (() => boolean) = false,
): [boolean, (open: boolean) => void] => {
  const [open, setOpen] = useState(initial);
  const selected = Session.Project.useSelectIsAnySelected();
  const client = Synnax.use();
  const [session, setSession] = useState(client);
  if (session !== client) {
    setSession(client);
    if (session != null) setOpen(false);
  }
  if (selected && open) setOpen(false);
  return [open, setOpen];
};

type SettingsControlProps =
  | { Settings?: undefined; settingsOpen?: undefined; onSettingsOpenChange?: undefined }
  | {
      /** Shown in place of the splash when the user opens Settings from it. */
      Settings: ComponentType<SettingsProps>;
      /** Whether Settings shows, from {@link useSettingsOpen}. */
      settingsOpen: boolean;
      onSettingsOpenChange: (open: boolean) => void;
    };

type UnselectedProps = SettingsControlProps & {
  /** The logged-in user and the Core, in the corner of the splash and of Settings. */
  badge?: ReactNode;
};

export type GuardProps = PropsWithChildren & UnselectedProps;

const Unselected = ({ badge, ...props }: UnselectedProps): ReactNode => {
  if (props.Settings == null) return <Splash badge={badge} />;
  const { Settings, settingsOpen, onSettingsOpenChange } = props;
  if (settingsOpen)
    return <Settings onBack={() => onSettingsOpenChange(false)} badge={badge} />;
  const gear = (
    <Button.Button
      onClick={() => onSettingsOpenChange(true)}
      variant="text"
      size="medium"
      textColor={9}
      tooltip="Settings"
      aria-label="Settings"
    >
      <Icon.Settings />
    </Button.Button>
  );
  return <Splash actions={gear} badge={badge} />;
};

export const Guard = ({ children, ...rest }: GuardProps): ReactNode => {
  const selected = Session.Project.useSelectIsAnySelected();
  if (selected) return children;
  return <Unselected {...rest} />;
};
