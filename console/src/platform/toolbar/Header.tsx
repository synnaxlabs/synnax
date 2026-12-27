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

export interface ContentProps extends Flex.BoxProps {
  /** Set when the toolbar has only a header. The bottom drawer shrinks to fit it. */
  compact?: boolean;
}

export const Content = ({
  compact = false,
  className,
  ...rest
}: ContentProps): ReactElement => (
  <Flex.Box
    empty
    y
    pack
    full
    className={CSS.cls(compact && CSS.BM("toolbar", "compact"), className)}
    {...rest}
  />
);

export interface BodyProps extends Errors.SuspenseBoundaryProps {}

/** Suspension and error scope for everything below a toolbar's header, so a slow or
 * failing read leaves the header painted. */
export const Body = (props: BodyProps): ReactElement => (
  <Errors.SuspenseBoundary {...props} />
);

export interface HeaderProps extends PHeader.HeaderProps {}

export const Header = ({ className, ...rest }: HeaderProps): ReactElement => (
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
