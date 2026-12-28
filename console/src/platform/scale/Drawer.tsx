// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/scale/Drawer.css";

import type { scale } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Caret } from "@synnaxlabs/lyra/caret";
import { Form } from "@synnaxlabs/lyra/form";
import { Text } from "@synnaxlabs/lyra/text";
import { scrollBehavior } from "@synnaxlabs/lyra/util";
import { Scale } from "@synnaxlabs/pluto";
import type { deep } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useRef } from "react";

import { CSS } from "@/platform/css";
import { type Channel, keysOf } from "@/platform/scale/keysOf";
import { Section, type SectionProps } from "@/platform/scale/Section";

export interface ToggleProps {
  /** The scale of the channel. */
  path: deep.Target<scale.Key | undefined>;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** Names the scale of a channel in a table of channels, and opens its Drawer. */
export const Toggle = ({ path, open, onOpenChange }: ToggleProps): ReactElement => {
  const picked = Form.useFieldValue(path, { optional: true }) ?? undefined;
  const { data, variant } = Scale.useResult(picked == null ? null : { key: picked });
  const missing = picked != null && variant === "error";
  let name = data?.name ?? "";
  if (picked == null) name = "No scale";
  else if (missing) name = "Scale not found";
  return (
    <Button.Button
      variant="text"
      full="x"
      justify="between"
      aria-label={`Scaling: ${name}`}
      aria-expanded={open}
      onClick={() => onOpenChange(!open)}
    >
      <Text.Text
        el="span"
        overflow="fade"
        color={picked == null ? 8 : undefined}
        status={missing ? "error" : undefined}
      >
        {name}
      </Text.Text>
      <Caret.Animated enabled={open} enabledLoc="bottom" disabledLoc="left" />
    </Button.Button>
  );
};

export interface DrawerProps extends Omit<SectionProps, "scales"> {
  /** Every channel of the task. */
  channels: deep.Target<Channel[]>;
}

/** The scaling of a channel, under its item in a table of channels. */
export const Drawer = ({ channels, ...rest }: DrawerProps): ReactElement => {
  const scales = keysOf(Form.useFieldValue(channels));
  const ref = useRef<HTMLDivElement>(null);
  // In a narrow window the button that opens the drawer can be past its right edge.
  useEffect(() => {
    ref.current?.scrollIntoView({
      block: "nearest",
      inline: "nearest",
      behavior: scrollBehavior(),
    });
  }, []);
  return (
    // A right click in the fields keeps the browser's menu, not the menu of the item.
    <div
      ref={ref}
      role="region"
      aria-label={`Scaling of ${rest.defaultName}`}
      className={CSS.B("scale-drawer")}
      onContextMenu={(ev) => ev.stopPropagation()}
    >
      <Form.Sections>
        <Section {...rest} scales={scales} />
      </Form.Sections>
    </div>
  );
};
