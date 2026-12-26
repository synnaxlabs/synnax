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
  Access,
  Color,
  Panel as PPanel,
  Properties,
  Readout,
  Staleness,
  Table,
  Value,
} from "@synnaxlabs/pluto";
import { type color, deep, type text } from "@synnaxlabs/x";
import { type ReactElement, useEffect } from "react";
import type { z } from "zod";

import {
  BordersSection,
  colorRefs,
  FillField,
  setColors,
  TableForm,
} from "@/feature/table/Format";
import { SizeSection } from "@/feature/table/Size";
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
  const canEdit = hasUpdatePermission && editable;
  const selectedCellKeys = Session.Table.useSelectSelectedCellKeys();
  const cellsByKey = Table.useCells({ cellKeys: selectedCellKeys });
  const liveCellCount = cellsByKey.size;
  const singleSelectedKey =
    liveCellCount === 1 ? (cellsByKey.keys().next().value ?? null) : null;
  const selectedCellPos = Table.useCellPosition({ cellKey: singleSelectedKey ?? "" });
  const variants = new Set(Array.from(cellsByKey.values(), ({ variant }) => variant));
  const variant = variants.size === 1 ? variants.values().next().value : undefined;
  return (
    <Base.Content>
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
          {canEdit && liveCellCount > 0 && (
            <Variant value={variant} cells={cellsByKey} />
          )}
        </Flex.Box>
        <Flex.Box x className={CSS.BE("table", "toolbar-buttons")} gap="small">
          <Export.ToolbarButton id={table.resourceID(key)} />
          <Core.CopyLinkToolbarButton name={name} resourceID={table.resourceID(key)} />
        </Flex.Box>
      </Base.Header>
      <Flex.Box full className={CSS.BE("table", "toolbar-content")}>
        {!canEdit ? (
          <NotEditableContent name={name} />
        ) : liveCellCount === 0 ? (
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
      </Flex.Box>
    </Base.Content>
  );
};

interface VariantProps {
  /** The shared variant of the selected cells, or undefined when they disagree. */
  value?: Table.Cell.Variant;
  /** The selected cells by key. */
  cells: ReadonlyMap<string, Table.Cell.Config>;
}

const Variant = ({ value, cells }: VariantProps): ReactElement => {
  const rows = Table.useRows();
  const columns = Table.useColumns();
  const dispatch = Table.useSingleDispatch();
  const handleChange = (next: Table.Cell.Variant): void =>
    dispatch(buildVariantSwapActions(cells, next, rows, columns));
  const spec = value == null ? null : Table.Cell.REGISTRY[value];
  return (
    <Flex.Box x align="center" gap="small" className={CSS.BE("table", "variant")}>
      <Text.Text level="p" weight={500} color={10}>
        {spec == null ? (
          "Mixed"
        ) : (
          <>
            <spec.Icon />
            {spec.name}
          </>
        )}
      </Text.Text>
      <Table.Cell.ChangeVariant value={value} onChange={handleChange} />
    </Flex.Box>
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

// buildVariantSwapActions returns one setCell action per cell whose variant
// differs from the target. Compatible fields survive the swap. A column that is too
// narrow for the target widens.
const buildVariantSwapActions = (
  cells: Iterable<[string, Table.Cell.Config]>,
  variant: Table.Cell.Variant,
  rows: Table.RowLayout[],
  columns: table.Column[],
): table.Action[] => {
  const actions: table.Action[] = [];
  const { minWidth } = Table.Cell.REGISTRY[variant];
  const widened = new Set<string>();
  for (const [key, cell] of cells) {
    if (cell.variant === variant) continue;
    const position = Table.findCellPosition(rows, key);
    const column = position == null ? undefined : columns.at(position.x);
    if (
      minWidth != null &&
      column != null &&
      column.size < minWidth &&
      !widened.has(column.key)
    ) {
      widened.add(column.key);
      actions.push(table.resizeCol({ key: column.key, size: minWidth }));
    }
    const config = Table.Cell.changeConfig(cell, variant);
    actions.push(table.setCell({ cell: { key, config } }));
  }
  return actions;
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
  const hasUpdatePermission = Access.useUpdateGranted(table.resourceID(key));
  const isAcquired = Session.Table.useSelectControlIsAcquired();
  const action = isAcquired ? "Release control and enable editing" : "Enable editing";
  return (
    <Empty.Action
      message={`${name} is not editable`}
      action={hasUpdatePermission ? action : undefined}
      onClick={() => dispatch(Session.Table.setEditable({ key, editable: true }))}
    />
  );
};

const FIELDS = MultiEdit.fieldsByVariant(table.CELL_CONFIG_SCHEMAS);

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
    fields: FIELDS,
    onChange: (updates) => dispatch(toActions(updates)),
  });

  const fillOf = new Map(
    formats.flatMap(({ cells }) => cells.map((c) => [c.key, c.fillColor])),
  );
  const configRefs = Array.from(cellsByKey).flatMap(([key, cell]) =>
    MultiEdit.colorRefs(key, cell, COLOR_FIELDS),
  );
  const handleColors = (refs: MultiEdit.ColorRef[], value: clientColor.Ref): void => {
    const actions = setColors(formats, cellKeys, refs, value);
    MultiEdit.selection({
      configs: cellsByKey,
      fields: FIELDS,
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
  const readouts = Array.from(cellsByKey.values()).filter(
    (cell) => cell.variant === "readout",
  );
  const kinds = Readout.useKinds(readouts);
  // Only a number draws a redline.
  const hasRedline =
    readouts.length === cellsByKey.size && kinds.every((kind) => kind === "number");
  if (hasRedline) tabs.push("redline");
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
      {hasRedline && (
        <Tabs.Content itemKey="redline">
          <Form.Sections x>
            <RedlineSections selection={selection} />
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
}

// Shows the bands that every cell holds, or no bands marked Mixed. A band edit sets
// the bands of every cell, and an option edit keeps each cell's own bands.
const RedlineSections = ({ selection }: RedlineSectionsProps): ReactElement => {
  const redlines = selection.values("redline").map((r) => r ?? EMPTY_REDLINE);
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
        actions={
          mixed && (
            <Text.Text level="small" color={9}>
              Mixed
            </Text.Text>
          )
        }
      />
    </Form.Form>
  );
};
