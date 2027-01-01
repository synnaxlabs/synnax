// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/modal/Header.css";

import type { ReactElement, ReactNode } from "react";

import { Breadcrumb } from "@/breadcrumb";
import { Button } from "@/button";
import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Icon } from "@/icon";
import { useTitleID } from "@/modal/title";
import { Nav } from "@/nav";
import { Shortcut } from "@/shortcut";

export interface HeaderProps extends Omit<
  Nav.BarProps,
  "location" | "size" | "children"
> {
  /** Dotted breadcrumb name, or pre-split segments for names that may contain dots. */
  children: string | string[];
  icon?: Icon.ReactElement;
  /** Sits after the breadcrumb, such as a badge that says where the item is. */
  badge?: ReactNode;
  closeHidden?: boolean;
  /** Disables the close button, such as while the modal saves. */
  closeDisabled?: boolean;
}

const CLOSE_TOOLTIP = (
  <Shortcut.Text command={Shortcut.CANCEL_COMMAND} level="small">
    Close
  </Shortcut.Text>
);

/**
 * Header renders a modal's top title bar: a breadcrumb of the given name, an optional
 * leading icon and badge, and a close button wired to dismiss the enclosing dialog.
 */
export const Header = ({
  icon,
  badge,
  children,
  className,
  closeHidden = false,
  closeDisabled = false,
  ...rest
}: HeaderProps): ReactElement => {
  const { close } = Dialog.useContext();
  const titleID = useTitleID();
  const segments = typeof children === "string" ? children.split(".") : children;
  return (
    <Nav.Bar
      location="top"
      size="auto"
      className={CSS.cls(CSS.BE("modal", "header"), className)}
      {...rest}
    >
      <Nav.Bar.Start gap="medium">
        {icon != null && <Icon.Tile size="medium">{icon}</Icon.Tile>}
        <Breadcrumb.Breadcrumb id={titleID} gap="tiny">
          {segments.map((segment, i) => (
            <Breadcrumb.Segment
              color={i === segments.length - 1 ? 11 : 9}
              key={segment}
              weight={400}
            >
              {segment}
            </Breadcrumb.Segment>
          ))}
        </Breadcrumb.Breadcrumb>
        {badge}
      </Nav.Bar.Start>
      {!closeHidden && (
        <Nav.Bar.End>
          <Button.Button
            aria-label="Close"
            onClick={close}
            disabled={closeDisabled}
            size="medium"
            variant="text"
            textColor={8}
            tooltip={CLOSE_TOOLTIP}
          >
            <Icon.Close />
          </Button.Button>
        </Nav.Bar.End>
      )}
    </Nav.Bar>
  );
};
