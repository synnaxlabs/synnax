// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type label, lineplot, ranger } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Access, Color, Label as PLabel, Ranger } from "@synnaxlabs/pluto";
import { color } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement } from "react";

import { ContextMenu } from "@/feature/range/overview/ContextMenu";
import { CSS } from "@/platform/css";
import { Label } from "@/platform/label";
import { Range } from "@/platform/range";
import { RecordPage } from "@/platform/record-page";

const path = Ranger.formPath;

interface RangeKeyProps {
  rangeKey: ranger.Key;
}

const ParentCrumb = ({ rangeKey }: RangeKeyProps): ReactElement | null => {
  const range = Ranger.useResult({ key: rangeKey }).data;
  const open = Range.useOpen();
  const resolve = Color.useResolve();
  if (range == null) return null;
  const crumb = resolve(range.color);
  return (
    <RecordPage.Crumb
      itemKey={range.key}
      icon={
        <span
          className={CSS.BE("range-overview", "crumb-color")}
          style={
            crumb == null
              ? undefined
              : ({ "--console-range-color": color.hex(crumb) } as CSSProperties)
          }
        />
      }
      onClick={() => open(range.key)}
    >
      {range.name}
    </RecordPage.Crumb>
  );
};

/** The parents above a range, each with the separator after it. */
const Ancestors = ({ rangeKey }: RangeKeyProps): ReactElement | null => {
  const parent = Ranger.useResult({ key: rangeKey }).data?.parent;
  if (parent == null) return null;
  return (
    <>
      <Ancestors rangeKey={parent} />
      <ParentCrumb rangeKey={parent} />
      <RecordPage.CrumbSeparator />
    </>
  );
};

interface ParentSelectProps {
  range: ranger.Range;
}

/** The dialog reads every range nested in the range, so it mounts only while open. */
const OpenParentDialog = ({ range }: ParentSelectProps): ReactElement | null => {
  const { visible } = Dialog.useContext();
  return visible ? <Range.ParentDialog ranges={[range]} /> : null;
};

/**
 * Changes the parent in place. The frame wraps the parent, so the dialog opens under
 * the name that it changes.
 */
const ParentSelect = ({ range }: ParentSelectProps): ReactElement => {
  const { parent } = range;
  return (
    <Dialog.Frame className={CSS.BE("range-overview", "parent")}>
      <Flex.Box x align="center" gap="tiny" full="x">
        {parent != null && <ParentCrumb rangeKey={parent} />}
        <Dialog.Trigger
          hideCaret
          variant="text"
          size="small"
          textColor={9}
          gap="small"
          className={
            parent == null ? undefined : CSS.BE("range-overview", "parent-select")
          }
          tooltip={parent == null ? undefined : "Set parent"}
          tooltipLocation="bottom"
          aria-label={parent == null ? undefined : "Set parent"}
        >
          {parent == null ? (
            <>
              <Icon.Add />
              Parent
            </>
          ) : (
            <Icon.Caret.Down />
          )}
        </Dialog.Trigger>
      </Flex.Box>
      <OpenParentDialog range={range} />
    </Dialog.Frame>
  );
};

interface ParentsProps {
  range: ranger.Range;
  canEdit: boolean;
}

/** The parents of a range, the nearest last. A person who can edit changes that one. */
const Parents = ({ range, canEdit }: ParentsProps): ReactElement => (
  <>
    {range.parent != null && <Ancestors rangeKey={range.parent} />}
    {canEdit ? (
      <ParentSelect range={range} />
    ) : (
      range.parent != null && <ParentCrumb rangeKey={range.parent} />
    )}
  </>
);

const Labels = ({ rangeKey, preview }: RangeKeyProps & { preview: boolean }) => {
  const value = Ranger.useResult({ key: rangeKey }).data?.labels ?? [];
  const { update } = PLabel.useEditFor();
  const handleChange = (next: label.Key[]): void =>
    update({
      id: ranger.resourceID(rangeKey),
      added: next.filter((key) => !value.includes(key)),
      removed: value.filter((key) => !next.includes(key)),
    });
  return (
    <Label.SelectMultiple
      variant="floating"
      className={CSS.BE("range-overview", "labels-select")}
      value={value}
      onChange={handleChange}
      preview={preview}
      triggerProps={{ variant: "text", "aria-label": "Labels" }}
    />
  );
};

interface SwatchProps {
  range: ranger.Range;
  preview: boolean;
}

const Swatch = ({ range, preview }: SwatchProps): ReactElement => {
  const { update } = Ranger.useSetColor();
  const { colors } = Theming.use();
  return (
    <Color.Swatch
      variant="shadow"
      value={range.color}
      fallback={colors.gray.l8}
      onChange={preview ? undefined : (color) => update({ key: range.key, color })}
      onlyChangeOnBlur
      tooltip="Color"
      aria-label="Color"
      className={CSS.BE("range-overview", "color")}
    />
  );
};

export interface HeaderProps {
  range: ranger.Range;
}

export const Header = ({ range }: HeaderProps): ReactElement => {
  const rangeKey = range.key;
  const canEdit = Access.useUpdateGranted(ranger.resourceID(rangeKey));
  const canPlot = Access.useCreateGranted(lineplot.TYPE_RESOURCE_ID);
  const parent = Ranger.useResultParent({ key: rangeKey }).data;
  const { form } = Ranger.useForm({
    query: { key: rangeKey },
    mode: canEdit ? "normal" : "preview",
  });
  const plot = Range.useAddToNewPlot();
  const nameRef = RecordPage.useNameRef();
  return (
    <Form.Form<typeof Ranger.formSchema> {...form}>
      <RecordPage.Header
        crumbs={
          range.parent == null && !canEdit ? undefined : (
            <Parents range={range} canEdit={canEdit} />
          )
        }
        actions={
          <>
            {canPlot && (
              <>
                <Button.Button
                  variant="outlined"
                  gap="small"
                  onClick={() => plot([rangeKey])}
                >
                  <Icon.LinePlot />
                  Plot
                </Button.Button>
                <Divider.Divider y />
              </>
            )}
            <RecordPage.More aria-label="Range actions">
              <ContextMenu keys={[rangeKey]} pageKey={rangeKey} />
            </RecordPage.More>
            <Range.FavoriteButton range={range} size="medium" />
          </>
        }
      >
        <Form.TextField
          path={path.name}
          showLabel={false}
          className={CSS.BE("record-page", "name")}
          inputProps={{
            ref: nameRef,
            variant: "text",
            level: "h1",
            placeholder: "Name",
            onlyChangeOnBlur: true,
            resetOnBlurIfEmpty: true,
          }}
          padHelpText={false}
        />
        <Form.Field path={path.timeRange} padHelpText={false} showLabel={false}>
          {(p) => (
            <Ranger.Timeline
              level="p"
              variant="shadow"
              className={CSS.BE("range-overview", "timeline")}
              parent={parent?.timeRange.string}
              {...p}
            />
          )}
        </Form.Field>
        <Flex.Box x align="center" gap="small">
          <Swatch range={range} preview={!canEdit} />
          <Labels rangeKey={rangeKey} preview={!canEdit} />
        </Flex.Box>
      </RecordPage.Header>
    </Form.Form>
  );
};
