// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/record-page/Page.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement, ReactNode } from "react";

import { CSS } from "@/platform/css";

export interface PageProps {
  children: ReactNode;
}

/** The page of one record: a header, then its sections, in one scrolling column. */
export const Page = ({ children }: PageProps): ReactElement => (
  <div className={CSS.BE("record-page", "scroll")}>
    <Flex.Box y empty className={CSS.B("record-page")}>
      {children}
    </Flex.Box>
  </div>
);

export interface HeaderProps {
  /** The parents of the record, furthest first, on the line of the actions. */
  crumbs?: ReactNode;
  actions?: ReactNode;
  /** The name of the record, then the facts under it. */
  children: ReactNode;
}

export const Header = ({ crumbs, actions, children }: HeaderProps): ReactElement => (
  <div className={CSS.BE("record-page", "header")}>
    {crumbs != null && crumbs !== false && (
      <Flex.Box x align="center" className={CSS.BE("record-page", "crumbs")}>
        {crumbs}
      </Flex.Box>
    )}
    <Flex.Box x align="center" gap="small" className={CSS.BE("record-page", "actions")}>
      {actions}
    </Flex.Box>
    {children}
  </div>
);

export interface CrumbProps {
  /** Shows before the name, such as the color of the parent. */
  icon?: ReactNode;
  onClick: () => void;
  children: string;
}

/** A parent of the record. A click opens it. */
export const Crumb = ({ icon, onClick, children }: CrumbProps): ReactElement => (
  <Button.Button
    variant="text"
    size="small"
    textColor={9}
    gap="small"
    className={CSS.BE("record-page", "crumb")}
    onClick={onClick}
  >
    {icon}
    <Text.Text el="span" overflow="fade" weight={500}>
      {children}
    </Text.Text>
  </Button.Button>
);

export const CrumbSeparator = (): ReactElement => (
  <Icon.Caret.Right className={CSS.BE("record-page", "separator")} />
);
