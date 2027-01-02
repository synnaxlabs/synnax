// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/window/Page.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import type { PropsWithChildren, ReactElement, ReactNode } from "react";

import { CSS } from "@/css";
import { Reveal } from "@/reveal";

/** Holds the cards of a page. They scroll when the window has no room for them. */
export const Cards = ({ children }: PropsWithChildren): ReactElement => (
  <div className={CSS.BE("page", "cards")}>{children}</div>
);

export interface CardProps extends PropsWithChildren {
  /** Whether the card gives up its height, and scrolls, before the others move. */
  scrolls?: boolean;
}

/** Holds facts that belong together. */
export const Card = ({ scrolls = false, children }: CardProps): ReactElement => (
  <Flex.Box
    y
    empty
    bordered
    rounded="medium"
    background={1}
    className={CSS.cls(
      CSS.BE("page", "card"),
      scrolls && CSS.BEM("page", "card", "scrolls"),
    )}
  >
    {children}
  </Flex.Box>
);

export interface LineProps extends PropsWithChildren {
  label: ReactNode;
  /** Buttons that show while the pointer or the focus is on the line. */
  tools?: ReactNode;
}

/** A line of a card: a label at the start, and its value at the end. */
export const Line = ({ label, tools, children }: LineProps): ReactElement => (
  <Reveal.Frame className={CSS.BE("page", "line")}>
    {typeof label === "string" ? (
      <Text.Text level="small" color={9} className={CSS.BE("page", "label")}>
        {label}
      </Text.Text>
    ) : (
      label
    )}
    <div className={CSS.BE("page", "values")}>
      {tools != null && <Reveal.Tools>{tools}</Reveal.Tools>}
      {typeof children === "string" ? (
        <Text.Text
          level="small"
          color={11}
          overflow="fade"
          className={CSS.BE("page", "value")}
        >
          {children}
        </Text.Text>
      ) : (
        children
      )}
    </div>
  </Reveal.Frame>
);

export interface CopyProps {
  /** What the text is, for the tooltip. */
  name: string;
  text: string;
}

/** Copies a fact of a card. */
export const Copy = ({ name, text }: CopyProps): ReactElement => (
  <Button.Copy
    variant="text"
    size="tiny"
    textColor={9}
    text={text}
    tooltip={`Copy ${name}`}
  />
);

/** Text of a card that takes its full width. */
export const Message = (props: Text.TextProps): ReactElement => (
  <Text.Text
    level="small"
    overflow="wrap"
    className={CSS.BE("page", "message")}
    {...props}
  />
);
