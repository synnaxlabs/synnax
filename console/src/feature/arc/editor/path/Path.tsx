// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/arc/editor/path/Path.css";

import { Breadcrumb } from "@synnaxlabs/lyra/breadcrumb";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Arc } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Arc as PlatformArc } from "@/platform/arc";
import { CSS } from "@/platform/css";

/**
 * The folders that hold the Arc, then the Arc, as a read-only breadcrumb, with the path
 * of handles under it.
 */
export const Path = (): ReactElement => {
  const name = Arc.useName();
  const TypeIcon = PlatformArc.TYPE_ICONS[Arc.useType()];
  const handle = Arc.useHandle();
  const folder = Arc.useFolder();
  const folders = PlatformArc.useFolders(folder) ?? [];
  return (
    <Flex.Box y empty className={CSS.BE("arc-editor", "path")}>
      <Breadcrumb.Breadcrumb level="small">
        {folders.map(({ key, name }) => (
          <Breadcrumb.Segment key={key} color={8}>
            {name}
          </Breadcrumb.Segment>
        ))}
        <Breadcrumb.Segment color={8} gap="small">
          <TypeIcon />
          {name}
        </Breadcrumb.Segment>
      </Breadcrumb.Breadcrumb>
      <PlatformArc.Path folder={folder} handle={handle} />
    </Flex.Box>
  );
};
