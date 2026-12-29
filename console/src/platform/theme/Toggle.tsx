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
import type { ReactElement } from "react";

import { useToggle } from "@/platform/theme/useToggle";

export interface ToggleProps extends Omit<Button.ButtonProps, "onClick" | "children"> {}

/** Icon-only button that flips the color theme opposite the effective one. */
export const Toggle = (props: ToggleProps): ReactElement => {
  const { next, toggle } = useToggle();
  return (
    <Button.Button
      variant="text"
      tooltip={`Switch to ${next} theme`}
      onClick={toggle}
      {...props}
    >
      {next === "light" ? <Icon.LightMode /> : <Icon.DarkMode />}
    </Button.Button>
  );
};
