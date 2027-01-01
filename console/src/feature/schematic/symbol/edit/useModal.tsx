// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/symbol/edit/Edit.css";

import { type group, type schematic, status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Diagram, Project, Schematic } from "@synnaxlabs/pluto";
import { id, type xy } from "@synnaxlabs/x";
import pluralize from "pluralize";
import { type ReactElement, useState } from "react";
import type { z } from "zod";

import { CommandInspector } from "@/feature/schematic/symbol/edit/CommandInspector";
import { HandleInspector } from "@/feature/schematic/symbol/edit/HandleInspector";
import { Inspector } from "@/feature/schematic/symbol/edit/Inspector";
import { Layers, type Tab } from "@/feature/schematic/symbol/edit/Layers";
import { type Click, Preview } from "@/feature/schematic/symbol/edit/Preview";
import {
  resolveScope,
  type Scope,
  scopeAt,
} from "@/feature/schematic/symbol/edit/scope";
import {
  MenuItems,
  type Selection,
  useActions,
  WHOLE,
} from "@/feature/schematic/symbol/edit/Selection";
import { SelectionInspector } from "@/feature/schematic/symbol/edit/SelectionInspector";
import { StateInspector } from "@/feature/schematic/symbol/edit/StateInspector";
import { StateStrip } from "@/feature/schematic/symbol/edit/StateStrip";
import { useConfirmSave } from "@/feature/schematic/symbol/edit/useConfirmSave";
import { Spec } from "@/feature/schematic/symbol/spec";
import { useImport } from "@/feature/schematic/symbol/useImport";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

const path = Schematic.Symbol.formPath;

export interface ModalParams {
  /** When provided, the modal edits the existing symbol with this key. */
  symbolKey?: Schematic.Symbol.FormQuery["key"];
  /** The group a new symbol joins. */
  group?: group.Key;
}

const Editor = ({
  symbolKey,
  group,
  close,
}: Modals.ContentProps<ModalParams, void>): ReactElement => {
  const isCreate = symbolKey == null;
  const initialValues: z.infer<typeof Schematic.Symbol.formSchema> = {
    handle: "",
    name: "",
    group,
    data: {
      drawing: { type: "svg", markup: "" },
      parts: [],
      previewViewport: { zoom: 1, position: { x: 0, y: 0 } },
      handles: [],
      strokeScaled: false,
      states: [Spec.createState()],
      commands: [],
      looks: [],
      interactions: [],
      scale: 1,
    },
  };
  const { form, save, variant } = Schematic.Symbol.useForm({
    query: symbolKey == null ? null : { key: symbolKey },
    initialValues,
    afterSave: () => close(),
  });
  Modals.useBusy(variant === "loading");
  const dismiss = Modals.useDismiss();
  const importSymbols = useImport();
  const stored = Schematic.Symbol.useResult(
    symbolKey == null ? null : { key: symbolKey, includeUses: true },
  );
  // The uses load after the form. The symbol without them is in the cache once the form
  // shows, so edits made while the uses load still ask before a close.
  const loaded = Schematic.Symbol.useResult(
    symbolKey == null ? null : { key: symbolKey },
  );
  Modals.useUnsaved(() => {
    const base = isCreate ? initialValues : loaded.data;
    // Until the stored symbol loads, there is nothing to compare with.
    if (base == null) return false;
    const { name, data } = form.value();
    return (
      name !== base.name || Spec.edited(Schematic.Symbol.nameShapes(base.data), data)
    );
  });
  const confirmSave = useConfirmSave();
  const [scopeState, setScope] = useState<Scope>({ state: Spec.STATE });
  const [selection, setSelection] = useState<Selection>(WHOLE);
  const [tab, setTab] = useState<Tab>("drawing");
  const [hoveredPart, setHoveredPart] = useState<string | undefined>(undefined);
  // The shape item of the tree under the pointer, and the shape under the pointer
  // on the canvas.
  const [hoveredShape, setHoveredShape] = useState<string | undefined>(undefined);
  const [canvasHover, setCanvasHover] = useState<string | undefined>(undefined);
  const select = (members: Spec.Members) => {
    setTab("drawing");
    setSelection({ type: "drawing", ...members });
  };
  const selectPart = (key: string) => select({ parts: [key], shapes: [] });
  const actions = useActions({ form, select });

  const addHandle = () => {
    const handles = form.get(path.data.handles).value;
    const handle: schematic.symbol.Handle = {
      key: `handle-${id.create()}`,
      position: { x: 0.5, y: 0.5 },
      orientation: "left",
    };
    form.set(path.data.handles, [...handles, handle]);
    setSelection({ type: "handle", key: handle.key });
  };

  const selectHandle = (key: string) => {
    setTab("drawing");
    setSelection({ type: "handle", key });
  };

  const placeHandle = (key: string, position: xy.XY) => {
    const handles = form.get(path.data.handles).value;
    const i = handles.findIndex((h) => h.key === key);
    if (i !== -1)
      form.set(path.data.handles, handles.with(i, { ...handles[i], position }));
  };

  const addCommand = () => {
    const [next, key] = Spec.addCommand(form.get(path.data).value);
    form.set(path.data, next);
    setTab("data");
    setSelection({ type: "command", key });
  };

  // picked returns what a click on selector picks: the shape as its part holds it, such
  // as a group around it, or the shape itself when deep or in no part.
  const picked = (selector: string, deep: boolean): string => {
    if (deep) return selector;
    const spec = form.get(path.data).value;
    return Spec.holdings(spec, [selector])[0]?.selector ?? selector;
  };
  const current = (): Spec.Members =>
    selection.type === "drawing" ? selection : { parts: [], shapes: [] };
  // Shapes picked with no part around them, which the group key makes into a part.
  const loose = current().parts.length === 0 ? current().shapes : [];

  // A click selects a shape as its part holds it, and a double click selects the shape
  // itself. A click with a modifier key adds the shape or takes it out.
  const handleElementClick = (shape: string, click: Click) => {
    if (click.additive && click.detail > 1) return;
    const selector = picked(shape, click.detail > 1);
    if (!click.additive) return select({ parts: [], shapes: [selector] });
    const { parts, shapes } = current();
    select({
      parts,
      shapes: shapes.includes(selector)
        ? shapes.filter((s) => s !== selector)
        : [...shapes, selector],
    });
  };

  // A right click on a shape out of the selection selects it first.
  const canvasMenu = Menu.useContextMenu();
  const handleCanvasMenu = (shape: string | null, event: React.MouseEvent) => {
    const { parts, shapes } = current();
    if (shape != null) {
      const spec = form.get(path.data).value;
      const selected = [
        ...spec.parts.filter((p) => parts.includes(p.key)).flatMap((p) => p.selectors),
        ...shapes,
      ];
      const el = Spec.parseDrawing(spec.drawing.markup).querySelector(shape);
      // The spans of a text are part of its shape.
      const inside =
        el != null &&
        selected.some(
          (s) =>
            el.closest(s) != null ||
            (el.tagName === "text" && el.querySelector(s) != null),
        );
      if (!inside) select({ parts: [], shapes: [picked(shape, false)] });
    } else if (parts.length + shapes.length === 0) return;
    canvasMenu.open(event);
  };

  const states = Form.useFieldValue(path.data.states, { ctx: form });
  const commands = Form.useFieldValue(path.data.commands, { ctx: form });
  const parts = Form.useFieldValue(path.data.parts, { ctx: form });
  const handles = Form.useFieldValue(path.data.handles, { ctx: form });
  const scope = resolveScope(states, scopeState);
  const itemsOf: Record<Exclude<Selection["type"], "drawing">, { key: string }[]> = {
    state: states,
    command: commands,
    handle: handles,
  };
  const drawing = Form.useFieldValue(path.data.drawing, { ctx: form });
  const shown: Selection =
    selection.type === "drawing"
      ? {
          ...selection,
          parts: selection.parts.filter((k) => parts.some((p) => p.key === k)),
        }
      : itemsOf[selection.type].some((i) => i.key === selection.key)
        ? selection
        : WHOLE;
  const members = shown.type === "drawing" ? shown : null;
  // One part holding every member shows its own inspector, and no member shows the
  // whole drawing. Any other mix shows what it can do as a selection.
  const holders = Spec.holdings({ drawing, parts }, members?.shapes ?? []);
  const owners = new Set([
    ...(members?.parts ?? []),
    ...holders.flatMap((h) => (h == null ? [] : [h.part.key])),
  ]);
  const [owner] = owners;
  const mixed = owners.size > 1 || holders.some((h) => h == null);
  const selectedShapes = [
    ...parts
      .filter((p) => members?.parts.includes(p.key) === true)
      .flatMap((p) => p.selectors),
    ...(members?.shapes ?? []),
  ].join(", ");
  const hoveredShapes =
    hoveredShape ??
    (hoveredPart == null || members?.parts.includes(hoveredPart) === true
      ? ""
      : (parts.find((p) => p.key === hoveredPart)?.selectors.join(", ") ?? ""));
  const handleSelect = (next: Selection) => {
    setSelection(next);
    // Picking a state shows its values on the canvas.
    if (next.type !== "state") return;
    const state = states.find((s) => s.key === next.key);
    if (state?.type === "enumeration") setScope({ state: state.key });
  };
  const hasSVG = drawing.markup.length > 0;
  const name = Form.useFieldValue(path.name, { ctx: form });
  const createSaveText = isCreate ? "Create" : "Save";
  const handleSave = async () => {
    // The name field sits in the whole drawing inspector.
    if (name.trim() === "") select({ parts: [], shapes: [] });
    const spec = form.get(path.data).value;
    // A fill motion that cannot draw stops the save and selects its part, whose
    // inspector shows why.
    const [part] = Schematic.Node.Custom.levelIssues(spec).keys();
    if (part != null) return selectPart(part);
    const uses = stored.data?.uses ?? [];
    if (
      stored.data != null &&
      uses.length > 0 &&
      Spec.edited(Schematic.Symbol.nameShapes(stored.data.data), spec) &&
      (await confirmSave({ stored: stored.data, spec, uses })) !== true
    )
      return;
    save();
  };
  // A kept edit keeps the editor open, so the import waits for the close.
  const handleImport = async (into: group.Key) => {
    if (await dismiss()) importSymbols(into);
  };
  const useCount = stored.data?.uses?.length;
  // The group of a new symbol gives it its project, which only the Core reads.
  const project = isCreate ? null : loaded.data?.project;

  return (
    <Form.Form<typeof Schematic.Symbol.formSchema> {...form}>
      <Modal.Frame className={CSS.B("symbol-editor")} background={1}>
        <Modal.Header
          icon={<Icon.Schematic />}
          className={CSS.BE("symbol-editor", "header")}
        >
          {["Schematic", "Symbol", name === "" ? (isCreate ? "Create" : "Edit") : name]}
        </Modal.Header>
        {loose.length > 0 && (
          <Shortcut.Handler
            command={Diagram.GROUP_COMMAND}
            onRun={() => actions.make(loose)}
          />
        )}
        <Flex.Box x grow empty className={CSS.BE("symbol-editor", "body")}>
          {hasSVG && (
            <Layers
              selection={shown}
              onSelect={handleSelect}
              tab={tab}
              onTabChange={setTab}
              actions={actions}
              onAddHandle={addHandle}
              onPartHover={setHoveredPart}
              onShapeHover={setHoveredShape}
              canvasHover={canvasHover}
            />
          )}
          <Flex.Box y grow empty className={CSS.BE("symbol-editor", "canvas")}>
            <Menu.ContextMenu
              {...canvasMenu}
              menu={() => (
                <ContextMenu.Menu>
                  {members != null && <MenuItems members={members} actions={actions} />}
                </ContextMenu.Menu>
              )}
            />
            {hasSVG && <StateStrip value={scope} onChange={setScope} />}
            <Form.Field
              path={path.data.drawing.markup}
              showLabel={false}
              showHelpText={false}
            >
              {({ onChange }) => (
                <Preview
                  readings={Spec.readingsAt(scopeAt(scope))}
                  unscoped={scope.value == null}
                  selectedHandle={shown.type === "handle" ? shown.key : undefined}
                  selected={selectedShapes}
                  hovered={hoveredShapes}
                  onShapeHover={setCanvasHover}
                  onBackgroundClick={({ additive }) => {
                    if (!additive) select({ parts: [], shapes: [] });
                  }}
                  onElementClick={handleElementClick}
                  onShapeContextMenu={handleCanvasMenu}
                  onContentsChange={onChange}
                  onHandlePlace={placeHandle}
                  onHandleSelect={selectHandle}
                />
              )}
            </Form.Field>
          </Flex.Box>
          {hasSVG && (
            <Flex.Box y empty className={CSS.BE("symbol-editor", "inspector")}>
              <Project.DocumentProvider value={project}>
                {shown.type === "state" ? (
                  <StateInspector key={shown.key} state={shown.key} />
                ) : shown.type === "command" ? (
                  <CommandInspector key={shown.key} command={shown.key} />
                ) : shown.type === "handle" ? (
                  <HandleInspector key={shown.key} handle={shown.key} />
                ) : members != null && mixed ? (
                  <SelectionInspector members={members} actions={actions} />
                ) : (
                  <Inspector
                    key={owner ?? ""}
                    part={owner}
                    scope={scope}
                    onScopeChange={setScope}
                    actions={actions}
                    onAddCommand={addCommand}
                  />
                )}
              </Project.DocumentProvider>
            </Flex.Box>
          )}
        </Flex.Box>
        <Modal.Footer bordered className={CSS.BE("symbol-editor", "footer")}>
          {isCreate && group != null && (
            <Nav.Bar.Start>
              <Button.Button variant="text" onClick={() => void handleImport(group)}>
                <Icon.Import />
                Import symbol
              </Button.Button>
            </Nav.Bar.Start>
          )}
          {useCount != null && (
            <Nav.Bar.Start>
              <Text.Text level="small" color={9}>
                {useCount === 0
                  ? "No schematic uses this symbol yet"
                  : `Used on ${pluralize("schematic", useCount, true)}`}
              </Text.Text>
            </Nav.Bar.Start>
          )}
          <Nav.Bar.End gap="small">
            <Button.Button variant="outlined" onClick={() => void dismiss()}>
              Cancel
            </Button.Button>
            <Button.Button
              variant="filled"
              status={
                !isCreate && stored.variant === "loading"
                  ? "loading"
                  : status.keepVariants(variant, "loading")
              }
              disabled={!hasSVG || (!isCreate && stored.variant === "error")}
              tooltip={hasSVG ? undefined : "Add a drawing first"}
              onClick={() => void handleSave()}
              command={Shortcut.SUBMIT_COMMAND}
              shortcut
            >
              {createSaveText}
            </Button.Button>
          </Nav.Bar.End>
        </Modal.Footer>
      </Modal.Frame>
    </Form.Form>
  );
};

export const useModal = Modals.create<ModalParams>(Editor);
