// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/table/Table.css";

import { type color as clientColor, table } from "@synnaxlabs/client";
import { Breadcrumb } from "@synnaxlabs/lyra/breadcrumb";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming } from "@synnaxlabs/lyra/theming";
import {
  Color,
  Panel as PPanel,
  Properties,
  Readout,
  Table,
  Text as PText,
  Value,
} from "@synnaxlabs/pluto";
import { type color, deep, type text } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useEffect } from "react";
import type { z } from "zod";

import { Category } from "@/feature/table/category";
import { Cells } from "@/feature/table/Cells";
import {
  AlignField,
  BordersSection,
  colorRefs,
  FillField,
  setColors,
  TableForm,
} from "@/feature/table/Format";
import { SizeSection } from "@/feature/table/Size";
import { useChanging } from "@/feature/table/useChanging";
import { useView } from "@/feature/table/view";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Enumeration } from "@/platform/enumeration";
import { Export } from "@/platform/export";
import { MultiEdit } from "@/platform/multiedit";
import type { Panel } from "@/platform/panel";
import { Toolbar as Base } from "@/platform/toolbar";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

const path = deep.path<{ variant: Table.Cell.Variant }>();

const Internal = (): ReactElement => {
  const key = Table.useKey();
  const name = Table.useName();
  const { editing } = useView();
  const selectedCellKeys = Session.Table.useSelectSelectedCellKeys();
  const cellsByKey = Table.useCells({
    cellKeys: Table.Merge.useShown({ cellKeys: selectedCellKeys }),
  });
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
    <Base.Content>
      <Tabs.Frame value={tab} onChange={handleTabChange} grow>
        <Base.Header>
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
            {editing && liveCellCount > 0 && (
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
            <Flex.Box x className={CSS.BE("table", "toolbar-buttons")} gap="small">
              <Export.ToolbarButton id={table.resourceID(key)} />
              <Core.CopyLinkToolbarButton
                name={name}
                resourceID={table.resourceID(key)}
              />
            </Flex.Box>
            {editing && (
              <Tabs.Selector>
                <Tabs.Tab itemKey="cells">Cells</Tabs.Tab>
                <Tabs.Tab itemKey="properties">Properties</Tabs.Tab>
              </Tabs.Selector>
            )}
          </Flex.Box>
        </Base.Header>
        {editing ? (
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
                  selected={selectedCellKeys}
                />
              ) : (
                <MultiCellForm cellKeys={selectedCellKeys} />
              )}
            </Tabs.Content>
          </>
        ) : (
          <Tabs.Content>
            <NotEditableContent name={name} />
          </Tabs.Content>
        )}
      </Tabs.Frame>
    </Base.Content>
  );
};

/** Gives the fields of the cells what they read from the table. */
const Providers = ({ children }: PropsWithChildren): ReactElement => (
  <PText.ProjectProvider value={Table.useProject()}>
    <Enumeration.CreatePromptProvider>{children}</Enumeration.CreatePromptProvider>
  </PText.ProjectProvider>
);

export const Toolbar: Panel.Toolbar = () => {
  const { key } = PPanel.useTabResource();
  return (
    <Table.Suspended tableKey={key}>
      <Providers>
        <Internal />
      </Providers>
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
  /** The keys of the cell, and of the cells that it is merged with. */
  selected: string[];
}

const CellForm = ({ cellKey, selected }: CellFormProps): ReactElement => {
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
        alignField={<AlignField cellKeys={cellKeys} />}
        bordersSection={<BordersSection cellKeys={selected} />}
        sizeSection={<SizeSection cellKeys={selected} />}
      />
    </Form.Form>
  );
};

interface NotEditableContentProps {
  name: string;
}

const NotEditableContent = ({ name }: NotEditableContentProps): ReactElement => {
  const { canEdit, isAcquired, toggleEditing } = useView();
  return (
    <Vis.NotEditable
      name={name}
      canEdit={canEdit}
      controlled={isAcquired}
      onEdit={toggleEditing}
    />
  );
};

// Every stored color field that Selection lists.
const COLOR_FIELDS = ["textColor", "fillColor"] as const;

type ConfigUpdate = MultiEdit.Update<Table.Cell.Config>;

interface Texted {
  key: string;
  config: Extract<Table.Cell.Config, PText.Item>;
}

const textedOf = (configs: Map<string, Table.Cell.Config>): Texted[] =>
  [...configs].flatMap(([key, config]) =>
    "textStyle" in config ? [{ key, config }] : [],
  );

interface MultiCellFormProps {
  cellKeys: string[];
}

const MultiCellForm = ({ cellKeys }: MultiCellFormProps): ReactElement => {
  const merges = Table.Merge.use();
  const shown = Table.Merge.shownOf(merges, cellKeys);
  const cellsByKey = Table.useCells({ cellKeys: shown });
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
  const handleColors = (refs: MultiEdit.ColorRef[], value: clientColor.Ref): void => {
    const actions = setColors(formats, merges, cellKeys, refs, value);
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

  const texted = textedOf(cellsByKey);
  const textFieldProps: MultiEdit.TextFieldsProps = {
    values: texted.map(({ config }) => ({
      ...config,
      // Auto text suits the fill of its cell, so cells all on Auto share one fallback
      // and read as Auto, not Mixed.
      fallback: Table.Cell.colorFallbacks.textColor(
        theme,
        resolve(fillOf.get(texted[0].key)),
      ),
    })),
    onChange: (edit) =>
      dispatch(
        toActions(
          texted.map(({ key, config }) => ({ key, base: config, next: edit(config) })),
        ),
      ),
  };
  const levels = selection.values("level");
  const tabs: Properties.TabKey[] = ["arrange", "style"];
  if (selection.has("stalenessTimeout") || selection.has("precision"))
    tabs.push("telemetry");
  const readouts = Array.from(cellsByKey).flatMap(([key, cell]) =>
    cell.variant === "readout" ? [{ key, cell }] : [],
  );
  const kinds = Readout.useKinds(readouts.map(({ cell }) => cell));
  // Only a number draws a redline.
  const numbers = readouts.filter((_, i) => kinds[i] === "number");
  const redlineSelection = MultiEdit.selection<Table.Cell.Config>({
    configs: new Map(numbers.map(({ key, cell }) => [key, cell])),
    fields: Category.FIELDS,
    onChange: (updates) => dispatch(toActions(updates)),
  });
  if (numbers.length > 0) tabs.push("redline");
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
            <FillField cellKeys={shown} />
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
              refs={[...configRefs, ...colorRefs(formats, merges, cellKeys)]}
              onChange={handleColors}
            />
          </MultiEdit.ColorsSection>
          <BordersSection cellKeys={cellKeys} />
          {texted.length > 0 && (
            <Form.Section
              title="Text"
              actions={
                <MultiEdit.Reach count={texted.length} total={cellsByKey.size} />
              }
            >
              <MultiEdit.TextFields {...textFieldProps} />
              <AlignField cellKeys={shown} />
            </Form.Section>
          )}
          {levels.length > 0 && (
            <Form.Section
              title="Setpoint"
              actions={
                <MultiEdit.Reach count={levels.length} total={cellsByKey.size} />
              }
            >
              <Input.Item label="Size" padHelpText={false}>
                <Select.Text.Level
                  value={MultiEdit.common(levels)}
                  onChange={(level: text.Level) => selection.set("level", level)}
                />
              </Input.Item>
            </Form.Section>
          )}
        </Form.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="telemetry">
        <Form.Sections x>
          <MultiEdit.TelemetrySections selection={selection} total={cellsByKey.size} />
        </Form.Sections>
      </Tabs.Content>
      {numbers.length > 0 && (
        <Tabs.Content itemKey="redline">
          <Form.Sections x>
            <RedlineSections selection={redlineSelection} total={cellsByKey.size} />
          </Form.Sections>
        </Tabs.Content>
      )}
    </Properties.Tabs>
  );
};

interface RedlineValues {
  redline: color.Scale;
}

const redlinePath = deep.path<RedlineValues>();

const EMPTY_REDLINE: color.Scale = { bands: [], smooth: false };

const SYNC = { notifyOnChange: false, markTouched: false };

const BANDS_PATH = String(redlinePath.redline.bands);

// A band's key and its place in the stored list do not change what it means, so
// redlines with the same bands are equal.
const bandsOf = ({ bands }: color.Scale) =>
  bands
    .map(({ key: _, ...band }) => band)
    .toSorted((a, b) => a.threshold - b.threshold);

interface RedlineSectionsProps {
  selection: MultiEdit.Selection<Table.Cell.Config>;
  /** How many cells the whole selection holds. */
  total: number;
}

// Shows the bands that every cell holds, or no bands marked Mixed. A band edit sets
// the bands of every cell, and an option edit keeps each cell's own bands.
const RedlineSections = ({ selection, total }: RedlineSectionsProps): ReactElement => {
  const redlines = selection.values("redline").map((r) => r ?? EMPTY_REDLINE);
  const reach = <MultiEdit.Reach count={redlines.length} total={total} />;
  const mixed = MultiEdit.common(redlines.map(bandsOf)) == null;
  const smooth = MultiEdit.common(redlines.map((r) => r.smooth));
  const redline: color.Scale = {
    bands: mixed ? [] : redlines[0].bands,
    smooth: smooth ?? false,
  };
  const form = Form.use<z.ZodType<RedlineValues>>({
    values: { redline },
    onChange: ({ values, path }) =>
      path.startsWith(BANDS_PATH)
        ? selection.update("redline", (r) => ({
            ...(r ?? EMPTY_REDLINE),
            bands: values.redline.bands,
          }))
        : selection.update("redline", (r) => ({
            ...values.redline,
            bands: (r ?? EMPTY_REDLINE).bands,
          })),
  });
  useEffect(() => {
    if (!deep.equal(form.get(redlinePath.redline).value, redline))
      form.set(redlinePath.redline, redline, SYNC);
  });
  return (
    <Form.Form<z.ZodType<RedlineValues>> {...form}>
      <Value.RedlineSections
        path={redlinePath.redline}
        smoothMixed={smooth == null}
        optionsActions={reach}
        bandsActions={
          <>
            {reach}
            {mixed && (
              <Text.Text level="small" color={9}>
                Mixed
              </Text.Text>
            )}
          </>
        }
      />
    </Form.Form>
  );
};
