// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/toolbar/Header.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Header as PHeader } from "@synnaxlabs/lyra/header";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Errors } from "@/platform/errors";
import { Linked } from "@/platform/linked";
import { Session } from "@/session";

export interface ContentProps extends Flex.BoxProps {}

export const Content = (props: ContentProps): ReactElement => (
  <Flex.Box empty y pack full {...props} />
);

export interface BodyProps extends Errors.SuspenseBoundaryProps {}

/** Suspension and error scope for everything below a toolbar's header, so a slow or
 * failing read leaves the header painted. */
export const Body = (props: BodyProps): ReactElement | null => {
  const group = Session.Linked.useGroup();
  if (group?.open === false) return null;
  return <Errors.SuspenseBoundary {...props} />;
};

export interface HeaderProps extends PHeader.HeaderProps {}

/** The heading of a toolbar. In a toolbar that several Cores share, it names the Core. */
export const Header = (props: HeaderProps): ReactElement => {
  const group = Session.Linked.useGroup();
  const core = Session.Linked.useKey();
  if (group == null) return <BaseHeader {...props} />;
  return (
    <PHeader.Group {...group} actions={props.children}>
      <Linked.LinkIndicator core={core} />
      {Session.Linked.nameOf(core)}
    </PHeader.Group>
  );
};

const BaseHeader = ({ className, ...rest }: HeaderProps): ReactElement => (
  <PHeader.Header
    className={CSS.cls(CSS.BE("toolbar", "header"), className)}
    level="h5"
    shrink={false}
    background={1}
    {...rest}
  />
);

export const Actions = (props: PHeader.ActionsProps): ReactElement => (
  <PHeader.Actions gap={0.5} {...props} />
);

export interface ActionProps extends Omit<
  Button.ButtonProps,
  "variant" | "textColor"
> {}

interface ChassisProps extends ActionProps, Pick<Button.ButtonProps, "variant"> {}

const Chassis = ({ className, ...rest }: ChassisProps): ReactElement => (
  <Button.Button
    size="small"
    rounded="small"
    textColor={9}
    className={CSS.cls(CSS.BE("toolbar", "action"), className)}
    {...rest}
  />
);

export const Action = (props: ActionProps): ReactElement => (
  <Chassis variant="text" {...props} />
);

export interface CreateActionProps extends ActionProps {}

const ADD_ICON = <Icon.Add />;

/** An {@link Action} that creates a resource. Its icon defaults to the add glyph. */
export const CreateAction = ({
  children = ADD_ICON,
  ...rest
}: CreateActionProps): ReactElement => (
  <Chassis variant="outlined" {...rest}>
    {children}
  </Chassis>
);

export interface ToggleActionProps extends Omit<
  Button.ToggleProps,
  "variant" | "textColor"
> {}

/** An {@link Action} that holds an on or off state, shown as selected when on. */
export const ToggleAction = ({
  className,
  ...rest
}: ToggleActionProps): ReactElement => (
  <Button.Toggle
    size="small"
    rounded="small"
    variant="text"
    textColor={9}
    className={CSS.cls(CSS.BE("toolbar", "action"), className)}
    {...rest}
  />
);
