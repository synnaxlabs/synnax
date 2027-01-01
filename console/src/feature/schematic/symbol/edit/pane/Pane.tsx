// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/symbol/edit/Edit.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Header as Base } from "@synnaxlabs/lyra/header";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import type { deep } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement, ReactNode } from "react";

import { CSS } from "@/platform/css";

/** Pane frames an inspector: a {@link Header}, then what the inspector edits. */
export const Pane = ({ children }: PropsWithChildren): ReactElement => (
  <Flex.Box y empty className={CSS.B("symbol-inspector")}>
    {children}
  </Flex.Box>
);

/** Body holds the sections of fields in a {@link Pane}. */
export const Body = ({ children }: PropsWithChildren): ReactElement => (
  <Form.Sections className={CSS.BE("symbol-inspector", "body")}>
    {children}
  </Form.Sections>
);

export interface HeaderProps {
  /** title names what the pane edits. */
  title: string;
  /** detail sits under the bar. */
  detail: string;
  actions?: ReactNode;
}

interface BarProps extends PropsWithChildren, Omit<HeaderProps, "title"> {
  /** error shows in place of the detail. */
  error?: string;
}

const Bar = ({ detail, error, actions, children }: BarProps): ReactElement => (
  <>
    <Base.Header level="h4" className={CSS.BE("symbol-inspector", "header")}>
      {children}
      {actions != null && <Base.Actions>{actions}</Base.Actions>}
    </Base.Header>
    <div className={CSS.BE("symbol-inspector", "detail")}>
      {error == null ? (
        <Text.Text level="small" color={9}>
          {detail}
        </Text.Text>
      ) : (
        <Text.Text level="small" status="error">
          {error}
        </Text.Text>
      )}
    </div>
  </>
);

/**
 * Header names what a pane edits in a bar, with its actions at the end. The detail sits
 * under the bar.
 */
export const Header = ({ title, ...rest }: HeaderProps): ReactElement => (
  <Bar {...rest}>
    <Base.Title>{title}</Base.Title>
  </Bar>
);

export interface NameHeaderProps extends Omit<HeaderProps, "title"> {
  /** path is the name that the header edits. */
  path: deep.Target<string>;
  "aria-label": string;
}

/**
 * NameHeader is a {@link Header} that edits the name at path. An error in the name
 * shows in place of the detail, so the fields under it hold still.
 */
export const NameHeader = ({
  path,
  "aria-label": ariaLabel,
  ...rest
}: NameHeaderProps): ReactElement => {
  const { value, onChange, status } = Form.useField<string>(path);
  const error = status.variant === "error" ? status.message : undefined;
  return (
    <Bar {...rest} error={error}>
      <Input.Text
        variant="text"
        level="h4"
        grow
        placeholder="Name"
        aria-label={ariaLabel}
        value={value}
        onChange={onChange}
        status={error == null ? undefined : "error"}
        className={CSS.BE("symbol-inspector", "name")}
      />
    </Bar>
  );
};
