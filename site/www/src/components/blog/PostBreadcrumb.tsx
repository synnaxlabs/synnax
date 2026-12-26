// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Breadcrumb } from "@synnaxlabs/lyra/breadcrumb";
import { InlineCode } from "@synnaxlabs/site-common/text/InlineCode";
import type { ReactElement } from "react";

export interface PostBreadcrumbProps {
  route: string;
  title: string;
}

/** The path from the blog index to a post. */
export const PostBreadcrumb = ({ route, title }: PostBreadcrumbProps): ReactElement => (
  <div className="docs-breadcrumb">
    {" "}
    <Breadcrumb.Breadcrumb level="small" highlightVariant="last">
      <Breadcrumb.Segment href="/blog">Blog</Breadcrumb.Segment>
      <Breadcrumb.Segment href={route}>
        <span>
          <InlineCode text={title} />
        </span>
      </Breadcrumb.Segment>
    </Breadcrumb.Breadcrumb>
  </div>
);
