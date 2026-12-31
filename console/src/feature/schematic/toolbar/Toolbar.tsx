// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/toolbar/Toolbar.css";

import { schematic } from "@synnaxlabs/client";
import { Breadcrumb } from "@synnaxlabs/lyra/breadcrumb";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Panel, Schematic } from "@synnaxlabs/pluto";
import { type ReactElement, useState } from "react";

import { Control } from "@/feature/schematic/toolbar/Control";
import { Properties } from "@/feature/schematic/toolbar/Properties";
import { useSelected } from "@/feature/schematic/toolbar/selection";
import { SymbolSummary } from "@/feature/schematic/toolbar/SymbolChange";
import { Symbols, SymbolSearch } from "@/feature/schematic/toolbar/Symbols";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Errors } from "@/platform/errors";
import { Export } from "@/platform/export";
import { Panel as PlatformPanel } from "@/platform/panel";
import { Toolbar as Base } from "@/platform/toolbar";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

const NotEditable = (): ReactElement => {
  const key = Schematic.useKey();
  const dispatch = Session.useDispatch();
  const controlled = Session.Schematic.useSelectControlIsAcquired();
  const { canEdit } = Session.Schematic.useSelectEditable();
  return (
    <Vis.NotEditable
      name={Schematic.useName()}
      canEdit={canEdit}
      controlled={controlled}
      onEdit={() => dispatch(Session.Schematic.setEditable({ key, editable: true }))}
    />
  );
};

const Internal = (): ReactElement => {
  const key = Schematic.useKey();
  const dispatch = Session.useDispatch();
  const activeTab = Session.Schematic.useSelectActiveToolbarTab();
  const name = Schematic.useName();
  const group = Schematic.useResultMultiple({ keys: [key] }).data?.[0]?.group;
  const { editing, canEdit } = Session.Schematic.useSelectEditable();
  const selected = useSelected();
  const [symbolSearch, setSymbolSearch] = useState("");
  const searchShown = editing && activeTab === "symbols";
  // The search starts empty each time the Symbols tab shows.
  if (!searchShown && symbolSearch !== "") setSymbolSearch("");
  const selectedName = Schematic.useElementName({
    elKey: selected.length === 1 ? selected[0] : "",
  });
  const handleTabSelect = (tabKey: string): void => {
    dispatch(
      Session.Schematic.selectToolbarTab({
        key,
        tab: tabKey as Session.Schematic.ToolbarTab,
      }),
    );
  };
  return (
    <Base.Content>
      <Tabs.Frame value={activeTab} onChange={handleTabSelect} grow>
        <Base.Header>
          <Flex.Box
            x
            align="center"
            className={CSS.BE("schematic", "toolbar", "title")}
          >
            <Breadcrumb.Breadcrumb level="h5">
              <Base.TitleSegment>
                <Icon.Schematic />
                {name}
                <PlatformPanel.NameFolder name={name} group={group} />
              </Base.TitleSegment>
              {selectedName !== "" && (
                <Breadcrumb.Segment weight={400} color={9} level="small">
                  {selectedName}
                </Breadcrumb.Segment>
              )}
            </Breadcrumb.Breadcrumb>
            {searchShown && (
              <SymbolSearch value={symbolSearch} onChange={setSymbolSearch} />
            )}
            {editing && <SymbolSummary />}
          </Flex.Box>
          <Flex.Box x align="center" empty>
            <Flex.Box
              x
              gap="small"
              className={CSS.BE("schematic", "toolbar", "actions")}
            >
              <Export.ToolbarButton id={schematic.resourceID(key)} />
              <Core.CopyLinkToolbarButton
                name={name}
                resourceID={schematic.resourceID(key)}
              />
            </Flex.Box>
            {canEdit && (
              <Tabs.Selector
                sizing="content"
                className={CSS.BE("schematic", "toolbar", "tab-selector")}
              >
                <Tabs.Tab itemKey="symbols">Symbols</Tabs.Tab>
                <Tabs.Tab itemKey="properties">Properties</Tabs.Tab>
                <Tabs.Tab itemKey="control">Control</Tabs.Tab>
              </Tabs.Selector>
            )}
          </Flex.Box>
        </Base.Header>
        {editing ? (
          <>
            <Tabs.Content itemKey="symbols">
              <Errors.SuspenseBoundary>
                <Symbols
                  searchTerm={symbolSearch}
                  onSearchTermChange={setSymbolSearch}
                />
              </Errors.SuspenseBoundary>
            </Tabs.Content>
            <Tabs.Content itemKey="properties">
              <Errors.SuspenseBoundary>
                <Properties />
              </Errors.SuspenseBoundary>
            </Tabs.Content>
            <Tabs.Content itemKey="control">
              <Errors.SuspenseBoundary>
                <Control />
              </Errors.SuspenseBoundary>
            </Tabs.Content>
          </>
        ) : (
          <Tabs.Content>
            <NotEditable />
          </Tabs.Content>
        )}
      </Tabs.Frame>
    </Base.Content>
  );
};

export const Toolbar = (): ReactElement => {
  const { key } = Panel.useTabResource();
  return (
    <Schematic.Suspended schematicKey={key}>
      <Schematic.DragScope>
        <Internal />
      </Schematic.DragScope>
    </Schematic.Suspended>
  );
};
