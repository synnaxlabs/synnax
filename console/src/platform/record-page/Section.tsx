// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Caret } from "@synnaxlabs/lyra/caret";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { type ReactElement, type ReactNode, useState } from "react";

import { CSS } from "@/platform/css";
import { Section as PlatformSection } from "@/platform/section";

export interface SectionProps extends Omit<
  PlatformSection.SectionProps,
  "title" | "children" | "y" | "empty"
> {
  title: string;
  icon: Icon.ReactElement;
  /** A fact about the section, beside its title. */
  detail?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
}

/**
 * An outlined box with its title and actions in a bar at the top. Clicking the title
 * collapses the box to its bar, and any action opens it again.
 */
export const Section = ({
  title,
  icon,
  detail,
  actions,
  children,
  className,
  ...rest
}: SectionProps): ReactElement => {
  const [open, setOpen] = useState(true);
  return (
    <PlatformSection.Section
      {...rest}
      role="group"
      aria-label={title}
      y
      empty
      className={className}
    >
      <PlatformSection.Header level="small" bordered={open}>
        <Button.Button
          variant="text"
          size="small"
          level="p"
          gap="small"
          textColor={10}
          aria-expanded={open}
          onClick={() => setOpen((prev) => !prev)}
        >
          <Caret.Disclosure open={open} />
          <Text.Text el="span" color={9}>
            {icon}
          </Text.Text>
          <Text.Text el="span" weight={500} color={10}>
            {title}
          </Text.Text>
          {detail}
        </Button.Button>
        {actions != null && (
          <Flex.Box x align="center" gap="small" onClickCapture={() => setOpen(true)}>
            {actions}
          </Flex.Box>
        )}
      </PlatformSection.Header>
      {open && children}
    </PlatformSection.Section>
  );
};

export interface ActionButtonProps extends Pick<Button.ButtonProps, "tooltipLocation"> {
  /** Names the action, since the button shows only its icon. */
  tooltip: string;
  onClick: () => void;
  children: ReactNode;
}

/** An action in the header of a section. */
export const ActionButton = ({ tooltip, ...rest }: ActionButtonProps): ReactElement => (
  <Button.Button
    variant="text"
    size="small"
    textColor={9}
    tooltip={tooltip}
    aria-label={tooltip}
    {...rest}
  />
);

export type AddButtonProps = Pick<ActionButtonProps, "tooltip" | "onClick">;

export const AddButton = (props: AddButtonProps): ReactElement => (
  <ActionButton tooltipLocation="left" {...props}>
    <Icon.Add />
  </ActionButton>
);

export interface AddLineProps extends Omit<
  Button.ButtonProps,
  "variant" | "size" | "textColor" | "gap" | "className"
> {
  onClick: () => void;
  children: string;
}

/** Stands in for an empty section: one muted line that adds its first item. */
export const AddLine = ({ children, ...rest }: AddLineProps): ReactElement => (
  <Button.Button
    {...rest}
    variant="text"
    size="small"
    textColor={9}
    gap="small"
    className={CSS.BE("record-page", "add")}
  >
    <Icon.Add />
    {children}
  </Button.Button>
);

export interface EmptyLineProps extends Omit<
  Text.TextProps,
  "level" | "color" | "className"
> {}

/** Stands in for an empty section that the user cannot add an item to. */
export const EmptyLine = (props: EmptyLineProps): ReactElement => (
  <Text.Text
    {...props}
    level="small"
    color={9}
    className={CSS.BE("record-page", "empty")}
  />
);

export interface FieldProps {
  name: ReactNode;
  children: ReactNode;
  /** Shows at the end of the field on hover and focus. */
  actions?: ReactNode;
  /** Whether the field holds an edit that is not saved, with text under its inputs. */
  draft?: boolean;
}

export const Field = ({
  name,
  children,
  actions,
  draft = false,
}: FieldProps): ReactElement => (
  <div
    className={CSS.cls(
      CSS.BE("record-page", "field"),
      draft && CSS.BEM("record-page", "field", "draft"),
    )}
    // A screen reader speaks an error when it shows.
    aria-live={draft ? "polite" : undefined}
  >
    {name}
    {children}
    {actions != null && (
      <Flex.Box x align="center" className={CSS.BE("record-page", "field-actions")}>
        {actions}
      </Flex.Box>
    )}
  </div>
);

export const FieldName = ({ children }: { children: ReactNode }): ReactElement => (
  <Text.Text color={9} overflow="fade" className={CSS.BE("record-page", "field-name")}>
    {children}
  </Text.Text>
);

/** The fields of a section, one under the other. */
export const Fields = ({ children }: { children: ReactNode }): ReactElement => (
  <div className={CSS.BE("record-page", "fields")}>{children}</div>
);
