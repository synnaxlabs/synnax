// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/ranger/Select.css";

import type { ranger } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import type { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select as Base } from "@synnaxlabs/lyra/select";
import { Tag } from "@synnaxlabs/lyra/tag";
import { Telem } from "@synnaxlabs/lyra/telem";
import { primitive, TimeStamp } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Flux } from "@/flux";
import { Label } from "@/label";
import { Breadcrumb } from "@/ranger/Breadcrumb";
import { HaulPreview } from "@/ranger/HaulPreview";
import { missingText, useResult } from "@/ranger/queries";
import { HAUL_TYPE } from "@/ranger/types";

export interface SelectProps
  extends
    Omit<
      Base.SingleProps<ranger.Key, ranger.Payload | undefined>,
      | "data"
      | "getItem"
      | "subscribe"
      | "status"
      | "onFetchMore"
      | "onSearch"
      | "children"
      | "resourceName"
    >,
    Pick<
      Flux.UseListParams<ranger.RetrieveMultipleParams, ranger.Range>,
      "query" | "filter"
    > {}

export const Select = ({
  filter,
  query,
  triggerProps,
  ...rest
}: SelectProps): ReactElement => {
  const { value } = rest;
  const missing = missingText(
    useResult(primitive.isZero(value) ? null : { key: value }),
  );
  const { data, subscribe, getItem, status, more, search } = Flux.useList(
    (client) => client.ranges,
    { name: "ranges", filter, query },
  );
  const resolve = Color.useResolve();
  const renderHaulPreview = (entry: unknown): ReactNode => {
    const range = entry as ranger.Payload;
    return (
      <HaulPreview range={range} now={TimeStamp.now()} color={resolve(range.color)} />
    );
  };
  return (
    <Base.Single<ranger.Key, ranger.Payload | undefined>
      variant="modal"
      haulType={HAUL_TYPE}
      icon={<Icon.Range />}
      itemHeight={45}
      dialogProps={DIALOG_PROPS}
      triggerProps={{
        renderHaulPreview,
        ...triggerProps,
        ...(missing != null && { placeholder: missing }),
      }}
      {...rest}
      resourceName="range"
      data={data}
      subscribe={subscribe}
      getItem={getItem}
      status={status}
      onFetchMore={more}
      onSearch={search}
    >
      {listItemRenderProp}
    </Base.Single>
  );
};

const DIALOG_PROPS: Dialog.DialogProps = { style: { width: 800 } };

const LABELS: Tag.TagsProps["noun"] = { one: "label", other: "labels" };

interface ListItemProps extends List.ItemProps<ranger.Key> {
  showParent?: boolean;
  showLabels?: boolean;
}

const ListItem = ({
  className,
  itemKey,
  showParent = true,
  showLabels = true,
  ...rest
}: ListItemProps): ReactElement | null => {
  const item = List.useItem<ranger.Key, ranger.Payload>(itemKey);
  const parentKey = showParent ? item?.parent : undefined;
  const parent = useResult(parentKey == null ? null : { key: parentKey }).data;
  if (item == null) return null;
  const { name, timeRange } = item;
  return (
    <Base.Item
      className={CSS.cls(CSS.BE("range", "list-item"), className)}
      itemKey={itemKey}
      justify="between"
      {...rest}
    >
      <Breadcrumb
        itemKey={itemKey}
        name={name}
        parent={parent}
        showParent={showParent}
        timeRange={timeRange}
        overflow="clip"
      />
      {showLabels && item.labels.length > 0 && (
        <Tag.Tags
          variant="text"
          noun={LABELS}
          propagateClick
          className={CSS.BE("range", "labels")}
        >
          <Label.Tags keys={item.labels} />
        </Tag.Tags>
      )}
      <Telem.Text.TimeRange level="tiny" shrink={0}>
        {timeRange}
      </Telem.Text.TimeRange>
    </Base.Item>
  );
};

const listItemRenderProp = Component.renderProp(ListItem);
