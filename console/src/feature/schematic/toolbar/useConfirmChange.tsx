// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Schematic } from "@synnaxlabs/pluto";
import { deep, strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Symbol } from "@/feature/schematic/symbol";
import { Modals } from "@/platform/modals";

/**
 * A node loses the settings of its item when the change gives it a different variant. A
 * symbol node can also lose bindings.
 */
type LosingNode =
  | {
      key: string;
      config: schematic.SymbolNodeConfig;
      lost: schematic.Orphans;
      settingsLost: boolean;
    }
  | { key: string; config: Schematic.Node.Config; lost: null };

interface ConfirmChangeParams {
  schematicKey: schematic.Key;
  /** The nodes that lose bindings or settings in the change. */
  nodes: LosingNode[];
  /** The spec of the new symbol. */
  spec: Schematic.Node.Bindable;
}

const NO_SPEC: Schematic.Node.Bindable = { states: [], commands: [] };

interface NodeProps {
  schematicKey: schematic.Key;
  nodeKey: string;
}

interface LossProps extends NodeProps {
  config: Schematic.Node.Config;
  lost: string[];
}

/** What a node loses in the change, after the name of the node. */
const Loss = ({ schematicKey, nodeKey, config, lost }: LossProps): ReactElement => {
  const name = Schematic.useElementName({ key: schematicKey, elKey: nodeKey });
  return (
    <Text.Text level="small" color={9}>
      {`${Schematic.nameOf({ name, config })} loses ${strings.naturalLanguageJoin(lost)}.`}
    </Text.Text>
  );
};

interface SymbolLossProps extends NodeProps {
  config: schematic.SymbolNodeConfig;
  lost: schematic.Orphans;
  settingsLost: boolean;
  spec: Schematic.Node.Bindable;
}

/** What a symbol node loses in the change, with the names that its old symbol gives. */
const SymbolLoss = ({
  config,
  lost,
  settingsLost,
  spec,
  ...rest
}: SymbolLossProps): ReactElement => {
  const ref = config.spec;
  const custom = Schematic.Symbol.useResolved(ref.type === "custom" ? ref.key : null);
  const before =
    ref.type === "builtin"
      ? Schematic.Node.BUILTINS.get(ref.name)
      : custom.symbol?.data;
  const name =
    ref.type === "builtin"
      ? Schematic.Node.builtinLabel(ref.name)
      : custom.symbol?.name;
  const names = [
    ...Symbol.losses(lost, before ?? NO_SPEC, spec),
    ...(settingsLost ? [`its ${name ?? "symbol"} settings`] : []),
  ];
  return <Loss config={config} lost={names} {...rest} />;
};

const ConfirmChange = ({
  close,
  schematicKey,
  nodes,
  spec,
}: Modals.ContentProps<ConfirmChangeParams, boolean>): ReactElement => (
  <Modals.ConfirmLayout
    title="Schematic.Symbol.Change"
    icon={<Icon.Schematic />}
    message="Change the symbol?"
    description="The change removes the bindings and settings that the new item lacks."
    confirm={{ label: "Change", variant: "warning" }}
    onConfirm={() => close(true)}
    onCancel={() => close(false)}
  >
    <Flex.Box y gap="tiny">
      {nodes.map((n) =>
        n.lost === null ? (
          <Loss
            key={n.key}
            schematicKey={schematicKey}
            nodeKey={n.key}
            config={n.config}
            lost={[`its ${Schematic.Node.resolveSpec(n.config.variant).name} settings`]}
          />
        ) : (
          <SymbolLoss
            key={n.key}
            schematicKey={schematicKey}
            nodeKey={n.key}
            config={n.config}
            lost={n.lost}
            settingsLost={n.settingsLost}
            spec={spec}
          />
        ),
      )}
    </Flex.Box>
  </Modals.ConfirmLayout>
);

const useConfirm = Modals.createPrompt<boolean, ConfirmChangeParams>(ConfirmChange);

// A binding that holds only its channels moves whole when the new config holds them.
const moves = (
  binding: schematic.StateBinding,
  { state, command }: Schematic.Node.Slots,
): boolean =>
  binding.source?.type === "channel" &&
  binding.source.key === state &&
  binding.source.command === command &&
  Object.entries(binding).every(([k, v]) => k === "key" || k === "source" || v == null);

const losing = <V extends Schematic.Node.Variant>(
  configs: Map<string, Schematic.Node.Config>,
  input: Schematic.Node.Input<V>,
  spec: Schematic.Node.Bindable,
): LosingNode[] =>
  [...configs].flatMap(([key, config]): LosingNode[] => {
    const settingsLost = config.variant !== input.variant;
    if (config.variant !== "symbol")
      return settingsLost ? [{ key, config, lost: null }] : [];
    const orphans = schematic.orphans(config, spec.states, spec.commands);
    const kept = Schematic.Node.slotChannelsOf(
      Schematic.Node.changeConfig(config, input, spec),
      spec,
    );
    const lost = {
      ...orphans,
      states: orphans.states.filter((k) => {
        const binding = config.states.find((b) => b.key === k);
        return binding == null || !moves(binding, kept);
      }),
    };
    const count = lost.states.length + lost.overrides.length + lost.commands.length;
    return settingsLost || count > 0 ? [{ key, config, lost, settingsLost }] : [];
  });

const sameLosses = (a: LosingNode[], b: LosingNode[]): boolean =>
  a.length === b.length &&
  a.every(
    (n, i) =>
      n.key === b[i].key &&
      Schematic.Node.symbolKey(n.config) === Schematic.Node.symbolKey(b[i].config) &&
      deep.equal(n.lost, b[i].lost),
  );

/**
 * @returns a callback that resolves true when a change to the item that input names may
 * go ahead. read returns the configs to change, and spec is the spec of a symbol. It
 * asks first when the change gives a node a different variant, or removes a binding
 * from a symbol node. A binding whose channels the new item keeps is not removed. It
 * asks again if what the nodes lose changes while it asks. With no spec, the new item
 * keeps only the channels of the state and command slots.
 */
export const useConfirmChange = () => {
  const schematicKey = Schematic.useKey();
  const confirm = useConfirm();
  return async <V extends Schematic.Node.Variant>(
    read: () => Map<string, Schematic.Node.Config>,
    input: Schematic.Node.Input<V>,
    spec: Schematic.Node.Bindable = NO_SPEC,
  ): Promise<boolean> => {
    let nodes = losing(read(), input, spec);
    while (nodes.length > 0) {
      if ((await confirm({ schematicKey, nodes, spec })) !== true) return false;
      const now = losing(read(), input, spec);
      if (sameLosses(nodes, now)) return true;
      nodes = now;
    }
    return true;
  };
};
