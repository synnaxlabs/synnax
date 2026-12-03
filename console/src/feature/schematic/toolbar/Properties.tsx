// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Text } from "@synnaxlabs/lyra/text";
import { Properties as PProperties, Schematic } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { arrangeableOf, removeShielded } from "@/feature/schematic/arrange";
import { ArrangeTab, hasArrange } from "@/feature/schematic/toolbar/ArrangeTab";
import { ControlTab, hasControl } from "@/feature/schematic/toolbar/ControlTab";
import { hasLabel, LabelTab } from "@/feature/schematic/toolbar/LabelTab";
import { hasStyle, StyleTab } from "@/feature/schematic/toolbar/StyleTab";
import { totalOf } from "@/feature/schematic/toolbar/tab";
import { hasTelemetry, TelemetryTab } from "@/feature/schematic/toolbar/TelemetryTab";
import { CSS } from "@/platform/css";
import { Enumeration } from "@/platform/enumeration";
import { Session } from "@/session";

const path = deep.path<{ variant: Schematic.ElementConfig["variant"] }>();

export const Properties = (): ReactElement => {
  const selected = Session.Schematic.useSelectSelected();
  const configByKey = Schematic.useConfigs({ keys: selected });
  if (selected.length === 0 || configByKey.size === 0)
    return (
      <Text.Text status="disabled" center>
        Select a schematic element to configure its properties
      </Text.Text>
    );
  if (selected.length > 1) return <MultiConfig configByKey={configByKey} />;
  const elKey = selected[0];
  const config = configByKey.get(elKey);
  const symbolKey =
    config != null && Schematic.Node.isConfig(config)
      ? Schematic.Node.symbolKey(config)
      : "";
  // A symbol's form holds that symbol's config, so a change remounts it.
  return <IndividualConfig key={`${elKey}:${symbolKey}`} elKey={elKey} />;
};
Properties.displayName = "PropertiesControls";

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
  const C = Schematic.ELEMENT_REGISTRY[variant];
  const formProps: Schematic.Node.FormProps = {
    schematicKey,
    tab,
    onTabChange: handleTabChange,
  };
  return (
    <Flex.Box className={CSS.BE("schematic", "properties")} y>
      <Form.Form<typeof Schematic.elementConfigZ> {...form}>
        <Enumeration.CreatePromptProvider>
          <C.Form key={elKey} {...formProps} />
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
  const locked = Schematic.useLocked();
  const schematicKey = Schematic.useKey();
  const sessionDispatch = Session.useDispatch();
  const tab = Session.Schematic.useSelectPropertiesTab({ key: schematicKey });
  const handleTabChange = (tab: PProperties.TabKey) =>
    sessionDispatch(Session.Schematic.setPropertiesTab({ key: schematicKey, tab }));
  const arrangeable = arrangeableOf(selected, configByKey, parentOf, locked);
  const configs = removeShielded(configByKey, parentOf, locked);
  const total = totalOf(configs);

  // Group boxes have no properties, so a locked group with its members has nothing to
  // edit until it unlocks.
  const groupsOnly = [...configs.values()].every(
    (cfg) => cfg.variant === Schematic.Node.GroupBox.VARIANT,
  );
  if (groupsOnly && arrangeable.movable.length < 2)
    return (
      <Text.Text status="disabled" center>
        Unlock the group to edit its members.
      </Text.Text>
    );

  const tabs: PProperties.TabKey[] = [];
  if (hasArrange(configs, arrangeable)) tabs.push("arrange");
  if (hasStyle(configs)) tabs.push("style");
  if (hasLabel(configs)) tabs.push("label");
  if (hasTelemetry(configs)) tabs.push("telemetry");
  if (hasControl(configs)) tabs.push("control");
  return (
    <Flex.Box className={CSS.BE("schematic", "properties")} y>
      <PProperties.Tabs tabs={tabs} tab={tab} onTabChange={handleTabChange}>
        <Tabs.Content itemKey="arrange">
          <ArrangeTab
            configs={configs}
            total={total}
            keys={selected}
            {...arrangeable}
          />
        </Tabs.Content>
        <Tabs.Content itemKey="style">
          <StyleTab configs={configs} total={total} />
        </Tabs.Content>
        <Tabs.Content itemKey="label">
          <LabelTab configs={configs} total={total} />
        </Tabs.Content>
        <Tabs.Content itemKey="telemetry">
          <TelemetryTab configs={configs} total={total} />
        </Tabs.Content>
        <Tabs.Content itemKey="control">
          <ControlTab configs={configs} total={total} />
        </Tabs.Content>
      </PProperties.Tabs>
    </Flex.Box>
  );
};
