// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type ReactElement, useState } from "react";

import { useDisk } from "@/feature/disk/data";
import { List } from "@/feature/disk/List";
import { Overview } from "@/feature/disk/Overview";
import { Page } from "@/platform/page";
import { Retention } from "@/platform/retention";
import { SavedData } from "@/platform/saved-data";

/** Shows what fills the disk of the Core, and when its data is deleted. */
export const Settings = (): ReactElement => {
  const { tree, error: treeError } = Retention.useTree();
  const { disk, usage, error: diskError, retry } = useDisk(tree);
  const forecast = Retention.useTrend(tree, usage);
  const [lit, setLit] = useState<string>();
  if (treeError != null)
    return (
      <Page.Card>
        <SavedData.Failure
          message="Failed to read the folders and their retention rules"
          error={treeError}
        />
      </Page.Card>
    );
  if (disk == null && diskError != null)
    return (
      <Page.Card>
        <SavedData.Failure error={diskError} retry={retry} />
      </Page.Card>
    );
  if (tree == null || disk == null) return <Page.Card />;
  return (
    <>
      <Page.Card>
        <Overview
          disk={disk}
          error={diskError}
          retry={retry}
          forecast={forecast}
          lit={lit}
          onLight={setLit}
        />
      </Page.Card>
      <Page.Card title="Folders" flush>
        <List disk={disk} tree={tree} lit={lit} onLight={setLit} />
      </Page.Card>
    </>
  );
};
