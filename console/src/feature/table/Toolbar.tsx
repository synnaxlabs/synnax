// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/table/Table.css";

import { type color, table } from "@synnaxlabs/client";
import { Breadcrumb } from "@synnaxlabs/lyra/breadcrumb";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Theming } from "@synnaxlabs/lyra/theming";
import {
  Access,
  Color,
  Panel as PPanel,
  Properties,
  Staleness,
  Table,
} from "@synnaxlabs/pluto";
import { deep, type text } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Category } from "@/feature/table/category";
import { Cells } from "@/feature/table/Cells";
import {
  BordersSection,
  colorRefs,
  FillField,
  setColors,
  TableForm,
} from "@/feature/table/Format";
import { SizeSection } from "@/feature/table/Size";
import { useChanging } from "@/feature/table/useChanging";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Enumeration } from "@/platform/enumeration";
import { Export } from "@/platform/export";
import { MultiEdit } from "@/platform/multiedit";
import type { Panel } from "@/platform/panel";
import { Toolbar as Base } from "@/platform/toolbar";
import { Session } from "@/session";

const path = deep.path<{ variant: Table.Cell.Variant }>();

const Internal = (): ReactElement => {
  const key = Table.useKey();
  const name = Table.useName();
  const editable = Session.Table.useSelectEditable();
  const hasUpdatePermission = Access.useUpdateGranted(table.resourceID(key));
  const updateDenied = Access.useUpdateDenied(table.resourceID(key));
  const canEdit = hasUpdatePermission && editable;
  const selectedCellKeys = Session.Table.useSelectSelectedCellKeys();
  const cellsByKey = Table.useCells({ cellKeys: selectedCellKeys });
  const liveCellCount = cellsByKey.size;
  const singleSelectedKey =
    liveCellCount === 1 ? (cellsByKey.keys().next().value ?? null) : null;
  const selectedCellPos = Table.useCellPosition({ cellKey: singleSelectedKey ?? "" });
  const variants = new Set(Array.from(cellsByKey.values(), ({ variant }) => variant));
  const variant = variants.size === 1 ? variants.values().next().value : undefined;
  const dispatch = Session.useDispatch();
  const tab = Session.Table.useSelectToolbarTab();
  const changing = useChanging();
  const handleTabChange = (next: string): void => {
    dispatch(
      Session.Table.selectToolbarTab({
        key,
        tab: Session.Table.toolbarTabZ.parse(next),
      }),
    );
  };
  return (
    <Base.Content compact={updateDenied}>
      <Tabs.Frame value={tab} onChange={handleTabChange} grow>
        <Base.Header bordered={!updateDenied}>
          <Flex.Box x align="center">
            <Breadcrumb.Breadcrumb>
              <Base.TitleSegment>
                <Icon.Table />
                {name}
              </Base.TitleSegment>
              {selectedCellPos != null && (
                <Breadcrumb.Segment color={9}>
                  Cell {Table.getCellColumn(selectedCellPos.x)}
                  {selectedCellPos.y + 1}
                </Breadcrumb.Segment>
              )}
              {liveCellCount > 1 && (
                <Breadcrumb.Segment color={9}>{liveCellCount} cells</Breadcrumb.Segment>
              )}
            </Breadcrumb.Breadcrumb>
            {canEdit && liveCellCount > 0 && (
              <Base.Change
                noun="cell type"
                name={variant == null ? "Mixed" : Table.Cell.REGISTRY[variant].name}
                changing={changing}
                onChangingChange={(changing) =>
                  handleTabChange(changing ? "cells" : "properties")
                }
              />
            )}
          </Flex.Box>
          <Flex.Box x align="center" empty>
            {updateDenied && <Base.Message>{name} is not editable</Base.Message>}
            <Flex.Box x className={CSS.BE("table", "toolbar-buttons")} gap="small">
              <Export.ToolbarButton id={table.resourceID(key)} />
              <Core.CopyLinkToolbarButton
                name={name}
                resourceID={table.resourceID(key)}
              />
            </Flex.Box>
            {canEdit && (
              <Tabs.Selector>
                <Tabs.Tab itemKey="cells">Cells</Tabs.Tab>
                <Tabs.Tab itemKey="properties">Properties</Tabs.Tab>
              </Tabs.Selector>
            )}
          </Flex.Box>
        </Base.Header>
        {canEdit ? (
          <>
            <Tabs.Content itemKey="cells">
              <Cells />
            </Tabs.Content>
            <Tabs.Content itemKey="properties">
              {liveCellCount === 0 ? (
                <TableForm />
              ) : singleSelectedKey != null ? (
                // A variant's form holds that variant's config, so a swap remounts it.
                <CellForm
                  key={`${singleSelectedKey}:${variant}`}
                  cellKey={singleSelectedKey}
                />
              ) : (
                <MultiCellForm cellKeys={selectedCellKeys} />
              )}
            </Tabs.Content>
          </>
        ) : (
          hasUpdatePermission && (
            <Tabs.Content>
              <NotEditableContent name={name} />
            </Tabs.Content>
          )
        )}
      </Tabs.Frame>
    </Base.Content>
  );
};

export const Toolbar: Panel.Toolbar = () => {
  const { key } = PPanel.useTabResource();
  return (
    <Table.Suspended tableKey={key}>
      <Enumeration.CreatePromptProvider>
        <Internal />
      </Enumeration.CreatePromptProvider>
    </Table.Suspended>
  );
};

const useFormatOf = (cellKey: string): Table.CellFormat | undefined => {
  const rows = Table.useFormats();
  return rows.flatMap(({ cells }) => cells).find(({ key }) => key === cellKey);
};

// The selected tab belongs to the table, so it stays when the selection changes.
const usePropertiesTab = (): Properties.SelectionProps => {
  const key = Table.useKey();
  const dispatch = Session.useDispatch();
  const tab = Session.Table.useSelectPropertiesTab({ key });
  const onTabChange = (tab: Properties.TabKey) =>
    dispatch(Session.Table.setPropertiesTab({ key, tab }));
  return { tab, onTabChange };
};

interface CellFormProps {
  cellKey: string;
}

const CellForm = ({ cellKey }: CellFormProps): ReactElement => {
  const tabProps = usePropertiesTab();
  const { form } = Table.useCellForm({ cellKey });
  const variant = Form.useFieldValue(path.variant, { ctx: form });
  const C = Table.Cell.REGISTRY[variant];
  const format = useFormatOf(cellKey);
  const resolve = Color.useResolve();
  const cellKeys = [cellKey];
  return (
    <Form.Form<typeof Table.Cell.configZ> {...form}>
      <C.Form
        {...tabProps}
        fill={resolve(format?.fillColor)}
        fillField={<FillField cellKeys={cellKeys} />}
        bordersSection={<BordersSection cellKeys={cellKeys} />}
        sizeSection={<SizeSection cellKeys={cellKeys} />}
      />
    </Form.Form>
  );
};

interface NotEditableContentProps {
  name: string;
}

const NotEditableContent = ({ name }: NotEditableContentProps): ReactElement => {
  const key = Table.useKey();
  const dispatch = Session.useDispatch();
  const isAcquired = Session.Table.useSelectControlIsAcquired();
  return (
    <Empty.Action
      message={`${name} is not editable`}
      action={isAcquired ? "Release control and enable editing" : "Enable editing"}
      onClick={() => dispatch(Session.Table.setEditable({ key, editable: true }))}
    />
  );
};

// Every stored color field that Selection lists.
const COLOR_FIELDS = ["textColor", "fillColor", "stalenessColor"] as const;

type ConfigUpdate = MultiEdit.Update<Table.Cell.Config>;

interface MultiCellFormProps {
  cellKeys: string[];
}

const MultiCellForm = ({ cellKeys }: MultiCellFormProps): ReactElement => {
  const cellsByKey = Table.useCells({ cellKeys });
  const tabProps = usePropertiesTab();
  const dispatch = Table.useSingleDispatch();
  const setChanged = Table.useSetChanged();
  const theme = Theming.use();
  const resolve = Color.useResolve();
  const formats = Table.useFormats();
  const toActions = (updates: ConfigUpdate[]): table.Action[] =>
    setChanged(
      updates.map(({ key, base, next }) => ({
        key,
        base,
        next: Table.Cell.configZ.parse(next),
      })),
    );

  // One dispatch per change so undo collapses to one step.
  const selection = MultiEdit.selection({
    configs: cellsByKey,
    fields: Category.FIELDS,
    onChange: (updates) => dispatch(toActions(updates)),
  });

  const fillOf = new Map(
    formats.flatMap(({ cells }) => cells.map((c) => [c.key, c.fillColor])),
  );
  const configRefs = Array.from(cellsByKey).flatMap(([key, cell]) =>
    MultiEdit.colorRefs(key, cell, COLOR_FIELDS),
  );
  const handleColors = (refs: MultiEdit.ColorRef[], value: color.Ref): void => {
    const actions = setColors(formats, cellKeys, refs, value);
    MultiEdit.selection({
      configs: cellsByKey,
      fields: Category.FIELDS,
      onChange: (updates) => actions.push(...toActions(updates)),
    }).setColors(
      refs.filter(({ path }) => COLOR_FIELDS.some((field) => field === path)),
      value,
    );
    dispatch(actions);
  };

  // Auto text suits the fill of its cell, so cells all on Auto share one fallback and
  // read as Auto, not Mixed.
  const textColors = selection
    .colors("textColor", (_, key) =>
      Table.Cell.colorFallbacks.textColor(theme, resolve(fillOf.get(key))),
    )
    .map((v, _, all) => ({ ...v, fallback: all[0].fallback }));
  const timeouts = selection.values("stalenessTimeout");
  const precisions = selection.values("precision").map((p) => p ?? 2);
  const levels = selection.values("level");
  const tabs: Properties.TabKey[] = ["arrange", "style"];
  if (timeouts.length > 0 || precisions.length > 0) tabs.push("telemetry");
  const reach = ({ length }: unknown[]): ReactElement => (
    <MultiEdit.Reach count={length} total={cellsByKey.size} />
  );
  return (
    <Properties.Tabs tabs={tabs} {...tabProps}>
      <Tabs.Content itemKey="arrange">
        <Form.Sections x>
          <SizeSection cellKeys={cellKeys} />
        </Form.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="style">
        <Form.Sections x>
          <MultiEdit.ColorsSection>
            {selection.has("textColor") && (
              <MultiEdit.ColorField
                label="Text"
                values={textColors}
                onChange={(c) => selection.set("textColor", c)}
              />
            )}
            <FillField cellKeys={cellKeys} />
            {selection.has("fillColor") && (
              <MultiEdit.ColorField
                label="Control"
                values={selection.colors("fillColor", () =>
                  Table.Cell.colorFallbacks.controlColor(theme),
                )}
                onChange={(c) => selection.set("fillColor", c)}
              />
            )}
            <MultiEdit.SelectionColors
              refs={[...configRefs, ...colorRefs(formats, cellKeys)]}
              onChange={handleColors}
            />
          </MultiEdit.ColorsSection>
          <BordersSection cellKeys={cellKeys} />
          {levels.length > 0 && (
            <Form.Section title="Text" actions={reach(levels)}>
              <Input.Item label="Size" padHelpText={false}>
                <Select.Text.Level
                  value={MultiEdit.common(levels)}
                  onChange={(level: text.Level) => selection.set("level", level)}
                />
              </Input.Item>
              {selection.has("weight") && (
                <Input.Item label="Weight" padHelpText={false}>
                  <Select.Text.Weight
                    value={MultiEdit.common(selection.values("weight"))}
                    onChange={(weight: number) => selection.set("weight", weight)}
                  />
                </Input.Item>
              )}
              {selection.has("align") && (
                <Input.Item label="Alignment" padHelpText={false}>
                  <Select.Flex.Alignment
                    value={MultiEdit.common(selection.values("align"))}
                    onChange={(align: Flex.Alignment) => selection.set("align", align)}
                  />
                </Input.Item>
              )}
            </Form.Section>
          )}
        </Form.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="telemetry">
        <Form.Sections x>
          {timeouts.length > 0 && (
            <MultiEdit.StalenessSection
              actions={reach(timeouts)}
              mixed={MultiEdit.common(timeouts) == null}
              timeout={selection.first("stalenessTimeout")}
              onTimeoutChange={(v) => selection.set("stalenessTimeout", v)}
            >
              {selection.has("stalenessColor") && (
                <MultiEdit.ColorField
                  label="Color"
                  values={selection.colors("stalenessColor", () =>
                    Staleness.resolveColor(undefined, theme),
                  )}
                  onChange={(c) => selection.set("stalenessColor", c)}
                />
              )}
            </MultiEdit.StalenessSection>
          )}
          {precisions.length > 0 && (
            <MultiEdit.NumberFormatSection
              actions={reach(precisions)}
              mixed={{
                notation: MultiEdit.common(selection.values("notation")) == null,
                precision: MultiEdit.common(precisions) == null,
              }}
              notation={selection.first("notation")}
              precision={selection.first("precision")}
              onNotationChange={(v) => selection.set("notation", v)}
              onPrecisionChange={(v) => selection.set("precision", v)}
            />
          )}
        </Form.Sections>
      </Tabs.Content>
    </Properties.Tabs>
  );
};
