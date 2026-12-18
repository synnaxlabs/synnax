// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/common/form/Binding.css";

import { type channel, type enumeration, schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { type closedBounds, deep } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Channel } from "@/channel";
import { CSS } from "@/css";
import { Enumeration } from "@/enumeration";
import { Flow } from "@/schematic/flow";

type Binding = schematic.StateBinding;

const path = deep.path<{ states: Binding[] }>();

export const upsert = <T extends { key: string }>(entries: T[], next: T): T[] =>
  entries.some((e) => e.key === next.key)
    ? entries.map((e) => (e.key === next.key ? next : e))
    : [...entries, next];

type BindingChange = (patch: Partial<Binding>) => void;

// A state with no binding shows the defaults, and its first edit adds the binding.
export const useBinding = (key: string): [Binding, BindingChange] => {
  const { get, set } = Form.useContext();
  const find = (states: Binding[]): Binding =>
    states.find((b) => b.key === key) ?? schematic.stateBindingZ.parse({ key });
  const binding = find(Form.useFieldValue(path.states));
  // A change reads the states as it applies, so one that lands after a create keeps
  // the edits made meanwhile.
  const handleChange: BindingChange = (patch) => {
    const states = get<Binding[]>(path.states).value;
    set(path.states, upsert(states, { ...find(states), ...patch }));
  };
  return [binding, handleChange];
};

export interface BindingProps {
  binding: Binding;
  onChange: BindingChange;
}

const SOURCE_CLASS = CSS.BE("binding", "source");

// No source draws as a channel source with no channel does, so the field shows both as
// Channel. The section names the field, and the channel and the value share one slot,
// so a switch moves nothing.
interface SourceFieldProps extends BindingProps {
  /** The enumeration of the state, whose entries a local value picks from. */
  enumeration?: enumeration.Key;
  localDefault?: number;
  placeholder?: string;
}

export const SourceField = ({
  binding: { source },
  onChange,
  enumeration: key,
  localDefault = 0,
  placeholder,
}: SourceFieldProps): ReactElement => {
  const type = source?.type ?? "channel";
  // A switch back restores the earlier source of that type, its command included.
  const [earlier, setEarlier] = useState<
    Partial<Record<schematic.SourceType, schematic.Source>>
  >({});
  const handleTypeChange = (next: schematic.SourceType): void => {
    if (next === type) return;
    if (source != null) setEarlier((prev) => ({ ...prev, [type]: source }));
    onChange({
      source:
        earlier[next] ??
        (next === "local"
          ? { type: "local", value: localDefault }
          : { type: "channel" }),
    });
  };
  return (
    <Flex.Box y gap={2} align="start" className={SOURCE_CLASS}>
      <Select.Buttons value={type} onChange={handleTypeChange} aria-label="Source">
        <Select.Item itemKey="channel" tooltip="Reads a channel">
          Channel
        </Select.Item>
        <Select.Item itemKey="local" tooltip="Holds a value in the schematic">
          Local
        </Select.Item>
      </Select.Buttons>
      {source?.type === "local" && key != null && (
        <EntrySelect
          enumeration={key}
          value={source.value}
          onChange={(value) => onChange({ source: { ...source, value } })}
          aria-label="Value"
        />
      )}
      {source?.type === "local" && key == null && (
        <Input.Numeric
          aria-label="Value"
          value={source.value}
          onChange={(value) => onChange({ source: { ...source, value } })}
        />
      )}
      {source?.type !== "local" && (
        <Channel.SelectSingle
          allowNone
          triggerProps={
            placeholder == null ? undefined : { placeholder, collapsible: true }
          }
          value={source?.key}
          onChange={(k: channel.Key | null) =>
            onChange({
              source: {
                type: "channel",
                key: k ?? undefined,
                command: source?.command,
              },
            })
          }
        />
      )}
    </Flex.Box>
  );
};

export interface EntrySelectProps {
  enumeration: enumeration.Key;
  /** value is the value of the picked entry, or none. */
  value?: number;
  onChange: (next: number) => void;
  "aria-label"?: string;
}

// EntrySelect picks the value of an entry by its name.
const ENTRY_CLASS = CSS.BE("binding", "entry");

export const EntrySelect = ({
  enumeration: key,
  value,
  onChange,
  "aria-label": ariaLabel,
}: EntrySelectProps): ReactElement => {
  const { data } = Enumeration.useResult({ key });
  return (
    <Select.Simple<number>
      value={value}
      onChange={onChange}
      resourceName="entry"
      allowNone={false}
      className={ENTRY_CLASS}
      triggerProps={{ "aria-label": ariaLabel }}
    >
      {data?.entries.map((e) => (
        <Select.Item<number> key={e.value} itemKey={e.value} textValue={e.name}>
          <Enumeration.Colors entries={[e]} />
          {e.name}
        </Select.Item>
      ))}
    </Select.Simple>
  );
};

interface NominalFieldProps {
  value?: number;
  onChange: (bounds: closedBounds.ClosedBounds) => void;
}

/** Only the upper bound sets the nominal rate. The unused lower bound must still be
 * smaller when the nominal rate is zero. */
export const NominalField = ({ value, onChange }: NominalFieldProps): ReactElement => (
  <Input.Item label="Nominal" padHelpText={false}>
    <Input.Numeric
      className={CSS.BE("binding", "nominal")}
      value={value}
      placeholder="Mixed"
      onChange={(upper) => onChange({ lower: upper === 0 ? -1 : 0, upper })}
      bounds={{ lower: 0, upper: Infinity }}
      tooltip="Rate at full speed. Zero stops motion."
    />
  </Input.Item>
);

interface MotionSourcesProps {
  state: schematic.symbol.EnumerationState;
  requiresState: boolean;
}

/** Keep the two sources together ahead of settings for either one. */
export const MotionSources = ({
  state,
  requiresState,
}: MotionSourcesProps): ReactElement => {
  const [active, setActive] = useBinding(state.key);
  const [rate, setRate] = useBinding(Flow.RATE.key);
  const cls = CSS.BE("binding", "motion");
  return (
    <>
      <Form.Section title={state.name} className={cls}>
        <SourceField
          binding={active}
          onChange={setActive}
          enumeration={active.enumeration ?? state.enumeration}
          localDefault={state.default}
          placeholder={requiresState ? "Select state to animate" : "Optional with rate"}
        />
      </Form.Section>
      <Form.Section
        title={Flow.RATE.name}
        className={cls}
        actions={
          rate.bounds != null && (
            <Button.Button
              variant="text"
              size="small"
              onClick={() => setRate({ bounds: undefined })}
              tooltip="Use the default nominal rate"
            >
              <Icon.Reset /> Reset
            </Button.Button>
          )
        }
      >
        <RateFields
          state={Flow.RATE}
          binding={rate}
          onChange={setRate}
          placeholder={requiresState ? "Optional" : "Optional with state"}
        />
      </Form.Section>
    </>
  );
};

interface RateFieldsProps extends BindingProps {
  placeholder?: string;
  state: schematic.symbol.NumberState;
}

export const RateFields = ({
  state,
  binding,
  onChange,
  placeholder,
}: RateFieldsProps): ReactElement => (
  <>
    <SourceField binding={binding} onChange={onChange} placeholder={placeholder} />
    <NominalField
      value={binding.bounds?.upper ?? state.bounds.upper}
      onChange={(bounds) => onChange({ bounds })}
    />
  </>
);
