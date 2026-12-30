// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/text/Picker.css";

import type { project, text } from "@synnaxlabs/client";
import type { CSS as LyraCSS } from "@synnaxlabs/lyra/css";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { compare } from "@synnaxlabs/x";
import { type KeyboardEvent, type ReactElement, useId, useState } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { SIZE_INPUT_PROPS } from "@/text/Fields";
import { useLook } from "@/text/library";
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

interface CustomProps {
  value: Draft;
  onChange: (next: Draft) => void;
}

const Custom = ({ value, onChange }: CustomProps): ReactElement => (
  <Flex.Box y gap="medium" className={CSS.BE("text-picker", "custom")}>
    <Input.Item label="Size">
      <Input.Numeric
        {...SIZE_INPUT_PROPS}
        value={value.size}
        onChange={(size: number) => onChange({ ...value, size })}
      />
    </Input.Item>
    <Input.Item label="Weight" align="start">
      <Select.Text.Weight
        aria-label="Weight"
        value={value.weight}
        onChange={(weight: number) => onChange({ ...value, weight })}
      />
    </Input.Item>
  </Flex.Box>
);

interface ContentProps extends CustomProps {
  tab: Tab;
  onTabChange: (tab: Tab) => void;
  onCreate: (key: text.Key) => void;
}

const Content = ({
  tab,
  onTabChange,
  value,
  onChange,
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
      <Flex.Box y empty className={CSS.BE("text-picker", "footer")}>
        <CreateItem draft={value} onCreate={onCreate}>
          {tab === "library" ? "Create style" : "Save to library"}
        </CreateItem>
      </Flex.Box>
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
  // The list gives Enter to the hovered style while it is open.
  const handleKeyDown = (e: KeyboardEvent): void => {
    if (visible && e.key === "Enter") e.preventDefault();
  };
  return (
    <Dialog.Trigger
      {...rest}
      id={id}
      // The button's own id adds its text, so the name gives the field and its value.
      aria-labelledby={label == null ? undefined : `${label} ${id}`}
      variant="outlined"
      justify="between"
      className={CSS.BE("text-picker", "trigger")}
      onKeyDown={handleKeyDown}
    >
      <Text.Text el="span" overflow="fade">
        {children}
      </Text.Text>
    </Dialog.Trigger>
  );
};

export interface PickerProps extends Pick<Dialog.TriggerProps, "disabled"> {
  value: text.Ref;
  /** Called with a named reference for a style, and a fixed one for a custom look. */
  onChange: (value: text.Ref) => void;
  /**
   * The project of the document that holds the text. The Library tab lists the styles
   * of this project and the global styles.
   */
  project?: project.Key;
}

/**
 * Picks the size and the weight of text: a text style from its Library tab, or two
 * values from its Custom tab. It is off while the style of the value is not loaded.
 */
export const Picker = ({
  value,
  onChange,
  project,
  disabled = false,
}: PickerProps): ReactElement => {
  const [picked, setPicked] = useState<Tab>();
  const tab = picked ?? (value.type === "named" ? "library" : "custom");
  const all = useResultList({}).data ?? [];
  const linked = value.type === "named" ? value.key : undefined;
  const listed = all.filter((s) => s.project == null || s.project === project);
  const { data, getItem } = List.useStaticData<text.Key, text.Style>({
    data: listed,
    sort: inOrder,
  });
  const style = all.find(({ key }) => key === linked);
  const { size, weight } = useLook(value);
  const look: Draft = { size, weight };
  const loaded = linked == null || style != null;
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
        <Trigger disabled={disabled || !loaded}>
          {style?.name ?? (loaded ? describe(look) : "")}
        </Trigger>
        <Select.Dialog
          menu={(props) => <OptionMenu {...props} />}
          hasMenu={hasOptionMenu}
          className={CSS.BE("text-picker", "dialog")}
        >
          <Content
            tab={tab}
            onTabChange={setPicked}
            value={look}
            onChange={(next) => onChange({ type: "fixed", ...next })}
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
