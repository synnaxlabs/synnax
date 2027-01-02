// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource, schematic } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Form as Base } from "@synnaxlabs/lyra/form";
import type { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color, deep } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { Color } from "@/color";
import { Project } from "@/project";
import { Resource } from "@/resource";
import { Form } from "@/schematic/node/common/form";
import { Label } from "@/schematic/node/common/label";
import { Orientation } from "@/schematic/node/common/orientation";
import { PAGE_ICONS } from "@/schematic/node/general/offPageReference/config";
import type { ColorFallbacks, FormProps } from "@/schematic/node/spec";
import { Synnax } from "@/synnax";
import { Text } from "@/text";

const path = deep.path<schematic.OffPageReferenceNodeConfig>();

export const colorFallbacks = {
  fillColor: Form.defaultFallback,
} satisfies ColorFallbacks;

const ClickMode = ({
  value,
  onChange,
}: {
  value: boolean;
  onChange: (v: boolean) => void;
}): ReactElement => {
  const handleChange = (v: string) => onChange(v === "single");
  return (
    <Select.Buttons value={value ? "single" : "double"} onChange={handleChange}>
      <Select.Item itemKey="single">Single</Select.Item>
      <Select.Item itemKey="double">Double</Select.Item>
    </Select.Buttons>
  );
};

const ClickModeSelect = Component.renderProp(ClickMode);

interface Page extends Pick<Project.Sibling, "key" | "name"> {
  icon: Icon.ReactElement;
  /** Tells whether the page is global. Absent for a page of another project. */
  member?: Project.Member;
}

const pageTexts = ({ name }: Page): [string] => [name];

const PageItem = (props: List.ItemRenderProps<string>): ReactElement | null => {
  const page = List.useItem<string, Page>(props.itemKey);
  if (page == null) return null;
  return (
    <Select.Item {...props}>
      {page.icon}
      <Select.ItemName itemKey={props.itemKey}>{page.name}</Select.ItemName>
      {page.member != null && <Project.GlobalMark record={page.member} />}
    </Select.Item>
  );
};

const pageItem = Component.renderProp(PageItem);

const createPage = (
  page: schematic.Page,
  name: string,
  member?: Project.Member,
): Page => {
  const PageIcon = PAGE_ICONS[page.type];
  return { key: resource.idToString(page), name, member, icon: <PageIcon /> };
};

const selectKey = (page: schematic.Page): string =>
  page.key.length === 0 ? "" : resource.idToString(page);

const useHandlePageChange = (): ((v: string | null) => void) => {
  const t = Theming.use();
  const ctx = Base.useContext();
  return (v: string | null) => {
    const prev = ctx.get(path.page).value;
    const cleared = v == null || v.length === 0;
    ctx.set(
      path.page,
      cleared
        ? { ...prev, key: "" }
        : schematic.pageZ.parse(resource.stringIDZ.parse(v)),
    );
    const hadPage = prev.key.length > 0;
    if (!hadPage && !cleared)
      ctx.set(path.fillColor, {
        type: "fixed",
        value: color.construct(t.colors.primary.z),
      });
  };
};

/**
 * Returns a function that gives the color a reference paints its label while nothing
 * sets one. A reference with a page is filled, so its label reads on the fill.
 */
export const useLabelFallback = (): ((
  config: Pick<schematic.OffPageReferenceNodeConfig, "page" | "fillColor">,
) => color.Color) => {
  const t = Theming.use();
  const resolve = Color.useResolve();
  return ({ page, fillColor }) =>
    page.key.length > 0
      ? theme.textOn(
          t,
          t.colors.gray.l11,
          resolve(fillColor) ?? colorFallbacks.fillColor(t),
        )
      : t.colors.text;
};

const LabelTextFields = (): ReactElement => {
  const page = Base.useFieldValue(path.page);
  const fillColor = Base.useFieldValue(path.fillColor, { optional: true }) ?? undefined;
  const fallback = useLabelFallback()({ page, fillColor });
  return <Text.FormFields path={path.label} fallback={fallback} />;
};

export const OffPageReferenceForm = ({ schematicKey }: FormProps): ReactElement => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const [siblings, setSiblings] = useState<Page[]>([]);
  useEffect(() => {
    setSiblings([]);
    if (client == null || schematicKey == null) return;
    handleError(async () => {
      const retrieved = await Project.retrieveSiblings(client, {
        resourceID: schematic.resourceID(schematicKey),
        types: [...schematic.PAGE_TYPES],
      });
      setSiblings(
        retrieved.flatMap(({ key, name, type, project }) => {
          const pageType = schematic.pageTypeZ.safeParse(type);
          if (!pageType.success) return [];
          return createPage({ type: pageType.data, key }, name, { project });
        }),
      );
    }, "Failed to retrieve pages");
  }, [client, schematicKey, handleError]);
  const handlePageChange = useHandlePageChange();
  const page = Base.useFieldValue(path.page);
  const { data: stored = [] } = Resource.useResultMultiple(
    page.key.length === 0 ? null : { ids: [page] },
  );
  const { data, search } = List.useStaticData<string, Page>({
    data: siblings,
    texts: pageTexts,
  });
  // A stored page can now be in another project. The field still names it, and the list
  // shows it only while it is the pick.
  const { getItem } = List.useStaticData<string, Page>({
    data: [...siblings, ...stored.map(({ name }) => createPage(page, name))],
  });
  return (
    <Base.Sections x>
      <Base.Section title="Label">
        <Label.NameField />
        <Label.TextField path={path.label.text} />
        <LabelTextFields />
      </Base.Section>
      <Base.Section title="Navigation">
        <Input.Item label="Page" padHelpText={false}>
          <Select.Single<string, Page | undefined>
            value={selectKey(page)}
            onChange={handlePageChange}
            data={data}
            getItem={getItem}
            onSearch={search}
            resourceName="page"
            emptyContent="No other pages"
            allowNone
          >
            {pageItem}
          </Select.Single>
        </Input.Item>
        <Base.Field
          path={path.doubleClickNavigationDisabled}
          label="Click mode"
          padHelpText={false}
        >
          {ClickModeSelect}
        </Base.Field>
      </Base.Section>
      <Base.Section title="Appearance">
        <Form.FillField fallback={colorFallbacks.fillColor} />
        <Orientation.Field path={path.orientation} />
      </Base.Section>
    </Base.Sections>
  );
};
