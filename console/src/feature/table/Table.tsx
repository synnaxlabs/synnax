// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/table/Table.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Panel as PPanel, Table as Base } from "@synnaxlabs/pluto";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Controller } from "@/feature/table/Controller";
import { CellMenu } from "@/feature/table/menu/CellMenu";
import { PropertiesCommands } from "@/feature/table/PropertiesCommands";
import { useChangeVariant } from "@/feature/table/useChangeVariant";
import { useConfirmReplace } from "@/feature/table/useConfirmLosses";
import { useView } from "@/feature/table/view";
import { CSS } from "@/platform/css";
import type { Panel } from "@/platform/panel";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

const Internal: Panel.Content = () => {
  const key = Base.useKey();
  const { editing, centered, indicatorsVisible } = useView();
  const selected = Session.Table.useSelectSelectedCellKeys();
  const dispatch = Session.useDispatch();
  const visible = Session.Panel.useSelectIsTabVisible();
  const changeVariant = useChangeVariant();
  const confirmReplace = useConfirmReplace();
  const handleError = Status.useErrorHandler();

  const handleSelectionChange = (cells: string[]) =>
    dispatch(
      Session.Table.setSelectedCells({ key, cells, anchor: cells.at(-1) ?? null }),
    );

  const handleChangeVariant = (cells: string[], variant: Base.Cell.Variant) => {
    dispatch(Session.Table.selectToolbarTab({ key, tab: "cells" }));
    handleError(async () => {
      await changeVariant(cells, variant);
    }, "Failed to change cell type");
  };

  const handleDoubleClick = () => {
    if (editing) dispatch(Session.Nav.showBottom({}));
  };

  return (
    <div className={CSS.B("table")}>
      <Base.Table
        menu={<CellMenu />}
        commands={<PropertiesCommands />}
        selected={selected}
        onSelectionChange={handleSelectionChange}
        onChangeVariant={handleChangeVariant}
        confirmLosses={confirmReplace}
        editable={editing}
        visible={visible}
        showIndicators={editing || indicatorsVisible}
        centered={centered}
        onDoubleClick={handleDoubleClick}
      />
      <TableControls />
    </div>
  );
};

const TableControls = (): ReactElement => {
  const view = useView();
  const { canEdit, editing, isAcquired, centered, indicatorsVisible } = view;
  return (
    <Vis.Controls x>
      <Button.Toggle
        value={centered}
        onChange={view.toggleCentered}
        size="small"
        tooltipLocation={location.BOTTOM_LEFT}
        tooltip={centered ? "Align table to top left" : "Center table"}
      >
        {centered ? <Icon.Align.BoxCenter /> : <Icon.Align.BoxTopLeft />}
      </Button.Toggle>
      {!editing && (
        <Button.Toggle
          value={indicatorsVisible}
          onChange={view.toggleIndicators}
          size="small"
          tooltipLocation={location.BOTTOM_LEFT}
          tooltip={`${indicatorsVisible ? "Hide" : "Show"} indicators`}
        >
          {indicatorsVisible ? <Icon.Hidden /> : <Icon.Visible />}
        </Button.Toggle>
      )}
      <Flex.Box x pack className={CSS.cls(isAcquired && Vis.CONTROLS_PINNED_CLASS)}>
        {canEdit && (
          <Button.Toggle
            value={editing}
            onChange={view.toggleEditing}
            size="small"
            tooltipLocation={location.BOTTOM_LEFT}
            tooltip={`${editing ? "Disable" : "Enable"} editing`}
            disabled={isAcquired}
          >
            {editing ? <Icon.EditOff /> : <Icon.Edit />}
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
