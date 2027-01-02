// Copyright 2027 Synnax Labs, Inc.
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
import { Panel as PPanel, Table as Base } from "@synnaxlabs/pluto";
import { location } from "@synnaxlabs/x";
import { type ReactElement, useRef, useState } from "react";

import { Controller } from "@/feature/table/Controller";
import { CellMenu } from "@/feature/table/menu/CellMenu";
import { Problems, type ProblemsProps } from "@/feature/table/Problems";
import { PropertiesCommands } from "@/feature/table/PropertiesCommands";
import { useChangeVariant } from "@/feature/table/useChangeVariant";
import { useChooseList } from "@/feature/table/useChooseList";
import { useConfirmReplace } from "@/feature/table/useConfirmLosses";
import { CONTROLLED_TOOLTIP, useView } from "@/feature/table/view";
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
  const chooseList = useChooseList();
  const tableRef = useRef<HTMLDivElement>(null);
  const [freeSpace, setFreeSpace] = useState<ProblemsProps["freeSpace"]>(null);

  const handleSelectionChange = (cells: string[]) =>
    dispatch(Session.Table.setSelectedCells({ key, cells }));

  const handleDoubleClick = () => {
    if (editing) dispatch(Session.Nav.showBottom({}));
  };

  return (
    <div className={CSS.B("table")}>
      <Base.Table
        ref={tableRef}
        menu={<CellMenu />}
        commands={<PropertiesCommands />}
        selected={selected}
        onSelectionChange={handleSelectionChange}
        onChangeVariant={changeVariant}
        confirmLosses={confirmReplace}
        chooseList={chooseList}
        editable={editing}
        visible={visible}
        onFreeSpaceChange={setFreeSpace}
        showIndicators={editing || indicatorsVisible}
        centered={centered}
        onDoubleClick={handleDoubleClick}
      />
      <TableControls tableRef={tableRef} freeSpace={freeSpace} />
    </div>
  );
};

const TableControls = (props: ProblemsProps): ReactElement => {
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
        {centered ? <Icon.Align.BoxTopLeft /> : <Icon.Align.BoxCenter />}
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
            aria-label={`${editing ? "Disable" : "Enable"} editing`}
            aria-description={isAcquired ? CONTROLLED_TOOLTIP : undefined}
            tooltip={
              isAcquired
                ? CONTROLLED_TOOLTIP
                : `${editing ? "Disable" : "Enable"} editing`
            }
            disabled={isAcquired}
          >
            {editing ? <Icon.EditOff /> : <Icon.Edit />}
          </Button.Toggle>
        )}
        <Vis.ControlToggle />
      </Flex.Box>
      <Problems {...props} />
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
