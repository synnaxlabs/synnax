// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/text/Picker.css";

import type { text } from "@synnaxlabs/client";
import type { CSS as LyraCSS } from "@synnaxlabs/lyra/css";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { compare, deep } from "@synnaxlabs/x";
import { type ReactElement, useId, useState } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { SIZE_INPUT_PROPS } from "@/text/Fields";
import { type Change, useResolve } from "@/text/library";
import { useProject } from "@/text/project";
import { useResultList } from "@/text/queries";
import { CreateItem, type Draft, OptionMenu, useHasOptionMenu } from "@/text/View";

/** Puts the largest text first, and the bolder of two styles of one size. */
export const inOrder = compare.chain<text.Style>(
  compare.reverse(compare.by((s) => s.size, compare.numbers)),
  compare.reverse(compare.by((s) => s.weight, compare.numbers)),
  compare.by((s) => s.name),
);

/** Sets the size that a name shows in, for the stylesheet to cap. */
const sampleStyle = (size: number): LyraCSS.VarProperties => ({
  "--pluto-text-style-size": `${size}px`,
});

/** @returns the size and the weight in words, such as "27 px, Bold". */
const describe = ({ size, weight }: Draft): string =>
  `${size} px, ${Select.Text.weightName(weight)}`;

const Option = (props: List.ItemProps<text.Key>): ReactElement | null => {
  const style = List.useItem<text.Key, text.Style>(props.itemKey);
  const [color] = Color.useValues([style?.color]);
  if (style == null) return null;
  return (
    <Select.Item<text.Key>
      {...props}
      justify="between"
      align="center"
      aria-label={style.name}
      className={CSS.BE("text-picker", "option")}
    >
      <Text.Text
        el="span"
        weight={style.weight}
        color={color}
        overflow="fade"
        className={CSS.BE("text-picker", "sample")}
        style={sampleStyle(style.size)}
      >
        {style.name}
      </Text.Text>
      <Text.Text el="span" level="small" color={8} overflow="nowrap">
        {describe(style)}
      </Text.Text>
    </Select.Item>
  );
};

type Tab = "library" | "custom";

/** The size and the weight that the items share. A part that differs is absent. */
type Shared = Partial<Draft>;

const MIXED = "Mixed";

const shared = <V,>(values: V[]): V | undefined =>
  values.every((v) => v === values[0]) ? values[0] : undefined;

interface CustomProps {
  value: Shared;
  onChange: (next: Shared) => void;
}

const Custom = ({ value, onChange }: CustomProps): ReactElement => (
  <Flex.Box y gap="medium" className={CSS.BE("text-picker", "custom")}>
    <Input.Item label="Size">
      <Input.Numeric
        {...SIZE_INPUT_PROPS}
        value={value.size}
        placeholder={MIXED}
        onChange={(size: number) => onChange({ size })}
      />
    </Input.Item>
    <Input.Item label="Weight" align="start">
      <Select.Text.Weight
        aria-label="Weight"
        value={value.weight}
        onChange={(weight: number) => onChange({ weight })}
      />
    </Input.Item>
  </Flex.Box>
);

interface ContentProps extends CustomProps {
  tab: Tab;
  onTabChange: (tab: Tab) => void;
  /** The size and the weight that a new style starts on. */
  draft: Draft;
  onCreate: (key: text.Key) => void;
}

const Content = ({
  tab,
  onTabChange,
  value,
  onChange,
  draft,
  onCreate,
}: ContentProps): ReactElement | null => {
  const { visible } = Dialog.useContext();
  if (!visible) return null;
  return (
    <Flex.Box
      y
      empty
      full="x"
      bordered
      borderColor={6}
      rounded
      className={CSS.BE("text-picker", "content")}
    >
      <Select.Buttons<Tab>
        value={tab}
        onChange={onTabChange}
        className={CSS.BE("text-picker", "tabs")}
      >
        <Select.Item itemKey="library" size="small" level="small">
          <Icon.Library />
          Library
        </Select.Item>
        <Select.Item itemKey="custom" size="small" level="small">
          <Icon.Sliders />
          Custom
        </Select.Item>
      </Select.Buttons>
      {tab === "library" ? (
        <Select.List full="x" className={CSS.BE("text-picker", "list")}>
          <Select.Items<text.Key>>
            {({ key, ...p }) => <Option key={key} {...p} />}
          </Select.Items>
        </Select.List>
      ) : (
        <Custom value={value} onChange={onChange} />
      )}
      <Divider.Divider x className={CSS.BE("text-picker", "divider")} />
      <CreateItem draft={draft} onCreate={onCreate}>
        {tab === "library" ? "Create style" : "Save to library"}
      </CreateItem>
    </Flex.Box>
  );
};

interface TriggerProps extends Pick<Dialog.TriggerProps, "disabled"> {
  children: string;
}

const Trigger = ({ children, ...rest }: TriggerProps): ReactElement => {
  const { visible } = Dialog.useContext();
  const id = useId();
  const label = Input.useLabelledBy({});
  return (
    <Dialog.Trigger
      {...rest}
      id={id}
      // The button's own id adds its text, so the name gives the field and its value.
      aria-labelledby={label == null ? undefined : `${label} ${id}`}
      variant="outlined"
      justify="between"
      className={CSS.BE("text-picker", "trigger")}
      onKeyDown={(e) => Select.preventEnterWhileOpen(e, visible)}
    >
      <Text.Text el="span" overflow="fade">
        {children}
      </Text.Text>
    </Dialog.Trigger>
  );
};

export interface PickerProps extends Pick<Dialog.TriggerProps, "disabled"> {
  /** What each item points at or holds. Must not be empty. */
  values: text.Ref[];
  /**
   * Called with the style, the size, or the weight that the user picks for every item.
   * See {@link useApply}.
   */
  onChange: (change: Change) => void;
}

/**
 * Picks the size and the weight of the text of one or more items: a text style from its
 * Library tab, or two values from its Custom tab. It shows Mixed where the items
 * differ, and it is off while the style of one of them is not loaded. The Library tab
 * lists the global styles and those of the project that {@link ProjectProvider} gives.
 */
export const Picker = ({
  values,
  onChange,
  disabled = false,
}: PickerProps): ReactElement => {
  const project = useProject();
  const [picked, setPicked] = useState<Tab>();
  const allFixed = values.every(({ type }) => type === "fixed");
  const tab = picked ?? (allFixed ? "custom" : "library");
  const all = useResultList({}).data ?? [];
  const resolve = useResolve();
  const looks = values.map((v) => resolve(v));
  const value: Shared = {
    size: shared(looks.map((l) => l.size)),
    weight: shared(looks.map((l) => l.weight)),
  };
  const [{ size, weight }] = looks;
  const listed = all.filter((s) => s.project == null || s.project === project);
  const { data, getItem } = List.useStaticData<text.Key, text.Style>({
    data: listed,
    sort: inOrder,
  });
  const keys = values.map((v) => (v.type === "named" ? v.key : undefined));
  const loaded = keys.every((k) => k == null || all.some((s) => s.key === k));
  const linked = shared(keys);
  const style = all.find(({ key }) => key === linked);
  const same = values.every((v) => deep.equal(v, values[0]));
  const label = same ? (style?.name ?? describe({ size, weight })) : MIXED;
  const hasOptionMenu = useHasOptionMenu();
  const link = (key: text.Key): void => onChange({ type: "named", key });
  return (
    <Dialog.Frame
      variant="floating"
      onVisibleChange={(visible) => {
        if (visible === false) setPicked(undefined);
      }}
    >
      <Select.Frame<text.Key, text.Style>
        data={data}
        getItem={getItem}
        value={linked}
        onChange={link}
        allowNone={false}
        closeDialogOnSelect
        keysActive={tab === "library" ? undefined : false}
      >
        <Trigger disabled={disabled || !loaded}>{loaded ? label : ""}</Trigger>
        <Select.Dialog
          menu={(props) => <OptionMenu {...props} />}
          hasMenu={hasOptionMenu}
          className={CSS.BE("text-picker", "dialog")}
        >
          <Content
            tab={tab}
            onTabChange={setPicked}
            value={value}
            onChange={(next) => onChange({ type: "fixed", ...next })}
            draft={{ size, weight }}
            onCreate={(key) => {
              setPicked("library");
              link(key);
            }}
          />
        </Select.Dialog>
      </Select.Frame>
    </Dialog.Frame>
  );
};
