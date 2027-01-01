// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/toolbar/Card.css";

import { location } from "@synnaxlabs/x";
import type { ComponentPropsWithoutRef, ReactElement, ReactNode } from "react";

import { CSS } from "@/platform/css";

/** Opens a card to the right of the toolbar item it describes, top edges level. */
export const CARD_LOCATION = {
  targetCorner: location.TOP_RIGHT,
  dialogCorner: location.TOP_LEFT,
};

export interface CardProps extends ComponentPropsWithoutRef<"div"> {
  /** The mark before the name, such as the color of a range or the icon of a type. */
  glyph: ReactNode;
  name: string;
  /** The one fact at the end of the head, such as the stage of a range. */
  fact: ReactNode;
}

/**
 * The card a toolbar item shows beside it on hover, in a `Tooltip.Dialog` at
 * {@link CARD_LOCATION}: a head with the glyph, the name, and the fact, then the
 * children. Put each fact below the head in a {@link CardSection}.
 */
export const Card = ({
  glyph,
  name,
  fact,
  className,
  children,
  ...rest
}: CardProps): ReactElement => (
  <div className={CSS.cls(CSS.B("toolbar-card"), className)} {...rest}>
    <div className={CSS.BE("toolbar-card", "head")}>
      {glyph}
      <span className={CSS.BE("toolbar-card", "name")}>{name}</span>
      <span className={CSS.BE("toolbar-card", "fact")}>{fact}</span>
    </div>
    {children}
  </div>
);

export interface CardSectionProps extends ComponentPropsWithoutRef<"div"> {}

/** A part of a {@link Card} under a divider. */
export const CardSection = ({ className, ...rest }: CardSectionProps): ReactElement => (
  <div className={CSS.cls(CSS.BE("toolbar-card", "section"), className)} {...rest} />
);
