// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import type { PropsWithChildren, ReactElement, ReactNode } from "react";

import { CSS } from "@/css";

/** Holds the groups of a page. They scroll when the window has no room for them. */
export const Groups = ({ children }: PropsWithChildren): ReactElement => (
  <div className={CSS.BE("window", "groups")}>{children}</div>
);

export interface GroupProps extends PropsWithChildren {
  title?: string;
  /** Whether the group gives up its height, and scrolls, before the others move. */
  scrolls?: boolean;
}

/** One block of facts under the state of the Core. */
export const Group = ({
  title,
  scrolls = false,
  children,
}: GroupProps): ReactElement => (
  <div
    className={CSS.cls(
      CSS.BE("window", "group"),
      scrolls && CSS.BEM("window", "group", "scrolls"),
    )}
  >
    {title != null && (
      <Text.Text level="small" color={9} className={CSS.BE("window", "group-title")}>
        {title}
      </Text.Text>
    )}
    {children}
  </div>
);

export interface LineProps extends PropsWithChildren {
  label?: ReactNode;
}

/** A line of a group: a label, and its values at the end. */
export const Line = ({ label, children }: LineProps): ReactElement => (
  <Flex.Box x align="center" gap="large" className={CSS.BE("window", "line")}>
    {label != null && (
      <Text.Text level="small" color={9} className={CSS.BE("window", "label")}>
        {label}
      </Text.Text>
    )}
    <Flex.Box
      x
      align="center"
      justify="end"
      gap="small"
      grow
      className={CSS.BE("window", "values")}
    >
      {children}
    </Flex.Box>
  </Flex.Box>
);
