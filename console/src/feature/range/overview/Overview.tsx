// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/range/overview/Overview.css";

import { ranger } from "@synnaxlabs/client";
import { Access, Panel as PlutoPanel, Ranger } from "@synnaxlabs/pluto";
import { type ReactElement, useState } from "react";

import { Children } from "@/feature/range/overview/Children";
import { ContextMenu } from "@/feature/range/overview/ContextMenu";
import { Header } from "@/feature/range/overview/Header";
import { Metadata } from "@/feature/range/overview/Metadata";
import { Sift } from "@/feature/sift";
import type { Panel } from "@/platform/panel";
import { Range } from "@/platform/range";
import { RecordPage } from "@/platform/record-page";

const NO_PAIRS: ranger.metadata.Pair[] = [];

interface BodyProps {
  rangeKey: ranger.Key;
}

const Body = ({ rangeKey: key }: BodyProps): ReactElement => {
  const range = Ranger.use({ key });
  const pairs = Ranger.useResultMetadata({ rangeKey: key }).data ?? NO_PAIRS;
  const [adding, setAdding] = useState(false);
  const openCreateChild = Range.useCreateChildModal();
  const canCreate = Access.useCreateGranted(ranger.TYPE_RESOURCE_ID);
  const canEdit = Access.useUpdateGranted(ranger.resourceID(key));
  const handleCreate = canCreate ? () => void openCreateChild(range) : undefined;
  const showMetadata = pairs.length > 0 || adding;
  return (
    <RecordPage.Page
      itemKey={key}
      menu={({ keys }) => <ContextMenu keys={keys} pageKey={key} />}
    >
      <Header range={range} />
      {range.hasChildren ? (
        <Children range={range} onCreate={handleCreate} />
      ) : (
        handleCreate != null && (
          <RecordPage.AddLine onClick={handleCreate}>Child range</RecordPage.AddLine>
        )
      )}
      {showMetadata ? (
        <Metadata
          rangeKey={key}
          pairs={pairs}
          adding={adding}
          onAddingChange={setAdding}
          preview={!canEdit}
        />
      ) : (
        canEdit && (
          <RecordPage.AddLine onClick={() => setAdding(true)}>
            Metadata
          </RecordPage.AddLine>
        )
      )}
      <Sift.Range.Uploads rangeKey={key} />
    </RecordPage.Page>
  );
};

export const Overview: Panel.Content = () => {
  const { key } = PlutoPanel.useTabResource();
  // A tab can swap its range in place, so the key drops the state of the last range.
  return <Body key={key} rangeKey={key} />;
};
