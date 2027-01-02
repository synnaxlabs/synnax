// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/symbol/Form.css";

import {
  type channel,
  type enumeration,
  query,
  type schematic,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Text } from "@synnaxlabs/lyra/text";
import { deep, notation } from "@synnaxlabs/x";
import { type ReactElement, useSyncExternalStore } from "react";

import { Channel } from "@/channel";
import { CSS } from "@/css";
import { Enumeration } from "@/enumeration";
import { Notation } from "@/notation";
import { Flow } from "@/schematic/flow";
import { ownsEnds, scalable, scaleBounds } from "@/schematic/node/builtins";
import { Custom } from "@/schematic/node/common/custom";
import { Form as NodeForm } from "@/schematic/node/common/form";
import { Label } from "@/schematic/node/common/label";
import { Orientation } from "@/schematic/node/common/orientation";
import type { FormProps } from "@/schematic/node/spec";
import { Bind } from "@/schematic/node/symbol/bind";
import { DimensionFields } from "@/schematic/node/symbol/DimensionFields";
import {
  readoutShown,
  readoutState,
  showReadout,
} from "@/schematic/node/symbol/readoutState";
import { type Resolved, useResolved } from "@/schematic/node/symbol/resolve";
import { Valves } from "@/schematic/node/valves";
import { Accessories } from "@/schematic/node/vessels/accessories";
import { Synnax } from "@/synnax";
import { Unit } from "@/unit";
import { Command } from "@/vis/command";
import { Properties } from "@/vis/properties";
import { Staleness } from "@/vis/staleness";

type Binding = schematic.StateBinding;

const path = deep.path<schematic.SymbolNodeConfig>();

interface FormatFieldsProps extends NodeForm.BindingProps {
  state: schematic.symbol.NumberState;
}

const UnitsField = ({ state, binding, onChange }: FormatFieldsProps): ReactElement => {
  const range = binding.bounds ?? state.bounds;
  const handleChange = ({ units, bounds }: Unit.Settings): void =>
    onChange({
      units: units === "" ? undefined : units,
      // The symbol keeps the range of its drawing until a new unit converts it.
      ...(bounds !== range && { bounds }),
    });
  return (
    <Unit.Field
      channel={Bind.channels([binding])[0] ?? 0}
      settings={{ units: binding.units, bounds: range }}
      onChange={handleChange}
    />
  );
};

const FormatFields = ({
  state,
  binding,
  onChange,
}: FormatFieldsProps): ReactElement => (
  <>
    <Input.Item label="Notation" padHelpText={false}>
      <Notation.Select
        value={binding.notation ?? "standard"}
        onChange={(n: notation.Notation) => onChange({ notation: n })}
      />
    </Input.Item>
    <Input.Item label="Precision" padHelpText={false}>
      <Input.Numeric
        value={binding.precision ?? 2}
        onChange={(precision) => onChange({ precision })}
        integer
        bounds={notation.PRECISION_BOUNDS}
      />
    </Input.Item>
    <UnitsField state={state} binding={binding} onChange={onChange} />
  </>
);

interface RangeFieldProps extends NodeForm.BindingProps {
  state: schematic.symbol.NumberState;
}

const RangeField = ({ state, binding, onChange }: RangeFieldProps): ReactElement => (
  <Input.Item label="Range" padHelpText={false}>
    <NodeForm.RangeInput
      label="Range"
      value={binding.bounds ?? state.bounds}
      onChange={(bounds) => onChange({ bounds })}
    />
  </Input.Item>
);

interface DefaultEntryProps extends Omit<NodeForm.EntrySelectProps, "aria-label"> {}

const DefaultEntry = ({
  enumeration: key,
  value,
  onChange,
}: DefaultEntryProps): ReactElement => {
  const { data } = Enumeration.useResult({ key });
  const unmatched =
    value != null && data != null && !data.entries.some((e) => e.value === value);
  return (
    <Input.Item
      label="Default"
      padHelpText={false}
      status={unmatched ? "warning" : undefined}
      helpText={unmatched ? `No entry has the value ${value}` : undefined}
    >
      <NodeForm.EntrySelect
        enumeration={key}
        value={value}
        onChange={onChange}
        aria-label="Default"
      />
    </Input.Item>
  );
};

const EXACT: schematic.symbol.Matcher = { type: "exact" };

interface EnumerationFieldsProps extends NodeForm.BindingProps {
  state: schematic.symbol.EnumerationState;
  /** A command writes the state, so the state reads exact values. */
  commanded: boolean;
  /** builtin marks a symbol that ships with Pluto. */
  builtin: boolean;
}

const EnumerationFields = ({
  state,
  binding,
  onChange,
  commanded,
  builtin,
}: EnumerationFieldsProps): ReactElement => {
  const shown = binding.enumeration ?? state.enumeration;
  const value = binding.default ?? state.default;
  // A valve that shows no state shows no default, so a pick of any entry sets one.
  const stateless = Custom.isStateless(
    { ...state, enumeration: shown },
    { builtin, sourced: Bind.sourced(binding), defaulted: binding.default != null },
  );
  const match = binding.match ?? state.match;
  const setDefault = (next: number): void => onChange({ default: next });
  const client = Synnax.use();
  const { name } = Label.useNamed();
  // A within match reads each value as 0 or 1, so an enumeration with other values
  // would show the name of entry 0 for them. A pick of one stores an exact match, as
  // does a pick whose entries are not cached. A pick of the drawing's own enumeration,
  // or of one with only 0 and 1, drops that match again.
  const wide = (next?: enumeration.Key): boolean => {
    if (next == null || next === state.enumeration) return false;
    const picked = client?.enumerations.watch({ key: next }).getCached();
    return (
      !query.isLive(picked) || picked.entries.some(({ value: v }) => v !== 0 && v !== 1)
    );
  };
  const pick = (next?: enumeration.Key): void => {
    if (wide(next))
      onChange(
        match.type === "within"
          ? { enumeration: next, match: EXACT }
          : { enumeration: next },
      );
    else if (state.match.type === "within" && binding.match?.type === "exact")
      onChange({ enumeration: next, match: undefined });
    else onChange({ enumeration: next });
  };
  // A new enumeration starts as a copy of the one that the state shows.
  const draft = (): Enumeration.CreatePromptParams => {
    const cached =
      shown == null
        ? undefined
        : client?.enumerations.watch({ key: shown }).getCached();
    return {
      name: name.trim() || state.name,
      entries: query.isLive(cached) ? cached.entries : Enumeration.createEntries(),
    };
  };
  return (
    <>
      <Input.Item label="Enumeration" padHelpText={false}>
        <Enumeration.Picker
          value={binding.enumeration}
          inherited={state.enumeration}
          onChange={pick}
          draft={draft}
        />
      </Input.Item>
      {shown == null ? (
        <Input.Item label="Default" padHelpText={false}>
          <Input.Numeric value={value} onChange={setDefault} />
        </Input.Item>
      ) : (
        <DefaultEntry
          enumeration={shown}
          value={stateless ? undefined : value}
          onChange={setDefault}
        />
      )}
      {!commanded && match.type === "within" && (
        <Input.Item label="Threshold" padHelpText={false}>
          <NodeForm.RangeInput
            label="Threshold"
            value={match.bounds}
            onChange={(bounds) => onChange({ match: { type: "within", bounds } })}
          />
        </Input.Item>
      )}
    </>
  );
};

const overridden = (b: Binding): boolean =>
  b.enumeration != null || b.match != null || b.bounds != null || b.default != null;

const RESET: Partial<Binding> = {
  enumeration: undefined,
  match: undefined,
  bounds: undefined,
  default: undefined,
};

interface StateSectionsProps {
  state: schematic.symbol.State;
  commanded: boolean;
  /** builtin marks a symbol that ships with Pluto. */
  builtin: boolean;
  /** Whether the symbol has other states, so one section holds this whole state. */
  named: boolean;
  motion: boolean;
}

/**
 * The sections of a state. The one state of a symbol splits by topic, under the names
 * of the topics. Each state of a symbol with more takes one section, under its name.
 */
const StateSections = ({
  state,
  commanded,
  builtin,
  named,
  motion,
}: StateSectionsProps): ReactElement => {
  const [binding, handleChange] = NodeForm.useBinding(state.key);
  const reset = overridden(binding) && (
    <Button.Button
      variant="text"
      size="small"
      onClick={() => handleChange(RESET)}
      tooltip="Use the settings of the symbol"
    >
      <Icon.Reset />
      Reset
    </Button.Button>
  );
  const shown =
    state.type === "enumeration"
      ? (binding.enumeration ?? state.enumeration)
      : undefined;
  const source = (
    <NodeForm.SourceField
      binding={binding}
      onChange={handleChange}
      enumeration={shown}
    />
  );
  if (state.type === "number") {
    const format = (
      <FormatFields state={state} binding={binding} onChange={handleChange} />
    );
    if (named)
      return (
        <Base.Section title={state.name} actions={reset}>
          <Base.Column>
            {source}
            <RangeField state={state} binding={binding} onChange={handleChange} />
          </Base.Column>
          <Base.Column>{format}</Base.Column>
        </Base.Section>
      );
    return (
      <>
        <Base.Section title="Source">{source}</Base.Section>
        <Base.Section title="Range" actions={reset}>
          <NodeForm.RangeInput
            label="Range"
            value={binding.bounds ?? state.bounds}
            onChange={(bounds) => handleChange({ bounds })}
          />
        </Base.Section>
        <Base.Section title="Format">{format}</Base.Section>
      </>
    );
  }
  const fields = (
    <EnumerationFields
      state={state}
      binding={binding}
      onChange={handleChange}
      commanded={commanded}
      builtin={builtin}
    />
  );
  if (motion)
    return (
      <>
        <NodeForm.MotionSources state={state} />
        <Base.Section title="State settings" actions={reset}>
          {fields}
        </Base.Section>
      </>
    );
  if (named)
    return (
      <Base.Section title={state.name} actions={reset}>
        <Base.Column>{source}</Base.Column>
        <Base.Column>{fields}</Base.Column>
      </Base.Section>
    );
  return (
    <>
      <Base.Section title="Source">{source}</Base.Section>
      <Base.Section title="States" actions={reset}>
        {fields}
      </Base.Section>
    </>
  );
};

interface CommandFieldProps {
  label: string;
}

interface StateCommandFieldProps extends CommandFieldProps {
  state: schematic.symbol.State;
}

// A command of a state writes to the source of the state.
const StateCommandField = ({ state, label }: StateCommandFieldProps): ReactElement => {
  const [{ source }, onChange] = NodeForm.useBinding(state.key);
  return (
    <Input.Item label={label} padHelpText={false}>
      {source?.type === "local" ? (
        <Text.Text level="small" color={9} className={CSS.BE("symbol-form", "local")}>
          Commands set the local value
        </Text.Text>
      ) : (
        <Channel.SelectSingle
          allowNone
          value={source?.command}
          onChange={(command: channel.Key | null) =>
            onChange({
              source: {
                type: "channel",
                key: source?.key,
                command: command ?? undefined,
              },
            })
          }
        />
      )}
    </Input.Item>
  );
};

interface StatelessCommandFieldProps extends CommandFieldProps {
  command: schematic.symbol.Command;
}

const StatelessCommandField = ({
  command,
  label,
}: StatelessCommandFieldProps): ReactElement => {
  const { value, onChange } = Base.useField(path.commands);
  const binding = value.find((b) => b.key === command.key);
  const { data: recorded } = Channel.useResultUnit(
    binding == null ? null : { key: binding.channel },
  );
  const handleChange = (key: channel.Key | null): void =>
    onChange(
      key == null
        ? value.filter((b) => b.key !== command.key)
        : NodeForm.upsert(value, { key: command.key, channel: key }),
    );
  return (
    <>
      <Input.Item label={label} padHelpText={false}>
        <Channel.SelectSingle
          allowNone
          value={binding?.channel}
          onChange={handleChange}
        />
      </Input.Item>
      {binding != null && (binding.units ?? recorded) && (
        <Unit.Field
          channel={binding.channel}
          settings={{ units: binding.units }}
          onChange={({ units }) =>
            onChange(NodeForm.upsert(value, { ...binding, units: units || undefined }))
          }
        />
      )}
    </>
  );
};

const useSymbol = (): Resolved => useResolved(Base.useFieldValue(path.spec));

// A symbol that has not resolved keeps every field, since the node stores them.
const hasStates = (spec?: schematic.symbol.Spec): boolean =>
  spec == null || spec.states.length > 0;

const clickable = (spec?: schematic.symbol.Spec): boolean =>
  spec == null || spec.interactions.length > 0;

const commanded = (spec?: schematic.symbol.Spec): boolean =>
  spec == null || spec.commands.length > 0;

const writes = (spec: schematic.symbol.Spec, state: schematic.symbol.State): boolean =>
  spec.commands.some((c) => c.state === state.key);

// WarningSection tells why a tab shows no states or commands.
const WarningSection = ({
  missing,
  failed,
}: Pick<Resolved, "missing" | "failed">): ReactElement | null =>
  !missing && !failed ? null : (
    <Base.Section title="Symbol">
      <Text.Text level="p" status="warning">
        <Icon.Warning />
        {missing
          ? "The symbol of this node was not found."
          : "The symbol of this node failed to load."}
      </Text.Text>
    </Base.Section>
  );

interface ReadoutSectionProps {
  /** The state that the readout shows, as the drawing has it. */
  state: schematic.symbol.State;
}

const ReadoutSection = ({ state }: ReadoutSectionProps): ReactElement => {
  const [binding, handleChange] = NodeForm.useBinding(state.key);
  const { value, onChange } = Base.useField(path.readout);
  return (
    <Base.Section title="Readout">
      <Input.Item label="Show readout" padHelpText={false}>
        <Input.Switch
          value={readoutShown(state, value)}
          onChange={(shown) => onChange(showReadout(state, value, shown))}
        />
      </Input.Item>
      {state.type === "number" && (
        <FormatFields state={state} binding={binding} onChange={handleChange} />
      )}
    </Base.Section>
  );
};

const TelemetryForm = (): ReactElement => {
  const { spec, builtin, missing, failed } = useSymbol();
  const bindings = Base.useFieldValue(path.states);
  const motion = builtin && spec?.states.some((s) => s.key === Flow.RATE.key) === true;
  const readout = readoutState(spec, builtin, bindings);
  return (
    <Base.Sections x>
      <WarningSection missing={missing} failed={failed} />
      {spec?.states
        .filter((s) => !motion || s.key !== Flow.RATE.key)
        .map((state) => (
          <StateSections
            key={state.key}
            state={state}
            commanded={writes(spec, state)}
            builtin={builtin}
            named={spec.states.length > 1}
            motion={motion && state.key === Flow.ACTIVE.key}
          />
        ))}
      {readout != null && <ReadoutSection state={readout} />}
      <Base.Section title="Staleness">
        <Staleness.TimeoutField />
      </Base.Section>
    </Base.Sections>
  );
};

const ControlForm = (): ReactElement => {
  const { spec, missing, failed } = useSymbol();
  const states = spec?.states.filter((state) => writes(spec, state)) ?? [];
  const commands = spec?.commands.filter((c) => c.state == null) ?? [];
  // One target needs no name, since the section names it.
  const single = states.length + commands.length === 1;
  return (
    <Base.Sections x>
      <WarningSection missing={missing} failed={failed} />
      {commanded(spec) && (
        <Base.Section title={single ? "Command" : "Commands"}>
          {states.map((state) => (
            <StateCommandField
              key={state.key}
              state={state}
              label={single ? "Channel" : state.name}
            />
          ))}
          {commands.map((command) => (
            <StatelessCommandField
              key={command.key}
              command={command}
              label={single ? "Channel" : command.name}
            />
          ))}
          <NodeForm.ControlIconField />
        </Base.Section>
      )}
      {clickable(spec) && (
        <Base.Section title="Clicks">
          <NodeForm.NegatedSwitchField
            path={path.disabled}
            label="Clickable"
            padHelpText={false}
          />
          <Command.DelayField />
        </Base.Section>
      )}
    </Base.Sections>
  );
};

const StyleForm = ({
  nodeKey = "",
  onBuiltinChange,
}: Pick<FormProps, "nodeKey" | "onBuiltinChange">): ReactElement => {
  const ctx = Base.useContext<typeof schematic.symbolNodeConfigZ>();
  const config = useSyncExternalStore(ctx.bind, ctx.value, ctx.value);
  const ref = config.spec;
  const fitted = Accessories.useFitted().has(nodeKey);
  const fixed = ownsEnds(ref);
  const pair = ref.type === "builtin" ? Valves.pairOf(ref.name) : undefined;
  return (
    <Base.Sections x>
      {ref.type === "builtin" && pair != null && (
        <Base.Section title="Valve">
          <Valves.Fields
            pairs={[pair]}
            onChange={(change) => onBuiltinChange?.(Valves.pick(ref.name, change))}
          />
        </Base.Section>
      )}
      <DimensionFields
        configs={new Map([[nodeKey, config]])}
        onChange={([{ base, next }]) => {
          if (base.variant === "symbol" && next.variant === "symbol")
            Base.setChanged(ctx, path, base, next);
        }}
      />
      <Base.Section title="Appearance">
        <NodeForm.ColorField path={path.color} label="Color" />
        {scalable(config, fitted) && (
          <NodeForm.ScaleField path={path.scale} bounds={scaleBounds([config])} />
        )}
        <NodeForm.NegatedSwitchField
          path={path.motionDisabled}
          label="Motion"
          padHelpText={false}
        />
        <Orientation.Field path={path.orientation} />
        {!fixed && <NodeForm.EndsField />}
      </Base.Section>
    </Base.Sections>
  );
};

/**
 * Edits a symbol node: the source and the display of each state of its symbol, the
 * channel of each command, its clicks, and its style. The Telemetry tab shows only for
 * a symbol with a state, and the Control tab only for one with a click or a command.
 */
export const Form = ({
  tab,
  onTabChange,
  nodeKey,
  onBuiltinChange,
  places,
}: FormProps): ReactElement => {
  const { spec } = useSymbol();
  const telemetry = hasStates(spec);
  const control = clickable(spec) || commanded(spec);
  const tabs: Properties.TabKey[] = [];
  if (telemetry) tabs.push("telemetry");
  if (control) tabs.push("control");
  tabs.push("style", "label");
  return (
    <Properties.Tabs tabs={tabs} tab={tab} onTabChange={onTabChange}>
      {telemetry && (
        <Tabs.Content itemKey="telemetry">
          <TelemetryForm />
        </Tabs.Content>
      )}
      {control && (
        <Tabs.Content itemKey="control">
          <ControlForm />
        </Tabs.Content>
      )}
      <Tabs.Content itemKey="style">
        <StyleForm nodeKey={nodeKey} onBuiltinChange={onBuiltinChange} />
      </Tabs.Content>
      <Tabs.Content itemKey="label">
        <NodeForm.LabelSections places={places} />
      </Tabs.Content>
    </Properties.Tabs>
  );
};
