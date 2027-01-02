// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import { type CSSProperties, type ReactElement, type ReactNode, useState } from "react";
import {
  afterEach,
  assert,
  beforeEach,
  describe,
  expect,
  it,
  type Mock,
  onTestFinished,
  vi,
} from "vitest";
import { page, userEvent } from "vitest/browser";

import { Button } from "@/button";
import { Component } from "@/component";
import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Haul } from "@/haul";
import { Icon } from "@/icon";
import { Input } from "@/input";
import { List } from "@/list";
import { Menu } from "@/menu";
import type { position } from "@/position";
import { Select } from "@/select";
import { Shortcut } from "@/shortcut";
import { computed, placed, renderThemed, resolve } from "@/styletest";
import { Tag } from "@/tag";
import { Text } from "@/text";

const TWO_LINE_KEYS = ["1", "2", "3", "4", "5", "6"];

const renderTwoLineOptions = async (): Promise<Element[]> => {
  const { getByRole } = await renderThemed(
    <Select.Simple<string>
      resourceName="endpoint"
      value="1"
      onChange={() => {}}
      initialVisible
    >
      {TWO_LINE_KEYS.map((key) => (
        <Select.Item key={key} itemKey={key} textValue={`Endpoint ${key}`} y>
          <Text.Text>Endpoint {key}</Text.Text>
          <Text.Text level="small">Basic256Sha256, sign and encrypt</Text.Text>
        </Select.Item>
      ))}
    </Select.Simple>,
  );
  // The dialog caps its height once it is placed, and it shows only then.
  const dialog = getByRole("dialog").element();
  await placed(dialog);
  return getByRole("option").elements();
};

const renderButtons = async (
  variant: Select.ButtonsProps["variant"],
): Promise<(name: string) => Element> => {
  const { getByRole } = await renderThemed(
    <Select.Buttons value={1} onChange={() => {}} variant={variant}>
      <Select.Item itemKey={1}>One</Select.Item>
      <Select.Item itemKey={2}>A much longer second option</Select.Item>
    </Select.Buttons>,
  );
  return (name) => getByRole("button", { name }).element();
};

const renderFixedLabel = async (): Promise<Record<string, Element>> => {
  const { container } = await renderThemed(
    <Dialog.Frame>
      <Select.Frame<string, undefined> value="time" onChange={() => {}}>
        <Select.SingleTrigger placeholder="Pick" />
        <Select.Dialog>
          <Select.Item itemKey="time">Time</Select.Item>
        </Select.Dialog>
      </Select.Frame>
    </Dialog.Frame>,
  );
  const get = (selector: string): Element =>
    container.querySelector(selector) as Element;
  return {
    label: get(".lyra-select__label"),
    fixed: get(".lyra-select__fixed-label"),
    caret: get(".lyra-caret-animated"),
  };
};

const renderEndContent = async (width: string): Promise<Record<string, Element>> => {
  const { container } = await renderThemed(
    <div style={{ width }}>
      <Dialog.Frame>
        <Select.Frame<string, undefined> value="time" onChange={() => {}}>
          <Select.SingleTrigger
            placeholder="Pick"
            collapsible
            renderEndContent={() => "Connected"}
          />
          <Select.Dialog>
            <Select.Item itemKey="time">Time</Select.Item>
          </Select.Dialog>
        </Select.Frame>
      </Dialog.Frame>
    </div>,
  );
  const get = (selector: string): Element =>
    container.querySelector(selector) as Element;
  return {
    trigger: get(".lyra-dialog__trigger"),
    label: get(".lyra-select__label"),
    end: get(".lyra-select-single-trigger__end"),
    caret: get(".lyra-caret-animated"),
  };
};

const CHECKABLE_COLUMNS: List.Column[] = [
  { name: "Type", width: "20rem" },
  { name: "Channel", width: "20rem" },
];

const renderCheckable = async (
  favorite?: ReactElement,
  value: string[] = ["1"],
): Promise<(text: string) => Element> => {
  const { getByText } = await renderThemed(
    <Shortcut.Provider>
      <List.Columns columns={CHECKABLE_COLUMNS}>
        <List.Headings checkable />
        <Select.Frame<string, undefined>
          multiple
          data={["1"]}
          value={value}
          onChange={() => {}}
        >
          <List.Scroll>
            <List.Items<string>>
              {({ key, ...p }) => (
                <Select.Item key={key} {...p} checkable>
                  <List.Cells>
                    <List.Cell>type-{key}</List.Cell>
                    <List.Cell>channel-{key}</List.Cell>
                  </List.Cells>
                  {favorite}
                </Select.Item>
              )}
            </List.Items>
          </List.Scroll>
        </Select.Frame>
      </List.Columns>
    </Shortcut.Provider>,
  );
  return (text) => getByText(text, { exact: true }).element();
};

const FOOTER_HEIGHT = 100;
const KEYS = Array.from({ length: 30 }, (_, i) => `key-${i}`);

const renderFooter = async (
  footer: ReactNode = <div style={{ height: FOOTER_HEIGHT }} />,
): Promise<HTMLElement> => {
  const { getByText } = await renderThemed(
    <Shortcut.Provider>
      <Dialog.Frame>
        <Select.Frame<string, undefined> data={KEYS} onChange={() => {}}>
          <Select.SingleTrigger placeholder="Pick" />
          <Select.Dialog>
            <Select.Body<string> resourceName="key" footer={footer}>
              {({ key, ...p }) => (
                <Select.Item key={key} {...p}>
                  {p.itemKey}
                </Select.Item>
              )}
            </Select.Body>
          </Select.Dialog>
        </Select.Frame>
      </Dialog.Frame>
    </Shortcut.Provider>,
  );
  await userEvent.click(getByText("Pick").element());
  const dialog = page.getByRole("dialog");
  await expect.element(dialog).toBeVisible();
  await placed(dialog.element());
  return document.querySelector(".lyra-select__body") as HTMLElement;
};

// An option can leave the footer while the dialog is open, as Select.CreateItem does.
const LeavingButton = (): ReactNode => {
  const [shown, setShown] = useState(true);
  if (!shown) return null;
  return (
    <Button.CreateListItem size="small" onClick={() => setShown(false)}>
      Create key
    </Button.CreateListItem>
  );
};

const MANY_KEYS = Array.from({ length: 60 }, (_, i) => `key-${i}`);
const CHOICE = "key-50";

const fixedOptions = (): ReactElement[] =>
  MANY_KEYS.map((key) => (
    <Select.Item key={key} itemKey={key}>
      {key}
    </Select.Item>
  ));

const listSelect = (
  virtual: boolean,
  data: string[] = MANY_KEYS,
  onSearch?: (term: string) => void,
): ReactElement => (
  <Dialog.Frame>
    <Select.Frame<string, undefined>
      data={data}
      value={CHOICE}
      onChange={() => {}}
      virtual={virtual}
    >
      <Select.SingleTrigger placeholder="Pick" />
      <Select.Dialog>
        <Select.Body<string> resourceName="key" onSearch={onSearch}>
          {({ key, ...p }) => (
            <Select.Item key={key} {...p}>
              {p.itemKey}
            </Select.Item>
          )}
        </Select.Body>
      </Select.Dialog>
    </Select.Frame>
  </Dialog.Frame>
);

const renderChoice = async (select: ReactElement): Promise<Element> => {
  const { container } = await renderThemed(
    <Shortcut.Provider>{select}</Shortcut.Provider>,
  );
  return container.querySelector(".lyra-dialog__trigger") as Element;
};

const openDialog = async (trigger: Element): Promise<Element> => {
  await userEvent.click(trigger);
  const dialog = page.getByRole("dialog").element();
  await placed(dialog);
  return dialog;
};

const isInView = (dialog: Element, text: string): boolean => {
  const option = Array.from(dialog.querySelectorAll("[role='option']")).find(
    (el) => el.textContent === text,
  );
  const scroll = option?.closest(".lyra-list__scroll");
  if (option == null || scroll == null) return false;
  const { top, bottom } = option.getBoundingClientRect();
  const view = scroll.getBoundingClientRect();
  return top >= view.top && bottom <= view.bottom;
};

interface PinnedOptions {
  body: DOMRect;
  border: number;
  listed: DOMRect;
  divider: DOMRect;
  pinned: DOMRect;
}

const renderPinnedOptions = async (
  surface: Select.DialogProps["surface"],
): Promise<PinnedOptions> => {
  await renderThemed(
    <Shortcut.Provider>
      <Dialog.Frame variant="floating">
        <Dialog.Trigger>Pick</Dialog.Trigger>
        <Select.Frame<string, undefined> data={["alpha"]} onChange={() => {}}>
          <Select.Dialog surface={surface} aria-label="Key">
            <Select.Body<string>
              resourceName="key"
              footer={
                <Select.Item<string> itemKey="none" textValue="No key">
                  No key
                </Select.Item>
              }
            >
              {({ key, ...p }) => (
                <Select.Item key={key} {...p}>
                  {p.itemKey}
                </Select.Item>
              )}
            </Select.Body>
          </Select.Dialog>
        </Select.Frame>
      </Dialog.Frame>
    </Shortcut.Provider>,
  );
  await userEvent.click(page.getByText("Pick"));
  const dialog = page.getByRole("dialog", { name: "Key" });
  await placed(dialog.element());
  const body = document.querySelector(".lyra-select__body") as HTMLElement;
  const rect = (selector: string): DOMRect =>
    (document.querySelector(selector) as Element).getBoundingClientRect();
  return {
    body: body.getBoundingClientRect(),
    border: body.clientLeft,
    listed: page
      .getByRole("option", { name: "alpha" })
      .element()
      .getBoundingClientRect(),
    divider: rect(".lyra-select__body > .lyra-select__divider"),
    pinned: page
      .getByRole("option", { name: "No key" })
      .element()
      .getBoundingClientRect(),
  };
};

const DESCRIPTION = "Wider than the minimum width of a select dialog";
const TRIGGER_WIDTH = 100;

interface DescribedOption {
  option: Element;
  icon: DOMRect;
  name: DOMRect;
  description: Element;
}

const rangeOf = (node: Node): Range => {
  const range = document.createRange();
  range.selectNodeContents(node);
  return range;
};

const renderDescribedOptions = async (
  searchHidden = true,
): Promise<DescribedOption[]> => {
  const { getByRole } = await renderThemed(
    <div style={{ width: TRIGGER_WIDTH, marginLeft: "auto" }}>
      <Select.Simple<string>
        resourceName="level"
        value="low"
        onChange={() => {}}
        variant="floating"
        searchHidden={searchHidden}
        initialVisible
      >
        {["low", "high"].map((key) => (
          <Select.Item key={key} itemKey={key} label={key} textValue={key}>
            <Icon.Auto />
            {key}
            <Select.ItemDescription>{DESCRIPTION}</Select.ItemDescription>
          </Select.Item>
        ))}
      </Select.Simple>
    </div>,
  );
  const dialog = getByRole("dialog").element();
  await placed(dialog);
  return getByRole("option")
    .elements()
    .map((option) => {
      const name = Array.from(option.childNodes).find(
        (node) => node.nodeType === Node.TEXT_NODE,
      );
      if (name == null) throw new Error("option name not found");
      return {
        option,
        icon: option.querySelector(".lyra-icon")!.getBoundingClientRect(),
        name: rangeOf(name).getBoundingClientRect(),
        description: option.querySelector(".lyra-select__item-description")!,
      };
    });
};

const LEVELS = [
  <Select.Item key="low" itemKey="low">
    Low
  </Select.Item>,
  <Select.Item key="high" itemKey="high">
    High
  </Select.Item>,
];

/** Opens a select from the keyboard, inside a modal. */
const openInModal = async (multiple = false): Promise<HTMLElement> => {
  await renderThemed(
    <Shortcut.Provider>
      <Dialog.Frame variant="modal" initialVisible>
        <Dialog.Dialog>
          {multiple ? (
            <Select.Simple<string>
              resourceName="level"
              multiple
              value={["low"]}
              onChange={() => {}}
            >
              {LEVELS}
            </Select.Simple>
          ) : (
            <Select.Simple<string> resourceName="level" value="low" onChange={() => {}}>
              {LEVELS}
            </Select.Simple>
          )}
        </Dialog.Dialog>
      </Dialog.Frame>
    </Shortcut.Provider>,
  );
  const trigger = page.getByRole("button", { name: /^Level/ }).element();
  assert(trigger instanceof HTMLElement);
  trigger.focus();
  await userEvent.keyboard("{Enter}");
  await expect.element(page.getByPlaceholder("Search levels...")).toHaveFocus();
  return trigger;
};

const TextTags = (): ReactElement => {
  const [value, setValue] = useState(["low"]);
  return (
    <Dialog.Frame>
      <Select.Frame<string, undefined> multiple value={value} onChange={setValue}>
        <Select.MultipleTrigger variant="text" aria-label="Levels" />
        <Select.Dialog>{LEVELS}</Select.Dialog>
      </Select.Frame>
    </Dialog.Frame>
  );
};

const ShadowTags = ({ value }: { value: string[] }): ReactElement => (
  <List.Item itemKey="row">
    <Dialog.Frame>
      <Select.Frame<string, undefined> multiple value={value} onChange={() => {}}>
        <Select.MultipleTrigger variant="shadow" aria-label="Levels" />
        <Select.Dialog>{LEVELS}</Select.Dialog>
      </Select.Frame>
    </Dialog.Frame>
  </List.Item>
);

const NAMES = ["Hotfire", "Stand 2", "Pass", "Calibration", "Cold flow", "Anomaly"];

const RIGHT_EDGE: position.LocationPreference = {
  targetCorner: { x: "right" },
  dialogCorner: { x: "right" },
};

interface ChipsOptions {
  initial?: string[];
  // Steps the tags and opens the dialog at the right edge, as the range list does.
  stepped?: boolean;
  // Moves the tags down with each tag, so each change places the dialog again.
  sinks?: boolean;
  // Gives each tag an icon, as labels have their dots.
  icon?: Icon.ReactElement;
  // The size of the trigger's own buttons.
  size?: Component.Size;
  preview?: boolean;
  haulType?: string;
  // A drag that runs while the trigger shows.
  dragging?: Haul.State;
}

interface ChipsProps extends ChipsOptions {
  variant: "outlined" | "shadow" | "text";
  width: number;
}

// A trigger that reads as its tags, past a gutter so its dialog never meets the left
// edge. The gutter leaves room on the right for a dialog that opens at the count.
const Chips = ({
  variant,
  width,
  initial = NAMES,
  stepped = false,
  sinks = false,
  icon,
  size,
  preview,
  haulType,
  dragging,
}: ChipsProps): ReactElement => {
  const [value, setValue] = useState(initial);
  const frame = (
    <Dialog.Frame location={stepped ? RIGHT_EDGE : undefined}>
      {sinks && <div style={{ height: `${value.length * 10}px` }} />}
      <Select.Frame<string, undefined> multiple value={value} onChange={setValue}>
        <Select.MultipleTrigger
          variant={variant}
          icon={icon}
          size={size}
          preview={preview}
          haulType={haulType}
          aria-label="Labels"
        />
        <Select.Dialog>
          {NAMES.map((name) => (
            <Select.Item key={name} itemKey={name}>
              {name}
            </Select.Item>
          ))}
        </Select.Dialog>
      </Select.Frame>
    </Dialog.Frame>
  );
  return (
    <Haul.Provider value={dragging}>
      <div style={{ width: `${width}px`, marginLeft: "180px" }}>
        {stepped ? <Tag.StepProvider>{frame}</Tag.StepProvider> : frame}
      </div>
    </Haul.Provider>
  );
};

const renderChips = async (
  variant: ChipsProps["variant"],
  width: number,
  options: ChipsOptions = {},
): Promise<HTMLElement> => {
  const { container } = await renderThemed(
    <Chips variant={variant} width={width} {...options} />,
  );
  return container.querySelector<HTMLElement>(".lyra-dialog__trigger")!;
};

const chip = (trigger: HTMLElement, name: string): HTMLElement =>
  Array.from(trigger.querySelectorAll<HTMLElement>(":scope > .lyra-tag")).find(
    (tag) => tag.textContent === name,
  )!;

const dialogBox = (): DOMRect =>
  document.querySelector(".lyra-dialog__dialog")!.getBoundingClientRect();

// Whether the open dialog sits just above or below the element.
const meets = (el: Element): boolean => {
  const dialog = dialogBox();
  const box = el.getBoundingClientRect();
  const y = Math.min(
    Math.abs(dialog.top - box.bottom),
    Math.abs(dialog.bottom - box.top),
  );
  return y < 6;
};

// Whether the open dialog lines up with an edge of the element and sits just above or
// below it.
const besides = (el: Element): boolean => {
  const dialog = dialogBox();
  const box = el.getBoundingClientRect();
  const x = Math.min(
    Math.abs(dialog.left - box.left),
    Math.abs(dialog.right - box.right),
  );
  return x < 2 && meets(el);
};

const inWindow = (): boolean => {
  const dialog = dialogBox();
  return dialog.left >= 0 && dialog.right <= window.innerWidth;
};

// Opens the dialog at the tag and returns its x once it shows.
const openAt = async (tag: HTMLElement): Promise<number> => {
  await userEvent.click(tag);
  const dialog = page.getByRole("dialog").element();
  await placed(dialog);
  return dialogBox().left;
};

const placeholderOf = (trigger: HTMLElement): HTMLElement =>
  trigger.querySelector<HTMLElement>(
    ":scope > .lyra-select-multiple-trigger-placeholder",
  )!;

const pick = (name: string): Promise<void> =>
  userEvent.click(page.getByRole("option", { name, exact: true }));

const renderSearchless = async (
  multiple: boolean,
): Promise<ReturnType<typeof vi.fn>> => {
  const onChange = vi.fn();
  const items = ["low", "medium", "high"].map((key) => (
    <Select.Item key={key} itemKey={key}>
      {key}
    </Select.Item>
  ));
  const { getByRole } = await renderThemed(
    <Shortcut.Provider>
      {multiple ? (
        <Select.Simple<string>
          resourceName="level"
          multiple
          value={["low"]}
          onChange={onChange}
          searchHidden
        >
          {items}
        </Select.Simple>
      ) : (
        <Select.Simple<string>
          resourceName="level"
          value="low"
          onChange={onChange}
          allowNone={false}
          searchHidden
        >
          {items}
        </Select.Simple>
      )}
    </Shortcut.Provider>,
  );
  await userEvent.click(getByRole("button", { name: multiple ? "Levels" : /^Level/ }));
  const dialog = getByRole("dialog").element();
  await placed(dialog);
  // The first arrow key moves on from the choice.
  await userEvent.keyboard("{ArrowDown}{Enter}");
  await expect.poll(() => onChange).toHaveBeenCalledOnce();
  return onChange;
};

interface EditButtonProps {
  name: string;
}

const EditButton = ({ name }: EditButtonProps): ReactElement => {
  const { open } = Dialog.useViews();
  return (
    <Button.Button
      size="small"
      aria-label={`Edit ${name}`}
      onClick={() => open(`Editing ${name}`, <input aria-label="Name" />)}
    >
      <Icon.Edit />
    </Button.Button>
  );
};

/** Opens a select, hovering its first option, whose options each open a view. */
const renderEditable = async (): Promise<ReturnType<typeof vi.fn>> => {
  const onChange = vi.fn();
  const items = ["low", "medium", "high"].map((key) => (
    <Select.Item key={key} itemKey={key} textValue={key}>
      {key}
      <EditButton name={key} />
    </Select.Item>
  ));
  await renderThemed(
    <Shortcut.Provider>
      <Select.Simple<string>
        resourceName="level"
        multiple
        value={[]}
        onChange={onChange}
        initialHover={0}
      >
        {items}
      </Select.Simple>
    </Shortcut.Provider>,
  );
  await openEditable();
  return onChange;
};

const openEditable = async (): Promise<void> => {
  await userEvent.click(page.getByRole("button", { name: "Levels" }));
  await expect.element(page.getByPlaceholder("Search levels...")).toHaveFocus();
};

const openView = async (): Promise<void> => {
  await userEvent.click(page.getByRole("button", { name: "Edit low" }));
  await expect.element(page.getByText("Editing low")).toBeVisible();
};

interface MenuEntry {
  key: string;
  name: string;
}

const MENU_ENTRIES: MenuEntry[] = [
  { key: "1", name: "First" },
  { key: "2", name: "Second" },
];

const renderMenuEntry = Component.renderProp((props: List.ItemProps<string>) => (
  <Select.Item {...props}>
    <Text.Text>{MENU_ENTRIES.find((e) => e.key === props.itemKey)?.name}</Text.Text>
  </Select.Item>
));

const entryMenu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => (
  <Menu.Menu>
    <Menu.Item itemKey="edit">{`menu for ${keys.join(",")}`}</Menu.Item>
  </Menu.Menu>
);

interface MenuSingleProps extends Pick<
  Select.SingleProps<string, MenuEntry>,
  "hasMenu" | "closeOnMenuItem"
> {
  searchable?: boolean;
}

const MenuSingle = ({
  hasMenu,
  closeOnMenuItem,
  searchable = false,
}: MenuSingleProps): ReactElement => {
  const { data, getItem, search } = List.useStaticData<string, MenuEntry>({
    data: MENU_ENTRIES,
  });
  const [value, setValue] = useState<string>();
  return (
    <Shortcut.Provider>
      <Select.Single<string, MenuEntry>
        data={data}
        getItem={getItem}
        value={value}
        onChange={setValue}
        resourceName="Entry"
        initialHover={1}
        onSearch={searchable ? search : undefined}
        hasMenu={hasMenu}
        closeOnMenuItem={closeOnMenuItem}
        menu={entryMenu}
      >
        {renderMenuEntry}
      </Select.Single>
    </Shortcut.Provider>
  );
};

interface ChosenSingleProps extends Pick<
  Select.SingleProps<string, MenuEntry>,
  "value" | "preview" | "triggerProps" | "menu" | "initialHover"
> {}

const ChosenSingle = ({
  value,
  preview,
  triggerProps,
  menu,
  initialHover,
}: ChosenSingleProps): ReactElement => {
  const { data, getItem } = List.useStaticData<string, MenuEntry>({
    data: MENU_ENTRIES,
  });
  return (
    <Shortcut.Provider>
      <Select.Single<string, MenuEntry>
        data={data}
        getItem={getItem}
        value={value}
        onChange={() => {}}
        resourceName="Entry"
        preview={preview}
        menu={menu}
        initialHover={initialHover}
        triggerProps={{ menu: entryMenu, ...triggerProps }}
      >
        {renderMenuEntry}
      </Select.Single>
    </Shortcut.Provider>
  );
};

const ChosenMultiple = (): ReactElement => {
  const { data, getItem } = List.useStaticData<string, MenuEntry>({
    data: MENU_ENTRIES,
  });
  return (
    <Shortcut.Provider>
      <Select.Multiple<string, MenuEntry>
        data={data}
        getItem={getItem}
        value={["1", "2"]}
        onChange={() => {}}
        resourceName="Entry"
        style={{ width: 600 }}
        triggerProps={{ menu: entryMenu }}
      >
        {renderMenuEntry}
      </Select.Multiple>
    </Shortcut.Provider>
  );
};

const LABEL_ENTRIES: MenuEntry[] = [
  { key: "a", name: "Passed" },
  { key: "b", name: "Aborted" },
];

const renderLabelEntry = Component.renderProp((props: List.ItemProps<string>) => (
  <Select.Item {...props}>
    <Text.Text>{LABEL_ENTRIES.find((e) => e.key === props.itemKey)?.name}</Text.Text>
  </Select.Item>
));

interface LabelMenuProps {
  onLabel: (key: string) => void;
}

const LabelMenu = ({ onLabel }: LabelMenuProps): ReactElement => {
  const { data, getItem, search } = List.useStaticData<string, MenuEntry>({
    data: LABEL_ENTRIES,
  });
  return (
    <Menu.Menu>
      <Menu.Sub itemKey="labels" textValue="Labels">
        <Menu.SubTrigger>Labels</Menu.SubTrigger>
        <Select.Frame<string, MenuEntry>
          data={data}
          getItem={getItem}
          value={undefined}
          onChange={onLabel}
          initialHover={0}
        >
          <Select.Dialog surface="menu" filtered aria-label="Labels">
            <Select.Body<string> resourceName="label" onSearch={search}>
              {renderLabelEntry}
            </Select.Body>
          </Select.Dialog>
        </Select.Frame>
      </Menu.Sub>
    </Menu.Menu>
  );
};

interface LabeledSingleProps extends LabelMenuProps {
  onChange: (key: string) => void;
}

const LabeledSingle = ({ onChange, onLabel }: LabeledSingleProps): ReactElement => {
  const { data, getItem } = List.useStaticData<string, MenuEntry>({
    data: MENU_ENTRIES,
  });
  const menu = (): ReactElement => <LabelMenu onLabel={onLabel} />;
  return (
    <Shortcut.Provider>
      <Select.Single<string, MenuEntry>
        data={data}
        getItem={getItem}
        value="1"
        onChange={onChange}
        resourceName="Entry"
        initialHover={1}
        menu={menu}
        triggerProps={{ menu }}
      >
        {renderMenuEntry}
      </Select.Single>
    </Shortcut.Provider>
  );
};

const openMenuSingle = async (props: MenuSingleProps = {}): Promise<void> => {
  await renderThemed(<MenuSingle {...props} />);
  await userEvent.click(page.getByRole("button", { name: "Entry" }));
  await expect.element(page.getByRole("option", { name: "Second" })).toBeVisible();
};

const LONG_ENTRIES: MenuEntry[] = [
  { key: "long", name: "A name wider than its field" },
];

const LongMultiple = ({ style }: { style: CSSProperties }): ReactElement => {
  const { data, getItem } = List.useStaticData<string, MenuEntry>({
    data: LONG_ENTRIES,
  });
  return (
    <div data-testid="field" style={style}>
      <Select.Multiple<string, MenuEntry>
        data={data}
        getItem={getItem}
        value={["long"]}
        onChange={() => {}}
        resourceName="entry"
      >
        {renderMenuEntry}
      </Select.Multiple>
    </div>
  );
};

// A field too narrow for the name, with a select that fits its content.
const NARROW: CSSProperties = { display: "flex", width: 160 };

const renderLongMultiple = async (
  style: CSSProperties,
): Promise<{ field: HTMLElement; group: HTMLElement; count: HTMLElement }> => {
  const { container } = await renderThemed(<LongMultiple style={style} />);
  const field = container.querySelector<HTMLElement>("[data-testid=field]");
  const group = container.querySelector<HTMLElement>(`.${CSS.B("tags")}`);
  const count = container.querySelector<HTMLElement>(`.${CSS.BE("tags", "more")}`);
  assert(field != null && group != null && count != null);
  return { field, group, count };
};

describe("Select", () => {
  describe("multiple select of one long name", () => {
    it("should count the item, not go blank, when its name does not fit", async () => {
      const { field, group, count } = await renderLongMultiple(NARROW);
      await expect.poll(() => count.dataset.count).toBe("1");
      // A group that shrinks to its count does so after the count shows.
      await scheduler.nextFrame();
      await scheduler.nextFrame();
      expect(computed(count, "visibility")).toBe("visible");
      const text = getComputedStyle(count, "::after").content;
      expect(text.replace(/"\s*"/g, "")).toBe('"1 entry"');
      expect(group.offsetWidth).toBe(field.offsetWidth);
    });

    it("should show the name again when its field widens", async () => {
      const { field, count } = await renderLongMultiple(NARROW);
      await expect.poll(() => count.dataset.count).toBe("1");
      field.style.width = "400px";
      await expect.poll(() => count.dataset.count).toBeUndefined();
    });

    it("should fill a field wider than its tag", async () => {
      const { field, group } = await renderLongMultiple({ width: 400 });
      // The group fills its field until its fit sets the width it asks for.
      await expect
        .poll(() => group.style.getPropertyValue("--lyra-tags-full"))
        .not.toBe("");
      expect(group.offsetWidth).toBe(field.offsetWidth);
    });
  });

  describe("described options", () => {
    it("should put the icon beside the name and the description under it", async () => {
      const [{ icon, name, description }] = await renderDescribedOptions();
      const line = description.getBoundingClientRect();
      expect(icon.right).toBeLessThan(name.left);
      expect(line.left).toBeCloseTo(name.left, 0);
      expect(line.top).toBeGreaterThanOrEqual(name.bottom);
    });

    it("should fit each description on one line", async () => {
      const options = await renderDescribedOptions();
      options.forEach(({ description }) =>
        expect(rangeOf(description).getClientRects()).toHaveLength(1),
      );
    });

    it("should space the options apart", async () => {
      const [first, second] = await renderDescribedOptions();
      expect(second.option.getBoundingClientRect().top).toBeGreaterThan(
        first.option.getBoundingClientRect().bottom,
      );
    });

    it("should hide the options a search leaves out, with no space above the rest", async () => {
      const [low, high] = await renderDescribedOptions(false);
      await userEvent.fill(page.getByPlaceholder("Search levels..."), "high");
      await expect.poll(() => computed(low.option, "display")).toBe("none");
      expect(computed(high.option, "margin-top")).toBe("0px");
    });
  });

  describe("searchless options", () => {
    it("should close and stay closed when Enter picks an option", async () => {
      const onChange = await renderSearchless(false);
      expect(onChange.mock.calls[0][0]).toBe("medium");
      await expect
        .element(page.getByRole("button", { name: /^Level/ }))
        .toHaveAttribute("aria-expanded", "false");
    });

    it("should close when Tab moves the focus on from its trigger", async () => {
      const onChange = vi.fn();
      await renderThemed(
        <Shortcut.Provider>
          <Select.Simple<string>
            resourceName="level"
            value="low"
            onChange={onChange}
            allowNone={false}
            searchHidden
          >
            {LEVELS}
          </Select.Simple>
          <input aria-label="After" />
        </Shortcut.Provider>,
      );
      const trigger = page.getByRole("button", { name: /^Level/ });
      trigger.element().focus();
      await userEvent.keyboard("{Enter}");
      await expect.element(page.getByRole("dialog")).toBeVisible();
      await userEvent.tab();
      await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      await userEvent.keyboard("{ArrowDown}{Enter}");
      expect(onChange).not.toHaveBeenCalled();
      await expect.element(trigger).toHaveAttribute("aria-expanded", "false");
    });

    it("should stay open when Enter adds one of many options", async () => {
      const onChange = await renderSearchless(true);
      expect(onChange.mock.calls[0][0]).toEqual(["low", "medium"]);
      await expect.element(page.getByRole("dialog")).toBeVisible();
    });
  });

  describe("menu surface", () => {
    // Opens a select of two stages on the surface, and returns its onChange.
    const openStage = async (surface: "dialog" | "menu"): Promise<Mock> => {
      const onChange = vi.fn();
      await renderThemed(
        <Shortcut.Provider>
          <Dialog.Frame variant="floating">
            <Dialog.Trigger>Stage</Dialog.Trigger>
            <Select.Frame<string, undefined> multiple value={[]} onChange={onChange}>
              <Select.Dialog surface={surface} aria-label="Stage">
                <Select.List>
                  {["alpha", "beta"].map((key) => (
                    <Select.Item<string> key={key} itemKey={key}>
                      {key}
                    </Select.Item>
                  ))}
                </Select.List>
              </Select.Dialog>
            </Select.Frame>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      await userEvent.click(page.getByText("Stage"));
      const dialog = page.getByRole("dialog", { name: "Stage" });
      await placed(dialog.element());
      return onChange;
    };

    const viewsPacked = (): boolean | undefined =>
      page
        .getByRole("dialog", { name: "Stage" })
        .element()
        .querySelector(".lyra-dialog-views")
        ?.classList.contains("lyra--pack");

    it("should give its name to its list", async () => {
      await openStage("dialog");
      await expect
        .element(page.getByRole("listbox", { name: "Stage", exact: true }))
        .toBeVisible();
    });

    it("should pick with the arrow keys and Enter, and not filter as the user types", async () => {
      const onChange = await openStage("menu");
      await userEvent.keyboard("b");
      expect(document.querySelector(".lyra-menu-filter")).toBeNull();
      await userEvent.keyboard("{ArrowDown}{Enter}");
      await expect.poll(() => onChange).toHaveBeenCalledOnce();
      expect(onChange.mock.calls[0][0]).toEqual(["alpha"]);
    });

    it("should not pack the options, as a menu does not", async () => {
      await openStage("menu");
      expect(viewsPacked()).toBe(false);
    });

    it("should pack the options on the dialog surface", async () => {
      await openStage("dialog");
      expect(viewsPacked()).toBe(true);
    });
  });

  describe("surface", () => {
    it("should fill the dialog like a menu", async () => {
      await renderThemed(
        <Select.Simple<string>
          resourceName="level"
          value="low"
          onChange={vi.fn()}
          allowNone={false}
          searchHidden
        >
          {LEVELS}
        </Select.Simple>,
      );
      await userEvent.click(page.getByRole("button", { name: /^Level/ }));
      const dialog = page.getByRole("dialog").element();
      expect(computed(dialog, "background-color")).toBe(
        resolve("var(--pluto-gray-l1-l2)"),
      );
    });

    it("should keep the surface of a modal in a modal", async () => {
      await renderThemed(
        <Select.Simple<string>
          resourceName="level"
          value="low"
          onChange={vi.fn()}
          allowNone={false}
          variant="modal"
        >
          {LEVELS}
        </Select.Simple>,
      );
      await userEvent.click(page.getByRole("button", { name: /^Level/ }));
      const surface = page
        .getByRole("dialog")
        .element()
        .querySelector(`.${CSS.BE("dialog", "dialog")}`);
      assert(surface != null);
      expect(computed(surface, "background-color")).toBe(
        resolve("color-mix(in srgb, var(--pluto-gray-l0) 94%, transparent)"),
      );
    });

    it("should cap a modal at the height of a dropdown", async () => {
      const keys = Array.from({ length: 30 }, (_, i) => String(i));
      const heightOf = async (variant: Dialog.Variant): Promise<number> => {
        const { unmount } = await renderThemed(
          <Select.Simple<string>
            resourceName="level"
            value="0"
            onChange={vi.fn()}
            variant={variant}
          >
            {keys.map((key) => (
              <Select.Item key={key} itemKey={key}>
                Level {key}
              </Select.Item>
            ))}
          </Select.Simple>,
        );
        await userEvent.click(page.getByRole("button", { name: /^Level/ }));
        await expect.element(page.getByRole("dialog")).toBeVisible();
        const surface = document.querySelector<HTMLElement>(
          `.${CSS.BE("dialog", "dialog")}`,
        );
        assert(surface != null);
        await placed(surface);
        const { offsetHeight } = surface;
        await unmount();
        return offsetHeight;
      };
      expect(await heightOf("modal")).toBe(await heightOf("floating"));
    });
  });

  describe("in a modal", () => {
    it("should focus the trigger when Enter picks an option", async () => {
      const trigger = await openInModal();
      await userEvent.keyboard("{ArrowDown}{Enter}");
      await expect
        .element(page.getByPlaceholder("Search levels..."))
        .not.toBeInTheDocument();
      expect(document.activeElement).toBe(trigger);
    });

    it("should focus the trigger of a multiple select on Escape", async () => {
      const trigger = await openInModal(true);
      await userEvent.keyboard("{Escape}");
      await expect
        .element(page.getByPlaceholder("Search levels..."))
        .not.toBeInTheDocument();
      expect(document.activeElement).toBe(trigger);
    });

    it("should focus the trigger when a click picks an option", async () => {
      const trigger = await openInModal();
      await userEvent.click(page.getByRole("option", { name: "High" }));
      await expect
        .element(page.getByPlaceholder("Search levels..."))
        .not.toBeInTheDocument();
      expect(document.activeElement).toBe(trigger);
    });
  });

  describe("text multiple trigger", () => {
    it("should get the focus back once its last tag goes", async () => {
      const { container } = await renderThemed(
        <Shortcut.Provider>
          <TextTags />
        </Shortcut.Provider>,
      );
      const add = Array.from(container.querySelectorAll("button")).at(-1);
      assert(add instanceof HTMLElement);
      await userEvent.click(add);
      await userEvent.click(page.getByRole("option", { name: "Low" }));
      await userEvent.keyboard("{Escape}");
      await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      expect(document.activeElement).toBe(
        page.getByRole("button", { name: "Levels" }).element(),
      );
    });
  });

  describe("shadow multiple trigger", () => {
    it("should drop the remove buttons of its tags", async () => {
      const { container } = await renderThemed(<ShadowTags value={["low"]} />);
      const remove = container.querySelector(".lyra-tag__close");
      assert(remove != null);
      expect(computed(remove, "display")).toBe("none");
    });

    it("should show no caret, even on hover", async () => {
      const { container } = await renderThemed(<ShadowTags value={["low"]} />);
      const item = container.querySelector(".lyra-list__item");
      assert(item != null);
      await userEvent.hover(item);
      expect(container.querySelector(".lyra-caret-animated")).toBeNull();
    });

    it("should show its placeholder in a list item on hover only", async () => {
      const { container } = await renderThemed(<ShadowTags value={[]} />);
      const item = container.querySelector(".lyra-list__item");
      const placeholder = container.querySelector(
        ".lyra-select-multiple-trigger-placeholder",
      );
      assert(item != null && placeholder != null);
      expect(computed(placeholder, "opacity")).toBe("0");
      await userEvent.hover(item);
      expect(computed(placeholder, "opacity")).toBe("1");
    });
  });

  describe("trigger that reads as its tags", () => {
    it("should open beside the tag that was clicked", async () => {
      const trigger = await renderChips("shadow", 800);
      await userEvent.click(chip(trigger, "Pass"));
      await expect.poll(() => besides(chip(trigger, "Pass"))).toBe(true);
      await userEvent.click(chip(trigger, "Hotfire"));
      await expect.poll(() => besides(chip(trigger, "Hotfire"))).toBe(true);
      await userEvent.click(chip(trigger, "Hotfire"));
      await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
    });

    it("should stay open when the tag it opened at goes", async () => {
      const trigger = await renderChips("shadow", 800);
      await userEvent.click(chip(trigger, "Pass"));
      await userEvent.click(page.getByRole("option", { name: "Pass" }));
      await expect.poll(() => chip(trigger, "Pass")).toBeUndefined();
      await expect.element(page.getByRole("dialog")).toBeVisible();
    });

    it("should open beside its count", async () => {
      const trigger = await renderChips("shadow", 150, { icon: <Icon.Label /> });
      const more = (): HTMLElement | null =>
        trigger.querySelector<HTMLElement>(":scope > .lyra-tags__more[data-count]");
      await expect.poll(more).not.toBeNull();
      const count = more();
      assert(count != null);
      await userEvent.click(count);
      await expect.poll(() => besides(count)).toBe(true);
    });

    it("should open beside its add button", async () => {
      const trigger = await renderChips("text", 800);
      const add = trigger.querySelector<HTMLElement>(
        ":scope > .lyra-btn:not(.lyra-tag)",
      );
      assert(add != null);
      await userEvent.click(add);
      await expect.poll(() => besides(add)).toBe(true);
    });

    it("should light its placeholder as a text button on hover and press", async () => {
      for (const variant of ["shadow", "text"] as const) {
        const trigger = await renderChips(variant, 800, { initial: [] });
        const placeholder = placeholderOf(trigger);
        expect(placeholder.hasAttribute("tabindex")).toBe(false);
        expect(computed(placeholder, "font-weight")).toBe(
          computed(trigger, "font-weight"),
        );
        await userEvent.hover(placeholder);
        expect(computed(placeholder, "background-color")).toBe(
          resolve("var(--pluto-fill-hover)"),
        );
        placeholder.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
        await expect
          .poll(() => computed(placeholder, "background-color"))
          .toBe(resolve("var(--pluto-fill-press)"));
        document.dispatchEvent(new MouseEvent("mouseup"));
        await userEvent.unhover(placeholder);
      }
    });

    it.each([
      ["shadow", undefined, "medium"],
      ["text", undefined, "medium"],
      ["shadow", "small", "small"],
      ["text", "small", "small"],
    ] as const)(
      "should size the placeholder of a %s trigger of size %s as a %s text button",
      async (variant, size, expected) => {
        await renderThemed(
          <Button.Button variant="text" size={expected}>
            Reference
          </Button.Button>,
        );
        const reference = page.getByRole("button", { name: "Reference" }).element();
        const trigger = await renderChips(variant, 800, { initial: [], size });
        const placeholder = placeholderOf(trigger);
        for (const property of ["height", "font-size", "padding-left", "padding-right"])
          expect(computed(placeholder, property)).toBe(computed(reference, property));
      },
    );

    it("should keep a small trigger as tall as its tags when the first tag comes", async () => {
      const trigger = (): HTMLElement =>
        document.querySelector<HTMLElement>(".lyra-dialog__trigger")!;
      await renderChips("shadow", 800, { initial: [], size: "small" });
      const placeholder = placeholderOf(trigger());
      const placeholderHeight = computed(placeholder, "height");
      const { height } = trigger().getBoundingClientRect();
      await userEvent.click(placeholder);
      await pick("Pass");
      await expect.poll(() => chip(trigger(), "Pass")).toBeDefined();
      expect(computed(chip(trigger(), "Pass"), "height")).toBe(placeholderHeight);
      expect(trigger().getBoundingClientRect().height).toBe(height);
    });

    it("should keep the placeholder of an outlined trigger as text", async () => {
      const trigger = await renderChips("outlined", 800, { initial: [] });
      expect(placeholderOf(trigger).classList.contains("lyra-btn")).toBe(false);
    });

    it("should take no clicks in the room around its tags", async () => {
      for (const variant of ["shadow", "text"] as const) {
        const trigger = await renderChips(variant, 200, { initial: ["Pass"] });
        const room = trigger.getBoundingClientRect();
        const hit = document.elementFromPoint(
          room.right - 5,
          room.top + room.height / 2,
        );
        expect(hit).not.toBeNull();
        expect(trigger.contains(hit)).toBe(false);
      }
    });

    it("should take a drop anywhere on it while a drag it can take runs", async () => {
      const trigger = await renderChips("shadow", 200, {
        initial: ["Pass"],
        haulType: "label",
        dragging: {
          key: "drag",
          source: { key: "list", type: "label" },
          items: [{ key: "New", type: "label" }],
        },
      });
      const room = trigger.getBoundingClientRect();
      const hit = document.elementFromPoint(room.right - 5, room.top + room.height / 2);
      expect(hit).toBe(trigger);
    });

    it("should open from no tag of a preview", async () => {
      const trigger = await renderChips("text", 200, { preview: true });
      // A preview reads as disabled, which a user can still click.
      chip(trigger, "Pass").click();
      await scheduler.nextFrame();
      expect(document.querySelector(".lyra-dialog__dialog")).toBeNull();
    });

    describe("dialog opened at a tag", () => {
      const VIEWPORT = { width: window.innerWidth, height: window.innerHeight };
      beforeEach(async () => {
        await page.viewport(1200, 800);
      });
      afterEach(async () => {
        await page.viewport(VIEWPORT.width, VIEWPORT.height);
      });

      it("should open beside the placeholder of an empty trigger", async () => {
        const trigger = await renderChips("shadow", 260, {
          initial: [],
          stepped: true,
        });
        const placeholder = placeholderOf(trigger);
        await userEvent.click(placeholder);
        await expect.poll(() => besides(placeholder)).toBe(true);
      });

      it("should keep its x but follow its tag down as tags are added", async () => {
        const trigger = await renderChips("shadow", 260, {
          initial: ["Pass", "Calibration"],
          stepped: true,
          sinks: true,
        });
        const left = await openAt(chip(trigger, "Pass"));
        for (const name of ["Hotfire", "Stand 2", "Cold flow"]) {
          await pick(name);
          await expect.poll(() => meets(chip(trigger, "Pass"))).toBe(true);
          expect(dialogBox().left).toBe(left);
        }
      });

      it("should keep its x as tags go", async () => {
        const trigger = await renderChips("shadow", 260, {
          stepped: true,
          sinks: true,
        });
        const left = await openAt(chip(trigger, "Calibration"));
        for (const name of ["Hotfire", "Stand 2"]) {
          await pick(name);
          await expect.poll(() => meets(chip(trigger, "Calibration"))).toBe(true);
          expect(dialogBox().left).toBe(left);
        }
      });

      it("should keep its x when its tag folds into the count", async () => {
        const trigger = await renderChips("shadow", 120, {
          initial: ["Pass"],
          stepped: true,
          sinks: true,
        });
        const left = await openAt(chip(trigger, "Pass"));
        await pick("Hotfire");
        await expect.poll(() => meets(chip(trigger, "Pass"))).toBe(true);
        expect(dialogBox().left).toBe(left);
        await pick("Stand 2");
        await pick("Cold flow");
        await expect
          .poll(() => chip(trigger, "Pass").hasAttribute("data-hidden"))
          .toBe(true);
        expect(dialogBox().left).toBe(left);
      });

      it("should stay in the window when its tag goes and the window narrows", async () => {
        const trigger = await renderChips("shadow", 260, {
          initial: ["Pass", "Calibration"],
          stepped: true,
        });
        const left = await openAt(chip(trigger, "Pass"));
        await pick("Pass");
        await expect.poll(() => chip(trigger, "Pass")).toBeUndefined();
        expect(dialogBox().left).toBe(left);
        await page.viewport(300, 800);
        await expect.poll(inWindow).toBe(true);
      });

      it("should go back beside its tag when the window resizes", async () => {
        const trigger = await renderChips("shadow", 260, {
          initial: ["Pass", "Calibration"],
          stepped: true,
          sinks: true,
        });
        await openAt(chip(trigger, "Pass"));
        await pick("Stand 2");
        await expect.poll(() => meets(chip(trigger, "Pass"))).toBe(true);
        await page.viewport(1100, 800);
        await expect.poll(() => besides(chip(trigger, "Pass"))).toBe(true);
      });
    });
  });

  describe("opening", () => {
    it("should scroll a static list to the choice", async () => {
      const dialog = await openDialog(await renderChoice(listSelect(false)));
      await expect.poll(() => isInView(dialog, CHOICE)).toBe(true);
    });

    it("should scroll a virtual list to the choice", async () => {
      const dialog = await openDialog(await renderChoice(listSelect(true)));
      await expect.poll(() => isInView(dialog, CHOICE)).toBe(true);
    });

    it("should scroll a list of fixed options to the choice", async () => {
      const trigger = await renderChoice(
        <Select.Simple<string> resourceName="key" value={CHOICE} onChange={() => {}}>
          {fixedOptions()}
        </Select.Simple>,
      );
      const dialog = await openDialog(trigger);
      await expect.poll(() => isInView(dialog, CHOICE)).toBe(true);
    });

    it("should scroll a multiple select to its first choice in the list", async () => {
      const trigger = await renderChoice(
        <Select.Simple<string>
          resourceName="key"
          multiple
          value={["key-59", "key-30"]}
          onChange={() => {}}
        >
          {fixedOptions()}
        </Select.Simple>,
      );
      const dialog = await openDialog(trigger);
      await expect.poll(() => isInView(dialog, "key-30")).toBe(true);
    });

    it("should scroll to a choice that loads after the dialog opens", async () => {
      const { container, rerender } = await renderThemed(
        <Shortcut.Provider>{listSelect(true, [])}</Shortcut.Provider>,
      );
      const dialog = await openDialog(
        container.querySelector(".lyra-dialog__trigger") as Element,
      );
      // The first try at the reveal finds no options.
      await scheduler.nextFrame();
      await rerender(<Shortcut.Provider>{listSelect(true)}</Shortcut.Provider>);
      await expect.poll(() => isInView(dialog, CHOICE)).toBe(true);
    });

    it.each([
      [
        "scrolls",
        (scroll: Element) =>
          scroll.dispatchEvent(new WheelEvent("wheel", { bubbles: true })),
      ],
      ["moves the cursor", async () => await userEvent.keyboard("{ArrowDown}")],
    ])("should not scroll to a late choice once the user %s", async (_, act) => {
      const early = MANY_KEYS.filter((key) => key !== CHOICE);
      const { container, rerender } = await renderThemed(
        <Shortcut.Provider>{listSelect(true, early)}</Shortcut.Provider>,
      );
      const dialog = await openDialog(
        container.querySelector(".lyra-dialog__trigger") as Element,
      );
      const scroll = dialog.querySelector(".lyra-list__scroll") as Element;
      // The reveal waits for the choice once the dialog shows.
      await scheduler.nextFrame();
      await act(scroll);
      await rerender(<Shortcut.Provider>{listSelect(true)}</Shortcut.Provider>);
      await scheduler.nextFrame();
      await scheduler.nextFrame();
      expect(scroll.scrollTop).toBe(0);
    });

    it("should not scroll to a late choice once the user searches", async () => {
      const early = MANY_KEYS.filter((key) => key !== CHOICE);
      const select = (data: string[]): ReactElement => (
        <Shortcut.Provider>
          <>{listSelect(true, data, () => {})}</>
        </Shortcut.Provider>
      );
      const { container, rerender } = await renderThemed(select(early));
      const dialog = await openDialog(
        container.querySelector(".lyra-dialog__trigger") as Element,
      );
      await scheduler.nextFrame();
      (dialog.querySelector("input") as HTMLInputElement).focus();
      await userEvent.keyboard("k");
      await rerender(select(MANY_KEYS));
      await scheduler.nextFrame();
      await scheduler.nextFrame();
      expect(dialog.querySelector(".lyra-list__scroll")?.scrollTop).toBe(0);
    });

    it("should move the hover on from the choice", async () => {
      const onChange = vi.fn();
      const trigger = await renderChoice(
        <Select.Simple<string> resourceName="key" value={CHOICE} onChange={onChange}>
          {fixedOptions()}
        </Select.Simple>,
      );
      await openDialog(trigger);
      await userEvent.keyboard("{ArrowDown}{Enter}");
      await expect
        .poll(() => onChange)
        .toHaveBeenCalledWith("key-51", expect.anything());
    });

    it("should move to the first match of a search, not on from the choice", async () => {
      const trigger = await renderChoice(listSelect(false, MANY_KEYS, () => {}));
      const dialog = await openDialog(trigger);
      (dialog.querySelector("input") as HTMLInputElement).focus();
      await userEvent.keyboard("key{ArrowDown}");
      await expect
        .poll(() => dialog.querySelector(`.${CSS.M("hovered")}`)?.textContent)
        .toBe("key-0");
    });

    it("should move on from the choice after a hover in an earlier open", async () => {
      const onChange = vi.fn();
      const trigger = await renderChoice(
        <Select.Simple<string> resourceName="key" value={CHOICE} onChange={onChange}>
          {fixedOptions()}
        </Select.Simple>,
      );
      await openDialog(trigger);
      // A hover moves only once the pointer moves between two places.
      for (const name of ["key-47", "key-48"])
        await userEvent.hover(page.getByRole("option", { name, exact: true }));
      await userEvent.keyboard("{Escape}");
      await expect.poll(() => document.querySelector("[role='dialog']")).toBeNull();
      await openDialog(trigger);
      await userEvent.keyboard("{ArrowDown}{Enter}");
      await expect
        .poll(() => onChange)
        .toHaveBeenCalledWith("key-51", expect.anything());
    });

    it("should not scroll to the choice of a list outside a select dialog", async () => {
      const scroll = vi.spyOn(Element.prototype, "scrollIntoView");
      onTestFinished(() => scroll.mockRestore());
      await renderThemed(
        <Shortcut.Provider>
          <Dialog.Frame variant="modal" visible>
            <Dialog.Dialog>
              <Select.Frame<string, undefined>
                data={MANY_KEYS}
                value={CHOICE}
                onChange={() => {}}
              >
                <Select.List>
                  <Select.Items<string>>
                    {({ key, ...p }) => (
                      <Select.Item key={key} {...p}>
                        {p.itemKey}
                      </Select.Item>
                    )}
                  </Select.Items>
                </Select.List>
              </Select.Frame>
            </Dialog.Dialog>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      await scheduler.nextFrame();
      await scheduler.nextFrame();
      expect(scroll).not.toHaveBeenCalled();
    });

    it("should show the dialog already scrolled to the choice", async () => {
      const trigger = await renderChoice(listSelect(false));
      const shown: boolean[] = [];
      const observer = new MutationObserver(() => {
        const dialog = document.querySelector("[role='dialog']");
        if (shown.length > 0 || !dialog?.classList.contains(CSS.visible(true))) return;
        shown.push(isInView(dialog, CHOICE));
      });
      observer.observe(document.body, {
        subtree: true,
        childList: true,
        attributeFilter: ["class"],
      });
      onTestFinished(() => observer.disconnect());
      await openDialog(trigger);
      expect(shown).toEqual([true]);
    });

    it("should scroll a virtual list to the choice when it opens again", async () => {
      const trigger = await renderChoice(listSelect(true));
      const first = await openDialog(trigger);
      await expect.poll(() => isInView(first, CHOICE)).toBe(true);
      first.querySelector(".lyra-list__scroll")?.scrollTo({ top: 0 });
      await userEvent.keyboard("{Escape}");
      await expect.poll(() => document.querySelector("[role='dialog']")).toBeNull();
      const second = await openDialog(trigger);
      await expect.poll(() => isInView(second, CHOICE)).toBe(true);
    });
  });

  describe("footer", () => {
    it("should keep its height when the list overflows the dialog", async () => {
      const { lastElementChild: footer } = await renderFooter();
      expect(footer?.getBoundingClientRect().height).toBe(FOOTER_HEIGHT);
    });

    it("should line up its options and divider with the options of the list", async () => {
      const { body, listed, divider, pinned } = await renderPinnedOptions("dialog");
      expect(pinned.left).toBe(listed.left);
      expect(pinned.right).toBe(listed.right);
      expect(divider.left).toBe(listed.left);
      expect(divider.right).toBe(listed.right);
      expect(body.bottom - pinned.bottom).toBe(listed.left - body.left);
    });

    it("should leave its options in a menu where the panel puts them", async () => {
      const { body, border, listed, divider, pinned } =
        await renderPinnedOptions("menu");
      expect(pinned.left).toBe(listed.left);
      expect(pinned.right).toBe(listed.right);
      expect(divider.left).toBe(listed.left);
      expect(body.bottom - pinned.bottom).toBe(border);
    });

    it("should not inset a footer that pins no option", async () => {
      const body = await renderFooter();
      expect(body.lastElementChild?.getBoundingClientRect().left).toBe(
        body.getBoundingClientRect().left + body.clientLeft,
      );
    });

    it("should set a create button apart with the space it has at its sides", async () => {
      const body = await renderFooter(
        <Button.CreateListItem size="small">Create key</Button.CreateListItem>,
      );
      const button = page.getByRole("button", { name: "Create key" }).element();
      const line = body.querySelector(".lyra-select__divider") as Element;
      const { left, top } = button.getBoundingClientRect();
      const { left: lineLeft, bottom } = line.getBoundingClientRect();
      expect(lineLeft).toBe(left);
      expect(top - bottom).toBe(
        left - body.getBoundingClientRect().left - body.clientLeft,
      );
    });

    it("should draw no divider above a hint", async () => {
      const body = await renderFooter(<Text.Text>Or type a time</Text.Text>);
      const line = body.querySelector(".lyra-select__divider") as Element;
      expect(computed(line, "display")).toBe("none");
    });

    it("should hide its divider once nothing is left under it", async () => {
      const body = await renderFooter(<LeavingButton />);
      const line = body.querySelector(".lyra-select__divider") as Element;
      expect(computed(line, "display")).not.toBe("none");
      await userEvent.click(page.getByRole("button", { name: "Create key" }));
      await expect.poll(() => computed(line, "display")).toBe("none");
    });
  });

  describe("list under a search field", () => {
    it("should square its top corners and join the field", async () => {
      const trigger = await renderChoice(listSelect(false, ["a", "b"], () => {}));
      const dialog = await openDialog(trigger);
      const scroll = dialog.querySelector(".lyra-list__scroll") as HTMLElement;
      const frame = scroll.parentElement as Element;
      const field = frame.previousElementSibling as Element;
      expect(computed(scroll, "border-top-left-radius")).toBe("0px");
      expect(computed(scroll, "border-top-right-radius")).toBe("0px");
      const radius = computed(
        frame.parentElement as Element,
        "border-bottom-left-radius",
      );
      expect(radius).not.toBe("0px");
      expect(computed(scroll, "border-bottom-left-radius")).toBe(radius);
      expect(computed(scroll, "border-bottom-right-radius")).toBe(radius);
      expect(
        field.getBoundingClientRect().bottom - scroll.getBoundingClientRect().top,
      ).toBe(scroll.clientTop);
    });
  });

  describe("fixed item label", () => {
    it("should fill the trigger up to the caret", async () => {
      const { label, fixed, caret } = await renderFixedLabel();
      expect(fixed.getBoundingClientRect().width).toBe(
        label.getBoundingClientRect().width,
      );
      expect(computed(caret, "margin-left")).toBe("0px");
    });
  });

  describe("clearable shadow single trigger", () => {
    const renderClearable = async (
      onChange: (key: string | null) => void,
    ): Promise<HTMLElement> => {
      const { container } = await renderThemed(
        <Dialog.Frame>
          <Select.Frame<string, undefined> value="time" onChange={onChange} allowNone>
            <Select.SingleTrigger variant="shadow" placeholder="Pick" clearable />
            <Select.Dialog>
              <Select.Item itemKey="time">Time</Select.Item>
            </Select.Dialog>
          </Select.Frame>
        </Dialog.Frame>,
      );
      const trigger = container.querySelector<HTMLElement>(".lyra-dialog__trigger");
      assert(trigger != null);
      return trigger;
    };

    const clearOf = (trigger: HTMLElement): HTMLElement => {
      const clear = trigger.querySelector<HTMLElement>(".lyra-select-clear__button");
      assert(clear != null);
      return clear;
    };

    it("should show its clear button in place of its caret on hover", async () => {
      const trigger = await renderClearable(vi.fn());
      expect(computed(clearOf(trigger), "opacity")).toBe("0");
      await userEvent.hover(trigger);
      await expect.poll(() => computed(clearOf(trigger), "opacity")).toBe("1");
      const caret = trigger.querySelector(".lyra-caret-animated");
      assert(caret != null);
      expect(computed(caret, "visibility")).toBe("hidden");
    });

    it("should clear the selection from the button on its caret", async () => {
      const onChange = vi.fn();
      const trigger = await renderClearable(onChange);
      await userEvent.hover(trigger);
      await userEvent.click(clearOf(trigger));
      expect(onChange).toHaveBeenLastCalledWith(null, expect.anything());
    });
  });

  describe("end content", () => {
    it("should sit right before the caret", async () => {
      const { trigger, label, end, caret } = await renderEndContent("400px");
      const gap = parseFloat(computed(trigger, "column-gap"));
      expect(
        end.getBoundingClientRect().left - label.getBoundingClientRect().right,
      ).toBeCloseTo(gap, 0);
      expect(computed(caret, "margin-left")).toBe("0px");
    });

    it("should hide in a collapsed trigger", async () => {
      const { end } = await renderEndContent("100px");
      expect(computed(end, "display")).toBe("none");
    });
  });

  describe("text buttons", () => {
    it("should mark the chosen button in the subtle selection tier", async () => {
      const button = await renderButtons("text");
      const chosen = button("One");
      expect(computed(chosen, "background-color")).toBe(
        resolve("var(--pluto-selected-subtle-bg)"),
      );
      expect(computed(chosen, "color")).toBe(
        resolve("var(--pluto-selected-subtle-color)"),
      );
      expect(computed(chosen, "box-shadow")).toContain(
        resolve("var(--pluto-selected-subtle-border-color)"),
      );
    });

    it("should shade the other buttons", async () => {
      const button = await renderButtons("text");
      expect(computed(button("A much longer second option"), "color")).toBe(
        resolve("var(--pluto-gray-l9)"),
      );
    });
  });

  describe("cards", () => {
    it("should share the width equally", async () => {
      const button = await renderButtons("card");
      expect(button("One").getBoundingClientRect().width).toBe(
        button("A much longer second option").getBoundingClientRect().width,
      );
    });

    it("should keep the cards of a row at the same height", async () => {
      const { getByRole } = await renderThemed(
        <Select.Buttons value={1} onChange={() => {}} variant="card">
          <Select.Item itemKey={1}>One</Select.Item>
          <Select.Item itemKey={2}>
            <Text.Text>Two</Text.Text>
            <Text.Text>Description</Text.Text>
          </Select.Item>
        </Select.Buttons>,
      );
      const [short, tall] = getByRole("button").elements();
      expect(short.getBoundingClientRect().height).toBe(
        tall.getBoundingClientRect().height,
      );
    });

    it("should rest an unchosen card half a gray step above the page", async () => {
      const button = await renderButtons("card");
      const card = button("A much longer second option");
      expect(computed(card, "background-color")).toBe(
        resolve("var(--pluto-gray-l1-l2)"),
      );
      expect(computed(card, "border-top-color")).toBe(resolve("var(--pluto-gray-l6)"));
    });
  });

  describe("fixed options", () => {
    it("should keep each option as tall as its content", async () => {
      const options = await renderTwoLineOptions();
      expect(options).toHaveLength(TWO_LINE_KEYS.length);
      options.forEach((option) =>
        expect(option.clientHeight).toBe(option.scrollHeight),
      );
    });

    it("should scroll the options that do not fit the dialog", async () => {
      const options = await renderTwoLineOptions();
      const last = options[options.length - 1];
      const scroll = last.closest(".lyra-list__scroll")!;
      const bottom = (el: Element): number => el.getBoundingClientRect().bottom;
      expect(bottom(last)).toBeGreaterThan(bottom(scroll));
      await userEvent.wheel(scroll, { delta: { y: 1000 } });
      await expect.poll(() => bottom(last)).toBeLessThanOrEqual(bottom(scroll));
    });

    it("should show the new options when they shrink under a scrolled list", async () => {
      const keys = (prefix: string, count: number): string[] =>
        Array.from({ length: count }, (_, i) => `${prefix}-${i}`);
      const select = (data: string[]): ReactElement => (
        <Select.Single<string, undefined>
          resourceName="channel"
          value="old-0"
          onChange={() => {}}
          data={data}
          initialVisible
          allowNone
        >
          {({ key, ...rest }) => (
            <Select.Item key={key} {...rest} textValue={rest.itemKey}>
              {rest.itemKey}
            </Select.Item>
          )}
        </Select.Single>
      );
      const { getByRole, getByText, rerender } = await renderThemed(
        select(keys("old", 200)),
      );
      const scroll = getByRole("listbox").element();
      await expect.poll(() => scroll.scrollHeight).toBeGreaterThan(5000);
      // The dialog scrolls to its choice a frame after it shows.
      const dialog = getByRole("dialog").element();
      await placed(dialog);
      await scheduler.nextFrame();
      scroll.scrollTop = scroll.scrollHeight;
      await expect.poll(() => getByText("old-199").elements().length).toBe(1);

      await rerender(select(keys("new", 3)));

      await expect.poll(() => getByText("new-0").elements().length).toBe(1);
      expect(getByRole("dialog").element().isConnected).toBe(true);
      expect(getByRole("listbox").element()).toBe(scroll);
      expect(scroll.scrollTop).toBeLessThanOrEqual(
        Math.max(0, scroll.scrollHeight - scroll.clientHeight),
      );
    });
  });

  describe("checkable items", () => {
    const rect = (el: Element): DOMRect => el.getBoundingClientRect();

    it("should inset the box as far from the left edge as from the top", async () => {
      const item = (await renderCheckable())("type-1").closest(".lyra-list__item")!;
      const box = rect(item.querySelector(".lyra-input__checkbox-indicator")!);
      expect(box.left - rect(item).left).toBeCloseTo(box.top - rect(item).top, 0);
    });

    it("should show the hidden checkbox of an unselected item while it has keyboard focus", async () => {
      const item = (await renderCheckable(undefined, []))("type-1").closest(
        ".lyra-list__item",
      )!;
      const box = item.querySelector(".lyra-input__checkbox")!;
      expect(computed(box, "opacity")).toBe("0");
      // WebKit leaves checkboxes out of the tab order.
      box.querySelector("input")!.focus({ focusVisible: true });
      await expect.poll(() => computed(box, "opacity")).toBe("1");
    });

    it("should keep a checkbox in the content in its place", async () => {
      const find = await renderCheckable(
        <Input.Checkbox value={false} onChange={() => {}} aria-label="Favorite" />,
      );
      const favorite = find("type-1")
        .closest(".lyra-list__item")!
        .querySelector('.lyra-input__checkbox:has(> [aria-label="Favorite"])')!;
      expect(computed(favorite, "margin-left")).toBe("0px");
      expect(computed(favorite, "margin-right")).toBe("0px");
    });

    it("should keep each heading over its column", async () => {
      const find = await renderCheckable();
      expect(rect(find("Type")).left).toBeCloseTo(rect(find("type-1")).left, 0);
      expect(rect(find("Channel")).left).toBeCloseTo(rect(find("channel-1")).left, 0);
    });
  });

  describe("views", () => {
    it("should press Back with Enter and pick nothing", async () => {
      const onChange = await renderEditable();
      // Space opens the view from the focused button, so the opener has the focus in
      // every browser.
      (page.getByRole("button", { name: "Edit low" }).element() as HTMLElement).focus();
      await userEvent.keyboard(" ");
      await expect.element(page.getByText("Editing low")).toBeVisible();
      await expect.element(page.getByRole("button", { name: "Back" })).toHaveFocus();
      await userEvent.keyboard("{Enter}");
      await expect.element(page.getByText("Editing low")).not.toBeInTheDocument();
      await expect
        .element(page.getByRole("button", { name: "Edit low" }))
        .toHaveFocus();
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should open the view again with Enter on the opener and pick nothing", async () => {
      const onChange = await renderEditable();
      const opener = page.getByRole("button", { name: "Edit low" });
      (opener.element() as HTMLElement).focus();
      await userEvent.keyboard("{Enter}");
      await expect.element(page.getByRole("button", { name: "Back" })).toHaveFocus();
      await userEvent.keyboard("{Enter}");
      await expect.element(opener).toHaveFocus();
      await userEvent.keyboard("{Enter}");
      await expect.element(page.getByText("Editing low")).toBeVisible();
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should not move the hover with an arrow key on the opener", async () => {
      const onChange = await renderEditable();
      (page.getByRole("button", { name: "Edit low" }).element() as HTMLElement).focus();
      await userEvent.keyboard("{ArrowDown}");
      await userEvent.click(page.getByPlaceholder("Search levels..."));
      await userEvent.keyboard("{Enter}");
      await expect
        .poll(() => onChange)
        .toHaveBeenCalledWith(["low"], {
          clicked: "low",
        });
    });

    it("should keep the keys from the options while a view shows", async () => {
      const onChange = await renderEditable();
      await openView();
      await userEvent.click(page.getByLabelText("Name"));
      await userEvent.keyboard("{ArrowDown}{ArrowDown}{Enter}");
      expect(onChange).not.toHaveBeenCalled();
      await userEvent.click(page.getByRole("button", { name: "Back" }));
      await userEvent.click(page.getByPlaceholder("Search levels..."));
      await userEvent.keyboard("{Enter}");
      await expect
        .poll(() => onChange)
        .toHaveBeenCalledWith(["low"], {
          clicked: "low",
        });
    });

    it("should answer the keys again after the dialog closes on a view", async () => {
      const onChange = await renderEditable();
      await openView();
      await userEvent.keyboard("{Escape}");
      await expect.element(page.getByText("Editing low")).not.toBeInTheDocument();
      await openEditable();
      await userEvent.keyboard("{ArrowDown}{Enter}");
      await expect.poll(() => onChange).toHaveBeenCalledOnce();
    });

    it("should fill the minimum height of the dialog with the list", async () => {
      const Tall = (): ReactElement => {
        const { data, getItem } = List.useStaticData<string, MenuEntry>({
          data: MENU_ENTRIES,
        });
        return (
          <Shortcut.Provider>
            <Select.Single<string, MenuEntry>
              data={data}
              getItem={getItem}
              value={undefined}
              onChange={() => {}}
              resourceName="Entry"
              dialogProps={{ style: { minHeight: "60rem" } }}
            >
              {renderMenuEntry}
            </Select.Single>
          </Shortcut.Provider>
        );
      };
      await renderThemed(<Tall />);
      await userEvent.click(page.getByRole("button", { name: "Entry" }));
      await expect.element(page.getByRole("option", { name: "Second" })).toBeVisible();
      const dialog = document.querySelector(".lyra-select__dialog")!;
      const list = dialog.querySelector(".lyra-dialog-views > :last-child")!;
      const style = getComputedStyle(dialog);
      const inner =
        dialog.getBoundingClientRect().bottom -
        Number.parseFloat(style.borderBottomWidth) -
        Number.parseFloat(style.paddingBottom);
      expect(list.getBoundingClientRect().bottom).toBeCloseTo(inner, 0);
    });

    it("should join the search and the list over one hairline", async () => {
      await renderEditable();
      const views = document.querySelector(
        ".lyra-select__dialog > .lyra-dialog-views",
      )!;
      const [search, list] = Array.from(views.children);
      expect(computed(search, "border-bottom-left-radius")).toBe("0px");
      expect(computed(list, "border-top-left-radius")).toBe("0px");
      expect(list.getBoundingClientRect().top).toBe(
        search.getBoundingClientRect().bottom - 1,
      );
    });
  });

  describe("option menu", () => {
    it("should open the menu of the hovered option on Shift+F10", async () => {
      await openMenuSingle();
      await userEvent.keyboard("{Shift>}{F10}{/Shift}");
      await expect
        .element(page.getByRole("menuitem", { name: "menu for 2" }))
        .toBeVisible();
    });

    it("should open the menu of the hovered option on the Menu key", async () => {
      await openMenuSingle();
      await userEvent.keyboard("{ContextMenu}");
      await expect
        .element(page.getByRole("menuitem", { name: "menu for 2" }))
        .toBeVisible();
    });

    it("should keep the focus in the search after a right click and Escape", async () => {
      await openMenuSingle({ searchable: true });
      const search = page.getByRole("textbox");
      await expect.element(search).toHaveFocus();
      await userEvent.click(page.getByRole("option", { name: "Second" }), {
        button: "right",
      });
      const item = page.getByRole("menuitem", { name: "menu for 2" });
      await expect.element(item).toBeVisible();
      await userEvent.keyboard("{Escape}");
      await expect.element(item).not.toBeInTheDocument();
      await expect.element(search).toHaveFocus();
    });

    it("should leave an option that hasMenu refuses to the platform", async () => {
      const prevented = vi.fn();
      const record = (e: MouseEvent): void => prevented(e.defaultPrevented);
      window.addEventListener("contextmenu", record);
      onTestFinished(() => window.removeEventListener("contextmenu", record));
      await openMenuSingle({ hasMenu: (key) => key !== "2" });
      const second = page.getByRole("option", { name: "Second" });
      await userEvent.click(second, { button: "right" });
      await userEvent.keyboard("{Shift>}{F10}{/Shift}");
      expect(prevented).toHaveBeenCalledWith(false);
      expect(prevented).not.toHaveBeenCalledWith(true);
      // With no menu open, Escape closes the dialog.
      await userEvent.keyboard("{Escape}");
      await expect.element(second).not.toBeInTheDocument();
    });
  });

  describe("menu of a chosen item", () => {
    it("should open over the trigger of a single select and leave the options closed", async () => {
      await renderThemed(<ChosenSingle value="1" />);
      await userEvent.click(page.getByText("First", { exact: true }), {
        button: "right",
      });
      await expect
        .element(page.getByRole("menuitem", { name: "menu for 1" }))
        .toBeVisible();
      await expect.element(page.getByRole("option")).not.toBeInTheDocument();
    });

    it("should give a single select with no value no menu", async () => {
      await renderThemed(<ChosenSingle />);
      await userEvent.click(page.getByRole("button", { name: "Entry" }), {
        button: "right",
      });
      await expect.element(page.getByRole("menuitem")).not.toBeInTheDocument();
    });

    it("should open over the tag that the pointer is on", async () => {
      await renderThemed(<ChosenMultiple />);
      await userEvent.click(page.getByText("Second", { exact: true }), {
        button: "right",
      });
      await expect
        .element(page.getByRole("menuitem", { name: "menu for 2" }))
        .toBeVisible();
      await expect.element(page.getByRole("option")).not.toBeInTheDocument();
    });
  });

  describe("a trigger with a menu", () => {
    it("should open the menu of the chosen item while it is read-only", async () => {
      await renderThemed(<ChosenSingle value="1" preview />);
      await userEvent.click(page.getByText("First", { exact: true }), {
        button: "right",
      });
      await expect
        .element(page.getByRole("menuitem", { name: "menu for 1" }))
        .toBeVisible();
    });

    it("should open no menu when it shows only an icon", async () => {
      await renderThemed(
        <ChosenSingle
          value="1"
          triggerProps={{ iconOnly: true, icon: <Icon.Device /> }}
        />,
      );
      await userEvent.click(page.getByRole("button", { name: "Entry" }), {
        button: "right",
      });
      await expect.element(page.getByRole("menuitem")).not.toBeInTheDocument();
    });

    it("should keep the menu keys from the open options behind its menu", async () => {
      await renderThemed(<ChosenSingle value="1" menu={entryMenu} initialHover={1} />);
      const trigger = page.getByRole("button", { name: /First/ });
      await userEvent.click(trigger);
      const option = page.getByRole("option", { name: "Second" });
      await expect.element(option).toBeVisible();
      await userEvent.click(trigger, { button: "right" });
      const item = page.getByRole("menuitem", { name: "menu for 1" });
      await expect.element(item).toBeVisible();
      await userEvent.keyboard("{Shift>}{F10}{/Shift}");
      await userEvent.keyboard("{ContextMenu}");
      expect(page.getByRole("menuitem").elements()).toEqual([item.element()]);
      // The same key opens the menu of the option once the menu of the trigger closes.
      await userEvent.keyboard("{Escape}");
      await expect.element(item).not.toBeInTheDocument();
      await expect.element(option).toBeVisible();
      await userEvent.keyboard("{Shift>}{F10}{/Shift}");
      await expect
        .element(page.getByRole("menuitem", { name: "menu for 2" }))
        .toBeVisible();
    });

    it("should close its open options after an item of the menu acts", async () => {
      await renderThemed(<ChosenSingle value="1" />);
      const trigger = page.getByRole("button", { name: /First/ });
      await userEvent.click(trigger);
      const option = page.getByRole("option", { name: "Second" });
      await expect.element(option).toBeVisible();
      await userEvent.click(trigger, { button: "right" });
      const item = page.getByRole("menuitem", { name: "menu for 1" });
      await expect.element(item).toBeVisible();
      await expect.element(option).toBeVisible();
      await userEvent.click(item);
      await expect.element(item).not.toBeInTheDocument();
      await expect.element(option).not.toBeInTheDocument();
    });
  });

  describe("keys in a select of a menu", () => {
    it.each(["the options", "the trigger"])(
      "should not reach the open options from a menu over %s",
      async (over) => {
        const onChange = vi.fn();
        const onLabel = vi.fn();
        await renderThemed(<LabeledSingle onChange={onChange} onLabel={onLabel} />);
        const trigger = page.getByRole("button", { name: /First/ });
        await userEvent.click(trigger);
        const option = page.getByRole("option", { name: "Second" });
        await expect.element(option).toBeVisible();
        await userEvent.click(over === "the trigger" ? trigger : option, {
          button: "right",
        });
        await userEvent.click(page.getByRole("menuitem", { name: "Labels" }));
        await userEvent.fill(page.getByPlaceholder("Search labels..."), "abort");
        await expect
          .element(page.getByRole("option", { name: "Passed" }))
          .not.toBeInTheDocument();
        await userEvent.keyboard("{Enter}");
        await expect.poll(() => onLabel.mock.calls.map(([key]) => key)).toEqual(["b"]);
        expect(onChange).not.toHaveBeenCalled();
      },
    );

    it("should reach the options again once the menu closes", async () => {
      const onChange = vi.fn();
      await renderThemed(<LabeledSingle onChange={onChange} onLabel={() => {}} />);
      await userEvent.click(page.getByRole("button", { name: /First/ }));
      const option = page.getByRole("option", { name: "Second" });
      await expect.element(option).toBeVisible();
      await userEvent.click(option, { button: "right" });
      const item = page.getByRole("menuitem", { name: "Labels" });
      await expect.element(item).toBeVisible();
      await userEvent.keyboard("{Escape}");
      await expect.element(item).not.toBeInTheDocument();
      await userEvent.keyboard("{Enter}");
      await expect.poll(() => onChange.mock.calls.map(([key]) => key)).toEqual(["2"]);
    });
  });

  // A select in a list item would otherwise select that item too.
  describe("a click on an item of a menu", () => {
    it("should not reach the elements around a trigger", async () => {
      const handleClick = vi.fn();
      await renderThemed(
        <div onClick={handleClick}>
          <ChosenSingle value="1" />
        </div>,
      );
      await userEvent.click(page.getByText("First", { exact: true }), {
        button: "right",
      });
      const item = page.getByRole("menuitem", { name: "menu for 1" });
      await userEvent.click(item);
      await expect.element(item).not.toBeInTheDocument();
      expect(handleClick).not.toHaveBeenCalled();
    });

    it("should not reach the elements around the select of an option", async () => {
      const handleClick = vi.fn();
      await renderThemed(
        <div onClick={handleClick}>
          <MenuSingle />
        </div>,
      );
      await userEvent.click(page.getByRole("button", { name: "Entry" }));
      await expect.element(page.getByRole("option", { name: "Second" })).toBeVisible();
      handleClick.mockClear();
      await userEvent.keyboard("{Shift>}{F10}{/Shift}");
      const item = page.getByRole("menuitem", { name: "menu for 2" });
      await userEvent.click(item);
      await expect.element(item).not.toBeInTheDocument();
      expect(handleClick).not.toHaveBeenCalled();
    });
  });

  describe("closeOnMenuItem", () => {
    it.each([
      { closeOnMenuItem: true, open: 0 },
      { closeOnMenuItem: false, open: 1 },
    ])(
      "should leave $open dialogs open after an item acts with $closeOnMenuItem",
      async ({ closeOnMenuItem, open }) => {
        await openMenuSingle({ closeOnMenuItem });
        await userEvent.keyboard("{Shift>}{F10}{/Shift}");
        await userEvent.click(page.getByRole("menuitem", { name: "menu for 2" }));
        await expect.element(page.getByRole("menuitem")).not.toBeInTheDocument();
        await expect
          .poll(() => page.getByRole("option", { name: "Second" }).elements())
          .toHaveLength(open);
      },
    );
  });
});

describe("trigger with a status", () => {
  const single = (
    value: string,
    triggerProps?: Select.SingleTriggerProps,
  ): ReactElement => (
    <Select.Simple<string>
      value={value}
      onChange={() => {}}
      resourceName="port"
      triggerProps={{ icon: <Icon.Device />, ...triggerProps }}
    >
      <Select.Item itemKey="1">Port 1</Select.Item>
    </Select.Simple>
  );

  const multiple = (value: string[]): ReactElement => (
    <Select.Simple<string>
      multiple
      value={value}
      onChange={() => {}}
      resourceName="port"
    >
      <Select.Item itemKey="1">Port 1</Select.Item>
    </Select.Simple>
  );

  /** @returns the trigger of the control in a field that shows the status, if any. */
  const renderTrigger = async (
    control: ReactElement,
    status?: "error" | "warning",
  ): Promise<HTMLElement> => {
    const { container } = await renderThemed(
      <Input.Item showLabel={false} showHelpText={false} status={status} helpText="Bad">
        {control}
      </Input.Item>,
    );
    const trigger = container.querySelector<HTMLElement>(".lyra-dialog__trigger");
    assert(trigger != null);
    return trigger;
  };

  /** @returns the text color of the trigger and of each part in it. */
  const colors = (trigger: HTMLElement): string[] =>
    [trigger, ...trigger.querySelectorAll("*")].map((el) => computed(el, "color"));

  describe.each(["error", "warning"] as const)("%s", (status) => {
    it.each([
      ["a select", single("1")],
      ["an empty select", single("")],
      ["a multiple select", multiple(["1"])],
      ["an empty multiple select", multiple([])],
    ])("should show on the border of %s, not on its value", async (_, control) => {
      const plain = colors(await renderTrigger(control));
      const trigger = await renderTrigger(control, status);
      expect(colors(trigger)).toEqual(plain);
      const border = (): string => computed(trigger, "border-top-color");
      expect(border()).toBe(resolve(`var(--pluto-${status}-z)`));
      await userEvent.hover(trigger);
      expect(colors(trigger)).toEqual(plain);
      expect(border()).toBe(resolve(`var(--pluto-${status}-p1)`));
    });

    it("should dim a disabled select", async () => {
      const trigger = await renderTrigger(single("1", { disabled: true }), status);
      expect(computed(trigger, "color")).toBe(resolve("var(--pluto-text-disabled)"));
    });

    it("should color a shadow select, which has no border", async () => {
      const control = single("1", { variant: "shadow" });
      const plain = computed(await renderTrigger(control), "color");
      const marked = computed(await renderTrigger(control, status), "color");
      expect(marked).not.toBe(plain);
    });

    it("should keep the text color of a custom trigger that is a field", async () => {
      const trigger = await renderTrigger(
        <Dialog.Frame>
          <Dialog.Trigger field status={status}>
            Port 1
          </Dialog.Trigger>
        </Dialog.Frame>,
      );
      expect(computed(trigger, "color")).toBe(resolve("var(--pluto-text-color)"));
      expect(computed(trigger, "border-top-color")).toBe(
        resolve(`var(--pluto-${status}-z)`),
      );
    });

    it("should color a trigger that is only a button", async () => {
      const trigger = await renderTrigger(
        <Dialog.Frame>
          <Dialog.Trigger status={status}>Menu</Dialog.Trigger>
        </Dialog.Frame>,
      );
      expect(computed(trigger, "color")).not.toBe(resolve("var(--pluto-text-color)"));
    });
  });
});
