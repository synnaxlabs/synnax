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
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Text } from "@synnaxlabs/lyra/text";
import { Panel as PlutoPanel, Schematic } from "@synnaxlabs/pluto";
import { type ReactElement, useState } from "react";

import { Symbol } from "@/feature/schematic/symbol";
import { Control } from "@/feature/schematic/toolbar/Control";
import { Properties } from "@/feature/schematic/toolbar/Properties";
import {
  useChangeableSymbols,
  useSymbolName,
} from "@/feature/schematic/toolbar/selection";
import {
  Symbols,
  type SymbolsChangeProps,
  SymbolSearch,
} from "@/feature/schematic/toolbar/Symbols";
import { useConfirmChange } from "@/feature/schematic/toolbar/useConfirmChange";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Errors } from "@/platform/errors";
import { Export } from "@/platform/export";
import { Toolbar as Base } from "@/platform/toolbar";
import { Session } from "@/session";

const NotEditableContent = (): ReactElement => {
  const key = Schematic.useKey();
  const dispatch = Session.useDispatch();
  const controlState = Session.Schematic.useSelectControlStatus();
  const { canEdit } = Session.Schematic.useSelectEditable();
  const name = Schematic.useName();
  return (
    <Empty.Action
      message={`${name} is not editable`}
      action={
        canEdit
          ? controlState === "acquired"
            ? "Release control and enable editing"
            : "Enable editing"
          : undefined
      }
      onClick={() => {
        dispatch(Session.Schematic.setEditable({ key, editable: true }));
      }}
    />
  );
};

interface SymbolSummaryProps {
  name: string;
  changing: boolean;
  onChangingChange: (changing: boolean) => void;
  /** Opens the symbol in the editor, for a symbol that the user made. */
  onEdit?: () => void;
}

const SymbolSummary = ({
  name,
  changing,
  onChangingChange,
  onEdit,
}: SymbolSummaryProps): ReactElement => (
  <Flex.Box x align="center" gap="small" className={CSS.BE("schematic", "symbol")}>
    {changing ? (
      <>
        <Flex.Box
          x
          align="center"
          gap="small"
          className={CSS.BE("schematic", "change")}
        >
          <Text.Text level="small" weight={500} color={11}>
            Changing {name}
          </Text.Text>
          <Text.Text level="small" color={9}>
            Click a symbol to change to it
          </Text.Text>
        </Flex.Box>
        <Button.Button
          variant="outlined"
          size="small"
          aria-label="Cancel symbol change"
          onClick={() => onChangingChange(false)}
        >
          Cancel
        </Button.Button>
      </>
    ) : (
      <>
        <Text.Text level="small" color={9}>
          Symbol
        </Text.Text>
        <Text.Text
          level="p"
          weight={500}
          color={10}
          className={CSS.BE("schematic", "symbol-name")}
        >
          {name}
        </Text.Text>
        <Button.Button
          variant="text"
          size="small"
          textColor="var(--pluto-primary-p1)"
          aria-label="Change symbol"
          tooltip="Change to another symbol"
          onClick={() => onChangingChange(true)}
        >
          Change
        </Button.Button>
        {onEdit != null && (
          <Button.Button
            variant="text"
            size="small"
            textColor="var(--pluto-primary-p1)"
            aria-label="Edit symbol"
            tooltip="Edit the symbol for every node that draws it"
            onClick={onEdit}
          >
            Edit
          </Button.Button>
        )}
      </>
    )}
  </Flex.Box>
);

const nameOf = (config: Schematic.ElementConfig): string | null => {
  const name = Schematic.Edge.isConfig(config)
    ? config.label.text
    : "label" in config
      ? config.label?.label
      : undefined;
  return name == null || name === "" ? null : name;
};

const Internal = (): ReactElement => {
  const key = Schematic.useKey();
  const dispatch = Session.useDispatch();
  const activeTab = Session.Schematic.useSelectActiveToolbarTab();
  const name = Schematic.useName();
  const { isCurrentlyEditable, canEdit } = Session.Schematic.useSelectEditable();
  const selected = Session.Schematic.useSelectSelected();
  const changeable = useChangeableSymbols(selected);
  // Another client can edit the configs while the confirm asks, so it reads them again.
  const changeableRef = useSyncedRef(changeable);
  const current = useSymbolName(changeable);
  const changing = Session.Schematic.useSelectChanging();
  const changeSymbol = Schematic.useChangeSymbol();
  const confirmChange = useConfirmChange();
  const openEditor = Symbol.Edit.useModal();
  const handleError = Status.useErrorHandler();
  const [symbolSearch, setSymbolSearch] = useState("");
  const searchShown = isCurrentlyEditable && activeTab === "symbols";
  // The search starts empty each time the Symbols tab shows.
  if (!searchShown && symbolSearch !== "") setSymbolSearch("");
  const setChanging = (changing: boolean) =>
    dispatch(Session.Schematic.setChanging({ key, changing }));
  const singleSelectedConfig = Schematic.useElementConfig({
    elKey: selected.length === 1 ? selected[0] : "",
  });
  // An alias has no item of its own, so the item that it stands for shows as current.
  const marked =
    current.symbol == null
      ? undefined
      : (Schematic.Node.ALIASES.get(current.symbol) ?? current.symbol);
  const change: SymbolsChangeProps | undefined = changing
    ? {
        value: marked,
        onChange: (input, spec) => {
          handleError(async () => {
            if (!(await confirmChange(() => changeableRef.current, input, spec)))
              return;
            changeSymbol([...changeableRef.current.keys()], input, spec);
            setChanging(false);
          }, "Failed to change symbol");
        },
      }
    : undefined;
  const singleSelectedName =
    selected.length === 1 && singleSelectedConfig != null
      ? nameOf(singleSelectedConfig)
      : null;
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
              </Base.TitleSegment>
              {singleSelectedName !== null && (
                <Breadcrumb.Segment weight={400} color={9} level="small">
                  {singleSelectedName}
                </Breadcrumb.Segment>
              )}
            </Breadcrumb.Breadcrumb>
            {searchShown && (
              <SymbolSearch value={symbolSearch} onChange={setSymbolSearch} />
            )}
            {isCurrentlyEditable && changeable.size > 0 && (
              <SymbolSummary
                name={current.name}
                changing={changing}
                onChangingChange={setChanging}
                onEdit={
                  current.custom == null
                    ? undefined
                    : () => openEditor({ symbolKey: current.custom })
                }
              />
            )}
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
              <Tabs.Selector className={CSS.BE("schematic", "toolbar", "tab-selector")}>
                <Tabs.Tab itemKey="symbols">Symbols</Tabs.Tab>
                <Tabs.Tab itemKey="properties">Properties</Tabs.Tab>
                <Tabs.Tab itemKey="control">Control</Tabs.Tab>
              </Tabs.Selector>
            )}
          </Flex.Box>
        </Base.Header>
        {isCurrentlyEditable ? (
          <>
            <Tabs.Content itemKey="symbols">
              <Errors.SuspenseBoundary>
                <Symbols
                  change={change}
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
            <NotEditableContent />
          </Tabs.Content>
        )}
      </Tabs.Frame>
    </Base.Content>
  );
};

export const Toolbar = (): ReactElement => {
  const { key } = PlutoPanel.useTabResource();
  return (
    <Schematic.Suspended schematicKey={key}>
      <Schematic.DragScope>
        <Internal />
      </Schematic.DragScope>
    </Schematic.Suspended>
  );
};
