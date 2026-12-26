// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/table/Table.css";

import { table } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Panel as PPanel, Table as Base } from "@synnaxlabs/pluto";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Controller } from "@/feature/table/Controller";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Framer } from "@/platform/framer";
import type { Panel } from "@/platform/panel";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

/** @returns whether this window centers the table, and a setter for it. */
const useCentered = (): [boolean, (next: boolean) => void] => {
  const key = Base.useKey();
  const position = Session.Table.useSelectPosition();
  const dispatch = Session.useDispatch();
  const setCentered = (next: boolean): void => {
    dispatch(
      Session.Table.setPosition({ key, position: next ? "center" : "top_left" }),
    );
  };
  return [position === "center", setCentered];
};

const Internal: Panel.Content = () => {
  const key = Base.useKey();
  const editable = Session.Table.useSelectEditable();
  const indicatorsVisible = Session.Table.useSelectIndicatorsVisible();
  const selected = Session.Table.useSelectSelectedCellKeys();
  const [centered, setCentered] = useCentered();
  const hasUpdatePermission = Access.useUpdateGranted(table.resourceID(key));
  const isAcquired = Session.Table.useSelectControlIsAcquired();
  const canEdit = hasUpdatePermission && editable;
  const canCommand = Framer.useCanCommand();
  const dispatch = Session.useDispatch();
  const visible = Session.Panel.useSelectIsTabVisible();

  const handleSelectionChange = (cells: string[]) =>
    dispatch(
      Session.Table.setSelectedCells({ key, cells, anchor: cells.at(-1) ?? null }),
    );

  const handleEditableChange = (next: boolean) =>
    dispatch(Session.Table.setEditable({ key, editable: next }));

  const handleShowIndicatorsChange = (next: boolean) =>
    dispatch(Session.Table.setIndicatorsVisible({ key, indicatorsVisible: next }));

  const handleDoubleClick = () => {
    if (canEdit) dispatch(Session.Nav.showBottom({}));
  };

  return (
    <div className={CSS.B("table")}>
      <Base.Table
        selected={selected}
        onSelectionChange={handleSelectionChange}
        editable={canEdit}
        visible={visible}
        onEditableChange={
          hasUpdatePermission && !isAcquired ? handleEditableChange : undefined
        }
        showIndicators={canEdit || indicatorsVisible}
        onShowIndicatorsChange={handleShowIndicatorsChange}
        centered={centered}
        onCenteredChange={setCentered}
        canCommand={canCommand}
        onDoubleClick={handleDoubleClick}
        extraMenuItems={<ContextMenu.ReloadConsoleItem />}
      />
      <TableControls />
    </div>
  );
};

const TableControls = (): ReactElement => {
  const key = Base.useKey();
  const editable = Session.Table.useSelectEditable();
  const indicatorsVisible = Session.Table.useSelectIndicatorsVisible();
  const [centered, setCentered] = useCentered();
  const hasUpdatePermission = Access.useUpdateGranted(table.resourceID(key));
  const dispatch = Session.useDispatch();
  const handleEdit = () => dispatch(Session.Table.setEditable({ key }));
  const handleIndicatorsVisibleChange = (next: boolean) =>
    dispatch(Session.Table.setIndicatorsVisible({ key, indicatorsVisible: next }));
  const canEdit = hasUpdatePermission && editable;
  const isAcquired = Session.Table.useSelectControlIsAcquired();
  return (
    <Vis.Controls x>
      <Button.Toggle
        value={centered}
        onChange={setCentered}
        size="small"
        tooltipLocation={location.BOTTOM_LEFT}
        tooltip={centered ? "Align table to top left" : "Center table"}
      >
        {centered ? <Icon.Align.BoxCenter /> : <Icon.Align.BoxTopLeft />}
      </Button.Toggle>
      {!canEdit && (
        <Button.Toggle
          value={indicatorsVisible}
          onChange={handleIndicatorsVisibleChange}
          size="small"
          tooltipLocation={location.BOTTOM_LEFT}
          tooltip={`${indicatorsVisible ? "Hide" : "Show"} indicators`}
        >
          {indicatorsVisible ? <Icon.Hidden /> : <Icon.Visible />}
        </Button.Toggle>
      )}
      <Flex.Box x pack className={CSS.cls(isAcquired && Vis.CONTROLS_PINNED_CLASS)}>
        {hasUpdatePermission && (
          <Button.Toggle
            value={canEdit}
            onChange={handleEdit}
            size="small"
            tooltipLocation={location.BOTTOM_LEFT}
            tooltip={`${canEdit ? "Disable" : "Enable"} editing`}
            disabled={isAcquired}
          >
            {canEdit ? <Icon.EditOff /> : <Icon.Edit />}
          </Button.Toggle>
        )}
        <Vis.ControlToggle />
      </Flex.Box>
    </Vis.Controls>
  );
};

export const Table: Panel.Content = () => {
  const { key } = PPanel.useTabResource();
  return (
    <Vis.GPUBoundary name="Tables">
      <Base.Suspended tableKey={key}>
        <Controller>
          <Internal />
        </Controller>
      </Base.Suspended>
    </Vis.GPUBoundary>
  );
};
