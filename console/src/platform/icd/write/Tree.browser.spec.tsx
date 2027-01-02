// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd, mqtt } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { deep, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { type FC, useState } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { ICD } from "@/platform/icd";
import { moveToFolder } from "@/platform/icd/testutil";
import { Task } from "@/platform/task";
import { renderTaskFormTab } from "@/platform/task/testutil";

// The Core keeps the config of a known task type only, so the targets are MQTT topics.
const schemas = {
  type: z.literal("mqtt_write"),
  config: mqtt.writeConfigZ,
  statusData: z.object({ running: z.boolean() }).nullish(),
};

const path = deep.path<Task.Values<typeof schemas>>();

const messageOf = (target: mqtt.WriteTarget): ICD.Write.TargetMessage | null =>
  target.type === "plain"
    ? {
        icd: target.icd,
        message: target.message.message,
        path: deep.variant(path.config.targets[target.key], "type", "plain").message,
      }
    : null;

// The targets group by topic, as Kafka records do.
const groups: ICD.Write.Groups<mqtt.WriteTarget> = {
  of: (target) => (target.type === "plain" ? target.topic : ""),
  Item: ({ name, ...props }) => (
    <Task.Views.TreeGroupItem {...props} label={`Topic ${name}`} />
  ),
};

const TargetItem = (props: Tree.ItemRenderProps<string>) => (
  <Task.Views.TreeGroupItem {...props} label={`Target ${props.itemKey}`} />
);

const duplicate = (target: mqtt.WriteTarget): mqtt.WriteTarget => ({
  ...target,
  key: `${target.key}_copy`,
});

const Targets: FC = () => {
  const targets = PForm.useFieldValue(path.config.targets);
  const [selected, setSelected] = useState<string[]>([]);
  const [expanded, setExpanded] = useState(() => ICD.Write.expandedOf(targets, groups));
  const { tree, handleSelect, contextMenu, renderItem } =
    ICD.Write.useTree<mqtt.WriteTarget>({
      path: path.config.targets,
      messageOf,
      nameOf: (t) => (t.type === "plain" ? t.topic : t.tag),
      groups,
      TargetItem,
      targetPane: (target) => ({
        path: path.config.targets[target.key],
        title: null,
        details: null,
      }),
      duplicate,
      selected,
      onSelect: setSelected,
      expanded,
      onExpand: setExpanded,
    });
  const editing = targets.find(({ key }) => key === selected[0]);
  return (
    <>
      <Task.Views.TreeList
        {...tree}
        onSelect={handleSelect}
        menu={contextMenu}
        emptyMessage="No targets"
        addLabel="Add target"
        onAdd={() => {}}
      >
        {renderItem}
      </Task.Views.TreeList>
      {editing?.type === "plain" && (
        <PForm.TextField
          path={deep.variant(path.config.targets[editing.key], "type", "plain").topic}
          label="Topic"
          inputProps={TOPIC_INPUT_PROPS}
        />
      )}
    </>
  );
};

const TOPIC_INPUT_PROPS = { placeholder: "Topic of the selected target" } as const;

const Form: FC = () => {
  // The task form renders before it loads the config of the task.
  const targets = PForm.useFieldValue(path.config.targets, { optional: true });
  const [target] = targets ?? [];
  if (target?.type !== "plain") return null;
  return (
    <ICD.WithFormats icdKeys={[target.icd]}>
      <Targets />
    </ICD.WithFormats>
  );
};

const Renderer = Task.wrapForm<typeof schemas>({
  Form,
  schemas,
  deployConfigZ: schemas.config,
  type: "mqtt_write",
  onConfigure: async (_client, config) => [config, 0],
});

describe("ICD.Write.useTree", () => {
  const client = createTestClient();

  const createSetpoint = () =>
    icd.jsonFieldZ.parse({ name: "setpoint", pointer: "/setpoint", type: "float" });

  // Creates a draft with a target for each topic. Each sends one message of fields, on
  // channels unless bindingsOf says otherwise, with disabledBindings switched off. The
  // targets at the indexes in empty send a message with no fields.
  const renderTargets = async (
    topics: string[],
    fields: icd.JSONField[] = [createSetpoint()],
    bindingsOf: (i: number, message: icd.Message) => icd.WriteBinding[] = (_, m) =>
      ICD.Write.create(m).bindings,
    disabledBindings: icd.WriteBinding[] = [],
    empty: number[] = [],
  ) => {
    const message: icd.Message = {
      key: uuid.create(),
      name: "Command",
      payload: { format: "json" as const, fields },
      replies: [],
    };
    const bare: icd.Message = {
      ...message,
      key: uuid.create(),
      name: "Bare",
      payload: { format: "json", fields: [] },
    };
    const ic = await client.icds.create({
      name: uniqueName("icd"),
      messages: empty.length === 0 ? [message] : [message, bare],
    });
    const targets = topics.map((topic, i) =>
      mqtt.plainWriteTargetZ.parse({
        type: "plain",
        key: `t${i}`,
        topic,
        icd: ic.key,
        message: empty.includes(i)
          ? { message: bare.key, bindings: [] }
          : {
              message: message.key,
              bindings: bindingsOf(i, message),
              disabledBindings,
            },
      }),
    );
    const draft = await client.tasks.create(
      {
        name: uniqueName("tsk"),
        type: "mqtt_write",
        config: mqtt.writeConfigZ.parse({ targets }),
      },
      schemas,
    );
    await renderTaskFormTab(Renderer, { client, taskKey: draft.key });
    const retrieveTargets = async () =>
      (await client.tasks.retrieve({ key: draft.key, schemas })).config.targets;
    const retrieveFields = async () => {
      const [{ payload }] = (await client.icds.retrieve({ key: ic.key })).messages;
      if (payload.format !== "json") throw new Error("The message is not JSON");
      return payload.fields;
    };
    return { retrieveTargets, retrieveFields };
  };

  const createRamp = () =>
    icd.jsonFieldZ.parse({ name: "ramp", pointer: "/ramp", type: "float" });

  /** @returns the bindings of a target, each as its field name and its source. */
  const bindingsOf = (target: mqtt.WriteTarget, fields: icd.JSONField[]) => {
    if (target.type !== "plain") throw new Error("The target sends no message");
    const names = new Map(fields.map(({ key, name }) => [key, name]));
    return target.message.bindings.map((b) => [
      names.get(b.field),
      b.type === "channel" ? b.channel : b.value.value,
    ]);
  };

  const levelOf = (name: string): string | null =>
    screen.getByRole("treeitem", { name: new RegExp(`^${name}`) }).ariaLevel;

  it("should put the targets of one group under it, each with its fields", async () => {
    await renderTargets(["a", "a", "b"]);
    await screen.findByRole("treeitem", { name: /^Topic a/ });
    expect(levelOf("Topic a")).toBe("1");
    expect(levelOf("Topic b")).toBe("1");
    expect(levelOf("Target t0")).toBe("2");
    expect(levelOf("Target t2")).toBe("2");
    const fields = screen.getAllByRole("treeitem", { name: /^setpoint/ });
    expect(fields.map(({ ariaLevel }) => ariaLevel)).toEqual(["3", "3", "3"]);
  });

  it("should name a target whose message has no fields under the tree", async () => {
    await renderTargets(["a"], []);
    await screen.findByText("a: Message has no fields");
  });

  it("should name the first bad target in the order of the groups", async () => {
    // The tree shows the third target under topic a, above topic b.
    await renderTargets(["a", "b", "a"], undefined, undefined, undefined, [1, 2]);
    await screen.findByText("a: Message has no fields");
    screen.getByText("(1 more error)");
  });

  it("should name the source of a field that is on no channel", async () => {
    // The Core refuses a message with no field on a channel, so setpoint keeps one.
    const setpoint = createSetpoint();
    const mode = icd.jsonFieldZ.parse({
      name: "mode",
      pointer: "/mode",
      type: "float",
      default: 0,
    });
    const value: icd.WriteBinding = {
      type: "value",
      field: mode.key,
      value: { type: "float", value: 5 },
    };
    await renderTargets(["a", "b"], [setpoint, mode], (i, message) => [
      ...ICD.Write.create(message).bindings,
      ...(i === 0 ? [value] : []),
    ]);
    const [valued, defaulted] = await screen.findAllByRole("treeitem", {
      name: /^mode/,
    });
    expect(within(valued).getByText("Value")).toBeTruthy();
    expect(within(defaulted).getByText("Default")).toBeTruthy();
    const [bound] = screen.getAllByRole("treeitem", { name: /^setpoint/ });
    expect(within(bound).queryByText(/^(Value|Default)$/)).toBeNull();
  });

  it("should disable each target of a group from the menu of the group", async () => {
    const { retrieveTargets } = await renderTargets(["a", "a", "b"]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /^Topic a/ }));
    fireEvent.click(await screen.findByText("Disable"));
    await waitFor(async () =>
      expect(
        (await retrieveTargets()).map(({ key, disabled }) => [key, disabled]),
      ).toEqual([
        ["t0", true],
        ["t1", true],
        ["t2", false],
      ]),
    );
  });

  it("should enable the disabled targets of a group from the menu of the group", async () => {
    const { retrieveTargets } = await renderTargets(["a", "a", "b"]);
    const group = await screen.findByRole("treeitem", { name: /^Topic a/ });
    fireEvent.contextMenu(group);
    fireEvent.click(await screen.findByText("Disable"));
    // The targets start enabled, so the Core must store the disable first.
    await waitFor(async () =>
      expect((await retrieveTargets()).map(({ disabled }) => disabled)).toEqual([
        true,
        true,
        false,
      ]),
    );
    fireEvent.contextMenu(group);
    const enable = await screen.findByText("Enable");
    expect(screen.queryByText("Disable")).toBeNull();
    fireEvent.click(enable);
    await waitFor(async () =>
      expect((await retrieveTargets()).map(({ disabled }) => disabled)).toEqual([
        false,
        false,
        false,
      ]),
    );
  });

  it("should remove a target from its menu", async () => {
    const { retrieveTargets } = await renderTargets(["a", "b"]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /^Target t0/ }));
    fireEvent.click(await screen.findByText("Remove"));
    await waitFor(async () =>
      expect((await retrieveTargets()).map(({ key }) => key)).toEqual(["t1"]),
    );
  });

  it("should delete a field from the ICD and from each target that sends it", async () => {
    const { retrieveTargets, retrieveFields } = await renderTargets(
      ["a", "b"],
      [createSetpoint(), createRamp()],
    );
    const [ramp] = await screen.findAllByRole("treeitem", { name: /^ramp/ });
    fireEvent.contextMenu(ramp);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete from ICD" }));
    fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
    await waitFor(async () => {
      const fields = await retrieveFields();
      expect(fields.map(({ name }) => name)).toEqual(["setpoint"]);
      const targets = await retrieveTargets();
      expect(targets.map((t) => bindingsOf(t, fields))).toEqual([
        [["setpoint", 0]],
        [["setpoint", 0]],
      ]);
    });
    expect(screen.queryByRole("treeitem", { name: /^ramp/ })).toBeNull();
  });

  it("should ask before it deletes a field from the ICD, and keep it on cancel", async () => {
    const { retrieveFields } = await renderTargets(
      ["a"],
      [createSetpoint(), createRamp()],
    );
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /^ramp/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete from ICD" }));
    expect(screen.queryByRole("menuitem", { name: "Remove" })).toBeNull();
    await screen.findByText("Delete ramp from Command?");
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() =>
      expect(screen.queryByText("Delete ramp from Command?")).toBeNull(),
    );
    expect((await retrieveFields()).map(({ name }) => name)).toEqual([
      "setpoint",
      "ramp",
    ]);
  });

  it("should copy a field after it, bound as the field is but on a new channel", async () => {
    const ch = await client.channels.create({
      name: uniqueName("cmd"),
      dataType: "float64",
      virtual: true,
    });
    const setpoint = createSetpoint();
    const ramp = createRamp();
    const { retrieveTargets, retrieveFields } = await renderTargets(
      ["a"],
      [setpoint, ramp],
      () => [
        { type: "channel", field: setpoint.key, channel: ch.key, name: "" },
        { type: "value", field: ramp.key, value: { type: "float", value: 5 } },
      ],
    );
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /^setpoint/ }));
    fireEvent.click(await screen.findByText("Duplicate"));
    const copy = await screen.findByRole("treeitem", { name: /^setpoint_2/ });
    expect(copy.ariaSelected).toBe("true");
    fireEvent.contextMenu(screen.getByRole("treeitem", { name: /^ramp/ }));
    fireEvent.click(await screen.findByText("Duplicate"));
    await waitFor(async () => {
      const fields = await retrieveFields();
      expect(fields.map(({ name, pointer }) => [name, pointer])).toEqual([
        ["setpoint", "/setpoint"],
        ["setpoint_2", "/setpoint_2"],
        ["ramp", "/ramp"],
        ["ramp_2", "/ramp_2"],
      ]);
      const [target] = await retrieveTargets();
      expect(bindingsOf(target, fields)).toEqual([
        ["setpoint", ch.key],
        ["ramp", 5],
        ["setpoint_2", 0],
        ["ramp_2", 5],
      ]);
    });
  });

  it("should bind a copy of a field on each target that sends its message", async () => {
    const { retrieveTargets, retrieveFields } = await renderTargets(["a", "b"]);
    const [setpoint] = await screen.findAllByRole("treeitem", { name: /^setpoint/ });
    fireEvent.contextMenu(setpoint);
    fireEvent.click(await screen.findByText("Duplicate"));
    await waitFor(async () => {
      const fields = await retrieveFields();
      const targets = await retrieveTargets();
      expect(targets.map((t) => bindingsOf(t, fields))).toEqual([
        [
          ["setpoint", 0],
          ["setpoint_2", 0],
        ],
        [
          ["setpoint", 0],
          ["setpoint_2", 0],
        ],
      ]);
    });
  });

  it("should offer no Duplicate on a field at the whole document", async () => {
    const value = icd.jsonFieldZ.parse({ name: "value", pointer: "", type: "float" });
    await renderTargets(["a"], [value]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /^value/ }));
    expect(await screen.findByText("Delete from ICD")).toBeTruthy();
    expect(screen.queryByText("Duplicate")).toBeNull();
  });

  it("should add a field to a target from its menu, and select the field", async () => {
    const { retrieveTargets, retrieveFields } = await renderTargets(["a", "b"]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /^Target t1/ }));
    fireEvent.click(await screen.findByText("Add field"));
    // The targets send one message, so the field shows under each.
    const added = await screen.findAllByRole("treeitem", { name: /^Field 2/ });
    expect(added.map(({ ariaSelected }) => ariaSelected === "true")).toEqual([
      false,
      true,
    ]);
    await waitFor(async () => {
      const fields = await retrieveFields();
      const targets = await retrieveTargets();
      expect(targets.map((t) => bindingsOf(t, fields))).toEqual([
        [
          ["setpoint", 0],
          ["Field 2", 0],
        ],
        [
          ["setpoint", 0],
          ["Field 2", 0],
        ],
      ]);
    });
  });

  describe("folders", () => {
    const setpoint = createSetpoint();
    const ramp = createRamp();
    // The Core needs a default for a field that is off.
    const offRamp = icd.jsonFieldZ.parse({ ...ramp, default: 0 });

    const createFolder = async () =>
      await client.groups.create({ name: uniqueName("folder"), scope: "channel" });

    // Renders a target for each topic, with names[i] for the channels of its fields.
    const renderNames = async (topics: string[], names: [string, string][]) => {
      const { retrieveTargets } = await renderTargets(topics, [setpoint, ramp], (i) =>
        [setpoint, ramp].map(({ key }, j) => ({
          type: "channel",
          field: key,
          channel: 0,
          name: names[i][j],
        })),
      );
      /** Waits until the names in each target are the given ones. */
      return async (...expected: string[][]): Promise<void> =>
        await waitFor(async () =>
          expect(
            (await retrieveTargets()).map((t) =>
              t.type === "plain"
                ? t.message.bindings.map((b) => (b.type === "channel" ? b.name : null))
                : [],
            ),
          ).toEqual(expected),
        );
    };

    const findItem = async (name: string): Promise<HTMLElement> =>
      (await screen.findAllByRole("treeitem", { name: new RegExp(`^${name}`) }))[0];

    it("should put the new channel of a field in the picked folder", async () => {
      const { name } = await createFolder();
      const awaitNames = await renderNames(["a"], [["tank.set", "ramp"]]);
      await moveToFolder(await findItem("setpoint"), name);
      await awaitNames([`${name}.set`, "ramp"]);
    });

    it("should put each new channel of a group in the picked folder", async () => {
      const { name } = await createFolder();
      const awaitNames = await renderNames(
        ["a", "a", "b"],
        [
          ["tank.set", "ramp"],
          ["", "ramp_2"],
          ["set_3", "ramp_3"],
        ],
      );
      await moveToFolder(await findItem("Topic a"), name);
      await awaitNames(
        [`${name}.set`, `${name}.ramp`],
        [`${name}.`, `${name}.ramp_2`],
        ["set_3", "ramp_3"],
      );
    });

    it("should keep only the folder in the name of a copied field", async () => {
      const awaitNames = await renderNames(["a"], [["tank.set", "ramp"]]);
      fireEvent.contextMenu(await findItem("setpoint"));
      fireEvent.click(await screen.findByText("Duplicate"));
      await awaitNames(["tank.set", "ramp", "tank."]);
    });

    it("should keep only the folders in the names of a copied target", async () => {
      const awaitNames = await renderNames(["a"], [["tank.set", "ramp"]]);
      fireEvent.contextMenu(await findItem("Target t0"));
      fireEvent.click(await screen.findByText("Duplicate"));
      await awaitNames(["tank.set", "ramp"], ["tank.", ""]);
    });

    it("should give a copied target new channels, on or off, and keep its fixed values", async () => {
      const mode = icd.jsonFieldZ.parse({
        name: "mode",
        pointer: "/mode",
        type: "string",
      });
      const auto: icd.WriteBinding = {
        type: "value",
        field: mode.key,
        value: { type: "string", value: "auto" },
      };
      const { key: channel } = await client.channels.create({
        name: uniqueName("cmd"),
        dataType: "float64",
        virtual: true,
      });
      const { retrieveTargets } = await renderTargets(
        ["a"],
        [setpoint, offRamp, mode],
        () => [{ type: "channel", field: setpoint.key, channel, name: "" }, auto],
        [{ type: "channel", field: ramp.key, channel: 0, name: "tank.ramp" }],
      );
      fireEvent.contextMenu(await findItem("Target t0"));
      fireEvent.click(await screen.findByText("Duplicate"));
      await waitFor(async () =>
        expect((await retrieveTargets())[1]).toMatchObject({
          key: "t0_copy",
          message: {
            bindings: [{ field: setpoint.key, channel: 0, name: "" }, auto],
            disabledBindings: [{ field: ramp.key, channel: 0, name: "tank." }],
          },
        }),
      );
    });

    it("should add a field in the folder of a selected field that is off", async () => {
      const { retrieveTargets } = await renderTargets(
        ["a"],
        [setpoint, offRamp],
        () => [{ type: "channel", field: setpoint.key, channel: 0, name: "set" }],
        [{ type: "channel", field: ramp.key, channel: 0, name: "tank.ramp" }],
      );
      fireEvent.click(await findItem("ramp"));
      fireEvent.contextMenu(await findItem("Target t0"));
      fireEvent.click(await screen.findByText("Add field"));
      await waitFor(async () =>
        expect(await retrieveTargets()).toMatchObject([
          { message: { bindings: [{ name: "set" }, { name: "tank." }] } },
        ]),
      );
    });

    it("should add a field to each target in the folder of its last field", async () => {
      const awaitNames = await renderNames(
        ["a", "b"],
        [
          ["set", "tank.ramp"],
          ["valve.set", "ramp"],
        ],
      );
      fireEvent.contextMenu(await findItem("Target t0"));
      fireEvent.click(await screen.findByText("Add field"));
      await awaitNames(["set", "tank.ramp", "tank."], ["valve.set", "ramp", ""]);
    });

    it("should add a field to each target in the folder of the selected field", async () => {
      const awaitNames = await renderNames(
        ["a", "b"],
        [
          ["tank.set", "ramp"],
          ["valve.set", "ramp"],
        ],
      );
      fireEvent.click(await findItem("setpoint"));
      fireEvent.contextMenu(await findItem("Target t0"));
      fireEvent.click(await screen.findByText("Add field"));
      await awaitNames(["tank.set", "ramp", "tank."], ["valve.set", "ramp", "valve."]);
    });
  });

  it("should keep a selected target in view when it moves to a new group", async () => {
    await renderTargets(["a", "a"]);
    fireEvent.click(await screen.findByRole("treeitem", { name: /^Target t0/ }));
    fireEvent.change(screen.getByPlaceholderText("Topic of the selected target"), {
      target: { value: "b" },
    });
    await screen.findByRole("treeitem", { name: /^Topic b/ });
    expect(screen.getByRole("treeitem", { name: /^Target t0/ }).ariaSelected).toBe(
      "true",
    );
    expect(screen.getByRole("treeitem", { name: /^Target t1/ })).toBeTruthy();
    expect(screen.getByDisplayValue("b")).toBeTruthy();
  });

  it("should hide the targets of a group that its caret closes, until it opens", async () => {
    await renderTargets(["a", "a"]);
    const caret = async () =>
      (await screen.findByRole("treeitem", { name: /^Topic a/ })).querySelector(
        ".lyra-tree__expansion-indicator",
      ) as Element;
    fireEvent.click(await caret());
    await waitFor(() =>
      expect(screen.queryByRole("treeitem", { name: /^Target t0/ })).toBeNull(),
    );
    fireEvent.click(await caret());
    await screen.findByRole("treeitem", { name: /^Target t1/ });
  });

  it("should offer Add field only on one target", async () => {
    await renderTargets(["a"]);
    fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /^Topic a/ }));
    expect(await screen.findByText("Disable")).toBeTruthy();
    expect(screen.queryByText("Add field")).toBeNull();
  });
});
