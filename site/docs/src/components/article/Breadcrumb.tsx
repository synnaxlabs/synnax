// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Breadcrumb as Base } from "@synnaxlabs/lyra/breadcrumb";
import type { ReactNode } from "react";

import { Text } from "@/components/text";
import { labelOf } from "@/pages/_nav";

export interface BreadcrumbProps {
  url: string;
  title?: string;
}

// The top-level sections, which no nav group names.
const SECTIONS: Record<string, string> = { "/blog": "Blog", "/reference": "Reference" };

// A fully backticked title shows as code in the last segment.
const codeTitle = (title?: string): string | null => {
  const segments = Text.parseSegments(title);
  if (segments.length !== 1 || !segments[0].code) return null;
  return segments[0].text;
};

// A page outside the nav, such as a blog post, takes its own title. A route with no
// name fails the build, since a name guessed from the slug loses its casing.
const labelFor = (href: string, last: boolean, title?: string): ReactNode => {
  const name = labelOf(href) ?? SECTIONS[href];
  if (name != null) return name;
  if (last && title != null) return <Text.InlineCode text={title} />;
  throw new Error(
    `no breadcrumb name for ${href}: add it to the nav or give it a title`,
  );
};

export const Breadcrumb = ({ url, title }: BreadcrumbProps) => {
  const code = codeTitle(title);
  const path = url.slice(1);
  const lastIndex = path.split("/").length - 1;
  return (
    <Base.Breadcrumb level="small" highlightVariant="last">
      {Base.mapURLSegments(path, ({ href, index }) => (
        <Base.Segment href={`/${href}`} key={index}>
          {code != null && index === lastIndex ? (
            <code>{code}</code>
          ) : (
            labelFor(`/${href}`, index === lastIndex, title)
          )}
        </Base.Segment>
      ))}
    </Base.Breadcrumb>
  );
};
