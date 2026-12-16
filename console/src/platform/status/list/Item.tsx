// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/status/list/Item.css";

import { type label, status } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Status as Base } from "@synnaxlabs/lyra/status";
import { Tag } from "@synnaxlabs/lyra/tag";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Label as PLabel, Status } from "@synnaxlabs/pluto";
import type { MouseEvent, ReactElement } from "react";

import { Button } from "@/platform/button";
import { CSS } from "@/platform/css";
import { Label } from "@/platform/label";
import { Session } from "@/session";

const LABELS: Tag.TagsProps["noun"] = { one: "label", other: "labels" };

const stopPropagation = (e: MouseEvent) => e.stopPropagation();

interface LabelsProps {
  statusKey: status.Key;
  value: label.Key[];
  /** Shows the labels with no way to change them. */
  preview: boolean;
}

/** The labels of a status. Clicking them opens the label picker. */
const Labels = ({ statusKey, value, preview }: LabelsProps): ReactElement | null => {
  const { update } = PLabel.useEditFor();
  if (preview)
    return value.length === 0 ? null : (
      <Tag.Tags
        variant="text"
        noun={LABELS}
        className={CSS.BE("status", "list-item-labels")}
      >
        <PLabel.Tags keys={value} />
      </Tag.Tags>
    );
  const handleChange = (next: label.Key[]): void =>
    update({
      id: status.resourceID(statusKey),
      added: next.filter((key) => !value.includes(key)),
      removed: value.filter((key) => !next.includes(key)),
    });
  // A click on the picker neither selects nor opens the status.
  return (
    <span
      className={CSS.BE("status", "list-item-labels")}
      onClick={stopPropagation}
      onDoubleClick={stopPropagation}
    >
      <Label.SelectMultiple
        value={value}
        onChange={handleChange}
        triggerProps={{
          variant: "shadow",
          size: "small",
          className: CSS.BE("status", "list-item-tags"),
          "aria-label": "Labels",
        }}
      />
    </span>
  );
};

export interface ItemProps extends List.ItemProps<status.Key> {}

export const Item = (props: ItemProps): ReactElement | null => {
  const dispatch = Session.useDispatch();
  const { itemKey } = props;
  const isFavorite = Session.Status.useSelectIsFavorite(itemKey);
  const handleFavorite = () => {
    dispatch(Session.Status.toggleFavorite(itemKey));
  };
  const item = List.useItem<status.Key, status.Status>(itemKey);
  const canEdit = Access.useUpdateGranted(status.resourceID(itemKey));
  const { update: rename } = Status.useRename();

  if (item == null) return null;
  const { name, time, variant, message } = item;

  return (
    <Select.Item<status.Key>
      {...props}
      className={CSS.BE("status", "list-item")}
      checkable
      justify="between"
    >
      <Flex.Box x grow className={CSS.BE("status", "list-item-summary")}>
        <Text.Text
          level="p"
          weight={450}
          className={CSS.BE("status", "list-item-text")}
        >
          <Base.Indicator
            variant={variant}
            className={CSS.BE("status", "list-item-indicator")}
          />
          <Text.MaybeEditable
            id={List.itemNameID(itemKey)}
            value={name}
            defaultEl="span"
            status={variant}
            onChange={canEdit ? (name) => rename({ key: itemKey, name }) : undefined}
            allowDoubleClick={false}
          />
          {message.length > 0 && <Icon.Caret.Right />}
          <Text.Text el="span" color={9}>
            {message}
          </Text.Text>
        </Text.Text>
      </Flex.Box>
      <Flex.Box x align="center" className={CSS.BE("status", "list-item-meta")}>
        <Labels statusKey={itemKey} value={item.labels} preview={!canEdit} />
        <Text.Text x>
          <Telem.Text.TimeSpanSince el="span" level="p" color="gray" format="semantic">
            {time}
          </Telem.Text.TimeSpanSince>
          <Icon.Time color={9} />
        </Text.Text>
        <Button.Favorite isFavorite={isFavorite} onFavorite={handleFavorite} reveal />
      </Flex.Box>
    </Select.Item>
  );
};
