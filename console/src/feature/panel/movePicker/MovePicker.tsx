// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/panel/movePicker/MovePicker.css";

import type { panel } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { List } from "@synnaxlabs/lyra/list";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Color, Errors, Panel } from "@synnaxlabs/pluto";
import { array } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  type TabOrigin,
  useMoveTab,
  useMoveTabToNewPanel,
} from "@/feature/panel/useMoveTab";
import { Appearance } from "@/platform/appearance";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";

// The row that mints a panel. Panel keys are UUIDs, so nothing collides.
const NEW_PANEL_KEY = "new";

const ROW_CLASS = CSS.BE("panel-move-picker", "row");

// A panel deleted between the list answer and the retrieve renders no row.
const RowFallback = (): null => null;

const Row = (props: List.ItemProps<panel.Key>): ReactElement => {
  const name = Panel.useName({ key: props.itemKey });
  const icon = Panel.useIcon({ key: props.itemKey });
  const resolve = Color.useResolve();
  const ref = Panel.useColor({ key: props.itemKey });
  const color = resolve(ref);
  return (
    <Select.Item {...props} align="center" gap="medium" className={ROW_CLASS}>
      {Appearance.renderIcon({ icon, color, fallback: Icon.Panel })}
      <Text.Text overflow="fade">{name}</Text.Text>
    </Select.Item>
  );
};

const ListItem = (props: List.ItemProps<panel.Key>): ReactElement => (
  <Errors.SuspenseBoundary loading={null} FallbackComponent={RowFallback}>
    <Row {...props} />
  </Errors.SuspenseBoundary>
);

const listItem = Component.renderProp(ListItem);

export interface Params {
  /** The tab being moved, and the panel it currently sits in. */
  origin: TabOrigin;
}

const Content = ({
  origin,
  close,
}: Session.Modals.ContentProps<Params, void>): ReactElement => {
  const keys = Session.Panel.useSelectOrderedKeys();
  const moveTab = useMoveTab();
  const moveToNewPanel = useMoveTabToNewPanel();
  const data = array.remove(keys, origin.panel);
  const handleChange = (key: panel.Key) => {
    if (key === NEW_PANEL_KEY) moveToNewPanel(origin);
    else moveTab(origin, key);
    close();
  };
  return (
    <Modal.Frame className={CSS.B("panel-move-picker")}>
      <Modal.Header closeHidden icon={<Icon.Panel />}>
        Move to panel
      </Modal.Header>
      <Modal.Body empty>
        <Select.Frame<panel.Key> data={data} allowNone onChange={handleChange}>
          <Select.List
            aria-label="Panels"
            className={CSS.BE("panel-move-picker", "list")}
            animateHeight={false}
          >
            <Select.Items<panel.Key>>{listItem}</Select.Items>
          </Select.List>
          {data.length > 0 && (
            <Divider.Divider x className={CSS.BE("panel-move-picker", "divider")} />
          )}
          <Select.Item
            itemKey={NEW_PANEL_KEY}
            align="center"
            gap="medium"
            className={CSS.cls(ROW_CLASS, CSS.BE("panel-move-picker", "new"))}
          >
            <Icon.Add />
            <Text.Text>Create panel</Text.Text>
          </Select.Item>
        </Select.Frame>
      </Modal.Body>
    </Modal.Frame>
  );
};

export const use = Modals.create<Params>(Content);
