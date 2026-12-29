// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status, view } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Flux, Status as PStatus } from "@synnaxlabs/pluto";
import { location } from "@synnaxlabs/x";
import { useState } from "react";

import { TAB_TYPE } from "@/feature/status/explorer/external";
import { List } from "@/feature/status/list";
import { Label } from "@/platform/label";
import { Origin } from "@/platform/origin";
import type { Panel } from "@/platform/panel";
import { Status } from "@/platform/status";
import { View } from "@/platform/view";

const item = Component.renderProp(Status.List.Item);

const PROPERTIES: View.Filter.Properties<status.Where> = {
  labels: Label.Filter.createProperty(),
  variant: Status.Filter.VARIANT,
};

const ORDERS: Record<view.StatusSort, status.Order> = {
  severity: { field: "variant", descending: false },
  newest: { field: "time", descending: true },
  oldest: { field: "time", descending: false },
  name: { field: "name", descending: false },
};

export const Explorer: Panel.Content = () => (
  <View.Frame resourceType="status" icon="Status" tabType={TAB_TYPE}>
    <Internal />
  </View.Frame>
);

const DeselectDeleted = (): null => {
  PStatus.useDeleteSynchronizer(View.useDeselect());
  return null;
};

const Internal = () => {
  const [where, setWhere] = useState(View.useInitialView("status").where);
  const [sort, setSort] = View.useField("status", "sort");
  const { editable } = View.useContext();
  const { term } = View.useSearch();
  const listProps = Flux.useList((client) => client.statuses, {
    name: "statuses",
    query: { where, order: ORDERS[sort] },
  });
  const data = listProps.data.filter((key) => !Origin.isStandIn(key));
  const openCreate = Status.useCreateModal();
  const handleCreate = () => openCreate();
  const hasCreatePermission = Access.useCreateGranted(status.TYPE_RESOURCE_ID);
  return (
    <View.Form
      type="status"
      {...listProps}
      data={data}
      onWhereChange={setWhere}
      itemHeight={40}
    >
      <View.Toolbar properties={PROPERTIES}>
        {term === "" && (
          <View.SortSelect
            sorts={view.STATUS_SORTS}
            value={sort}
            onChange={setSort}
            preview={!editable}
          />
        )}
        {hasCreatePermission && (
          <Button.Button
            variant="outlined"
            size="medium"
            tooltip="Create status"
            tooltipLocation={location.BOTTOM_LEFT}
            onClick={handleCreate}
          >
            <Icon.Add />
          </Button.Button>
        )}
      </View.Toolbar>
      <View.Items contextMenu={List.contextMenu}>{item}</View.Items>
      <DeselectDeleted />
    </View.Form>
  );
};
