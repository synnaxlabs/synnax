// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement, ReactNode } from "react";

import type { Generic } from "@/generic";
import { Text } from "@/text";

const CODE = /`([^`\n]+)`/g;

const render = (description: string): ReactNode => {
  const nodes: ReactNode[] = [];
  let end = 0;
  for (const match of description.matchAll(CODE)) {
    if (match.index > end) nodes.push(description.slice(end, match.index));
    nodes.push(<Text.Code key={match.index}>{match[1]}</Text.Code>);
    end = match.index + match[0].length;
  }
  if (nodes.length === 0) return description;
  if (end < description.length) nodes.push(description.slice(end));
  return nodes;
};

/** Props for {@link Description}: the props of a {@link Text.Text}, and its text. */
export type DescriptionProps<E extends Generic.ElementType = "p"> = Omit<
  Text.TextProps<E>,
  "children"
> & { children: string };

/**
 * Renders the description of a status as text, with each span in backticks as code. A
 * lone backtick stays as text.
 */
export const Description = <E extends Generic.ElementType = "p">({
  children,
  flow = false,
  ...rest
}: DescriptionProps<E>): ReactElement => {
  const nodes = render(children);
  return (
    <Text.Text<E>
      flow={flow || typeof nodes !== "string"}
      {...(rest as Text.TextProps<E>)}
    >
      {nodes}
    </Text.Text>
  );
};
