// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Text } from "@synnaxlabs/lyra/text";
import { Properties as PProperties, Schematic } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";

import { arrangeableOf } from "@/feature/schematic/arrangeOperations";
import { ArrangeTab, hasArrange } from "@/feature/schematic/toolbar/ArrangeTab";
import { ControlTab, hasControl } from "@/feature/schematic/toolbar/ControlTab";
import { hasLabel, LabelTab } from "@/feature/schematic/toolbar/LabelTab";
import { PlacesSection } from "@/feature/schematic/toolbar/PlacesSection";
import { hasStyle, StyleTab } from "@/feature/schematic/toolbar/StyleTab";
import { totalOf } from "@/feature/schematic/toolbar/tab";
import { hasTelemetry, TelemetryTab } from "@/feature/schematic/toolbar/TelemetryTab";
import { CSS } from "@/platform/css";
import { Enumeration } from "@/platform/enumeration";
import { Session } from "@/session";

const path = deep.path<{ variant: Schematic.ElementConfig["variant"] }>();

const Ports = ({ children }: PropsWithChildren): ReactElement => {
  const occupied = Schematic.useOccupiedPorts(Schematic.useAllEdges());
  return (
    <Schematic.Node.Handle.OccupiedProvider value={occupied}>
      {children}
    </Schematic.Node.Handle.OccupiedProvider>
  );
};

export const Properties = (): ReactElement => {
  const selected = Session.Schematic.useSelectSelected();
  const configByKey = Schematic.useConfigs({ keys: selected });
  if (selected.length === 0 || configByKey.size === 0) return <SchematicConfig />;
  if (selected.length > 1)
    return (
      <Ports>
        <MultiConfig configByKey={configByKey} />
      </Ports>
    );
  const elKey = selected[0];
  const config = configByKey.get(elKey);
  const symbolKey =
    config != null && Schematic.Node.isConfig(config)
      ? Schematic.Node.symbolKey(config)
      : "";
  // A symbol's form holds that symbol's config, so a change remounts it.
  return (
    <Ports>
      <IndividualConfig key={`${elKey}:${symbolKey}`} elKey={elKey} />
    </Ports>
  );
};
Properties.displayName = "PropertiesControls";

/** The settings of the whole schematic, while nothing is selected. */
const SchematicConfig = (): ReactElement => {
  const ends = Schematic.useEnds();
  const dispatch = Schematic.useSingleDispatch();
  return (
    <Flex.Box className={CSS.BE("schematic", "properties")} y>
      <Form.Sections x>
        <Form.Section title="Schematic">
          <Input.Item label="Pipe ends" align="start" padHelpText={false}>
            <Schematic.Ends.Select
              value={ends ?? "plain"}
              onChange={(value) => dispatch([schematic.set({ path: ["ends"], value })])}
            />
          </Input.Item>
        </Form.Section>
      </Form.Sections>
      <Text.Text status="disabled" center>
        Select a schematic element to configure its properties
      </Text.Text>
    </Flex.Box>
  );
};

const Accessories = ({ nodeKey }: { nodeKey: string }): ReactElement => {
  const { add, hasJacket, hasCoil, coilHint, hasAgitator, canMount, locked } =
    Schematic.useAccessories(nodeKey);
  const reasonOf = (kind: string, attached: boolean): string | undefined => {
    if (attached) return "Already attached";
    if (locked) return "Tank locked";
    if (kind === "coil") return coilHint;
    if (kind === "agitator" && !canMount) return "No free mount on top";
    return undefined;
  };
  return (
    <Form.Section title="Accessories">
      {(
        [
          ["jacket", "Jacket", hasJacket],
          ["coil", "Coil", hasCoil],
          ["agitator", "Agitator", hasAgitator],
        ] as const
      ).map(([kind, label, attached]) => {
        const reason = reasonOf(kind, attached);
        return (
          <Button.Button
            key={kind}
            size="small"
            variant="text"
            disabled={reason != null}
            tooltip={reason ?? `Add ${kind}`}
            onClick={() => add(kind)}
          >
            {attached ? <Icon.Check /> : <Icon.Add />}
            {label}
          </Button.Button>
        );
      })}
    </Form.Section>
  );
};

interface IndividualConfigProps {
  elKey: string;
}

const IndividualConfig = ({ elKey }: IndividualConfigProps): ReactElement => {
  const schematicKey = Schematic.useKey();
  const sessionDispatch = Session.useDispatch();
  const tab = Session.Schematic.useSelectPropertiesTab({ key: schematicKey });
  const handleTabChange = (tab: PProperties.TabKey) =>
    sessionDispatch(Session.Schematic.setPropertiesTab({ key: schematicKey, tab }));
  const { form } = Schematic.useConfigForm({ elKey });
  const variant = Form.useFieldValue(path.variant, { ctx: form });
  const name = Schematic.useElementName({ elKey });
  const dispatch = Schematic.useSingleDispatch();
  const changeSymbol = Schematic.useChangeSymbol();
  const field = variant in Schematic.Edge.REGISTRY ? "edges" : "nodes";
  const handleNameChange = (name: string) =>
    dispatch(Schematic.renameElement(field, elKey, name));
  const handleBuiltinChange = (name: string) => {
    const input: Schematic.Node.Input<"symbol"> = {
      variant: "symbol",
      spec: { type: "builtin", name },
    };
    changeSymbol([{ key: elKey, input }]);
  };
  const configs = Schematic.useConfigs({ keys: [elKey] });
  const C = Schematic.ELEMENT_REGISTRY[variant];
  const formProps: Schematic.Node.FormProps = {
    schematicKey,
    nodeKey: elKey,
    accessories: variant === "tank" ? <Accessories nodeKey={elKey} /> : undefined,
    places: <PlacesSection configs={configs} total={1} />,
    tab,
    onTabChange: handleTabChange,
    onBuiltinChange: handleBuiltinChange,
  };
  return (
    <Flex.Box className={CSS.BE("schematic", "properties")} y>
      <Form.Form<typeof Schematic.elementConfigZ> {...form}>
        <Enumeration.CreatePromptProvider>
          <Schematic.Node.Label.NameProvider
            value={{ name, onNameChange: handleNameChange }}
          >
            <C.Form {...formProps} />
          </Schematic.Node.Label.NameProvider>
        </Enumeration.CreatePromptProvider>
      </Form.Form>
    </Flex.Box>
  );
};

interface MultiConfigProps {
  configByKey: Map<string, Schematic.ElementConfig>;
}

/**
 * The properties of several elements, in the tabs that the form of one symbol uses. A
 * tab shows when an element in the selection has one of its fields.
 */
const MultiConfig = ({ configByKey }: MultiConfigProps): ReactElement => {
  const selected = Session.Schematic.useSelectSelected();
  const parentOf = Schematic.useParentOf();
  const pinned = Schematic.usePinned();
  const schematicKey = Schematic.useKey();
  const sessionDispatch = Session.useDispatch();
  const tab = Session.Schematic.useSelectPropertiesTab({ key: schematicKey });
  const handleTabChange = (tab: PProperties.TabKey) =>
    sessionDispatch(Session.Schematic.setPropertiesTab({ key: schematicKey, tab }));
  const arrangeable = arrangeableOf(selected, configByKey, parentOf, pinned);
  const total = totalOf(configByKey);

  const tabs: PProperties.TabKey[] = [];
  if (hasArrange(configByKey, arrangeable)) tabs.push("arrange");
  if (hasStyle(configByKey, parentOf)) tabs.push("style");
  if (hasLabel(configByKey)) tabs.push("label");
  if (hasTelemetry(configByKey)) tabs.push("telemetry");
  if (hasControl(configByKey)) tabs.push("control");
  return (
    <Flex.Box className={CSS.BE("schematic", "properties")} y>
      <PProperties.Tabs tabs={tabs} tab={tab} onTabChange={handleTabChange}>
        <Tabs.Content itemKey="arrange">
          <ArrangeTab
            configs={configByKey}
            total={total}
            keys={selected}
            {...arrangeable}
          />
        </Tabs.Content>
        <Tabs.Content itemKey="style">
          <StyleTab configs={configByKey} total={total} />
        </Tabs.Content>
        <Tabs.Content itemKey="label">
          <LabelTab configs={configByKey} total={total} />
        </Tabs.Content>
        <Tabs.Content itemKey="telemetry">
          <TelemetryTab configs={configByKey} total={total} />
        </Tabs.Content>
        <Tabs.Content itemKey="control">
          <ControlTab configs={configByKey} total={total} />
        </Tabs.Content>
      </PProperties.Tabs>
    </Flex.Box>
  );
};
