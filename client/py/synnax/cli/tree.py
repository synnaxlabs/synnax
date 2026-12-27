#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import argparse
import difflib
import sys
from collections.abc import Callable
from pathlib import Path

from synnax import Synnax, impact, tree
from synnax.cli.prompt import Prompt
from synnax.exceptions import ValidationError
from x.exceptions import Error

CHANGES = 3
"""The exit code of a plan with changes. The code 2 is that of a wrong command line."""


def add_commands(
    commands: "argparse._SubParsersAction[argparse.ArgumentParser]",
) -> None:
    """Adds the commands that write and read the files of a tree to commands."""
    export = commands.add_parser(
        "export",
        allow_abbrev=False,
        help="Write the records of the Core to files, to keep them in Git.",
        description=(
            "Writes one JSON file for each record of the Core to a folder. With "
            "neither --project nor --global, it writes every record. It overwrites the "
            "file of each record, and lists each file whose record the Core does not "
            "have."
        ),
    )
    export.add_argument("root", help="The folder of the tree. It can be a new one.")
    export.add_argument(
        "--project",
        action="append",
        default=[],
        metavar="NAME",
        help="Write this project. Give it once for each project.",
    )
    export.add_argument(
        "--global",
        dest="global_",
        action="store_true",
        help="Write the records in no project.",
    )
    export.add_argument(
        "--prune",
        action="store_true",
        help="Delete each file whose record the Core does not have.",
    )
    export.set_defaults(run=_with_client(run_export))
    schema = commands.add_parser(
        "schema",
        allow_abbrev=False,
        help="Write a JSON Schema, with which an editor checks the files.",
        description=(
            "Writes one JSON Schema for every JSON file of a tree. An editor that uses "
            "it completes the fields of a file, and marks a wrong one. Write it again "
            "after each update of the Core."
        ),
    )
    schema.add_argument(
        "file", help="The file to write, such as .vscode/synnax.schema.json."
    )
    schema.set_defaults(run=_with_client(run_schema))
    plan = commands.add_parser(
        "plan",
        allow_abbrev=False,
        help="Show what an apply of files does, and change nothing.",
        description=(
            "Shows what `sy apply` does with the files of one project, or with the "
            "records in no project. Exits with 0 when the Core matches the files, and "
            f"with {CHANGES} when it does not."
        ),
    )
    _add_plan_options(plan)
    plan.set_defaults(run=_with_client(run_plan))
    apply = commands.add_parser(
        "apply",
        allow_abbrev=False,
        help="Make the records of the Core match files in Git.",
        description=(
            "Makes the records of one project, or the records in no project, match "
            "their files in the commit that is checked out. Shows the plan first, and "
            "asks. It deploys no task."
        ),
    )
    _add_plan_options(apply)
    apply.add_argument(
        "--yes", action="store_true", help="Apply the plan, and do not ask."
    )
    apply.set_defaults(run=_with_client(run_apply))


def _add_plan_options(command: argparse.ArgumentParser) -> None:
    command.add_argument(
        "path",
        help=(
            "The folder of a project, such as projects/stand_3, or the root of the "
            "tree for the records in no project."
        ),
    )
    command.add_argument(
        "--diff", action="store_true", help="Show what changes in each file."
    )
    project = command.add_mutually_exclusive_group()
    project.add_argument(
        "--project",
        metavar="NAME",
        help="The project that the files belong to, when the Core cannot tell.",
    )
    project.add_argument(
        "--new-project",
        action="store_true",
        help="Make a new project when the Core has none that the files belong to.",
    )
    command.add_argument(
        "--no-base",
        action="store_true",
        help=(
            "Plan as if the files were never applied: delete nothing, and show each "
            "difference as a conflict."
        ),
    )
    command.add_argument(
        "--take",
        action="append",
        default=[],
        metavar="PATH",
        help="Do what the files say at PATH, a path of the plan.",
    )
    command.add_argument(
        "--keep",
        action="append",
        default=[],
        metavar="PATH",
        help="Leave the Core as it is at PATH, a path of the plan.",
    )
    command.add_argument(
        "--rename",
        action="append",
        default=[],
        nargs=2,
        metavar=("OLD", "NEW"),
        help="Take the file NEW as a new name or folder of the record at OLD.",
    )
    command.add_argument(
        "--rack",
        action="append",
        default=[],
        nargs=2,
        metavar=("PATH", "NAME"),
        help="Put the new record at PATH on the rack NAME.",
    )
    command.add_argument(
        "--holder",
        action="append",
        default=[],
        nargs=2,
        metavar=("ID", "EFFECT"),
        help="Do EFFECT to the record ID, which holds a record that the plan deletes.",
    )


type _Command = Callable[[Synnax, Prompt, argparse.Namespace], bool]


def _with_client(run: _Command) -> Callable[[argparse.Namespace], bool]:
    """Returns the function that does run with a client of the saved Core. It prints
    why run fails.
    """

    def start(args: argparse.Namespace) -> bool:
        prompt = Prompt()
        try:
            client = Synnax()
        except Error as e:
            prompt.error(str(e))
            return False
        try:
            return run(client, prompt, args)
        except EOFError:
            prompt.error("No answer. To apply from a script, give --yes.")
            return False
        except (Error, OSError) as e:
            prompt.error(str(e))
            return False
        finally:
            client.close()

    return start


def run_export(client: Synnax, prompt: Prompt, args: argparse.Namespace) -> bool:
    """Writes the records of the Core to the files at args.root."""
    gone = client.tree.export(
        args.root,
        projects=args.project,
        global_=args.global_,
        prune=args.prune,
    )
    prompt.info(f"Wrote the records to {args.root}.")
    if len(gone) > 0:
        done = "Deleted" if args.prune else "Kept"
        prompt.info(f"{done} these files, whose records the Core does not have:")
        for path in gone:
            prompt.info(f"  {path}")
        if not args.prune:
            prompt.info("To delete them, export again with --prune.")
    return True


def run_schema(client: Synnax, prompt: Prompt, args: argparse.Namespace) -> bool:
    """Writes the JSON Schema of the files of a tree to args.file."""
    file = Path(args.file)
    file.parent.mkdir(parents=True, exist_ok=True)
    file.write_text(client.tree.schema(), encoding="utf-8", newline="\n")
    prompt.info(f"Wrote the schema to {file}.")
    return True


def run_plan(client: Synnax, prompt: Prompt, args: argparse.Namespace) -> bool:
    """Prints the plan of the files at args.path. Exits with CHANGES when it has a
    line.
    """
    plan = _plan(client, args)
    _show(client, prompt, args, plan)
    if len(plan.lines) > 0:
        sys.exit(CHANGES)
    return True


def run_apply(client: Synnax, prompt: Prompt, args: argparse.Namespace) -> bool:
    """Prints the plan of the files at args.path, asks, and applies it."""
    plan = _plan(client, args)
    _show(client, prompt, args, plan)
    if any(line.choice is None for line in plan.lines):
        prompt.error("Pick for each line that needs it, then apply again.")
        return False
    if len(plan.lines) > 0 and not args.yes and not prompt.confirm("Apply this plan?"):
        prompt.info("Applied nothing.")
        return False
    applied = client.tree.apply(plan)
    prompt.info(f"Applied the commit {applied.commit[:7]}.")
    return True


def _plan(client: Synnax, args: argparse.Namespace) -> tree.Plan:
    try:
        return client.tree.plan(
            args.path,
            project=args.project,
            new_project=args.new_project,
            no_base=args.no_base,
            picks=_picks(client, args),
            holder_picks=[
                impact.Pick.model_validate({"record": record, "effect": effect})
                for record, effect in args.holder
            ],
        )
    except tree.UnknownProjectError as e:
        lines = [str(e)]
        lines += [f'  --project "{p.name}"' for p in e.candidates]
        raise ValidationError("\n".join([*lines, "  --new-project"])) from e


def _picks(client: Synnax, args: argparse.Namespace) -> list[tree.Pick]:
    """Returns the picks of the options, one for each path."""
    picks: dict[str, tree.Pick] = {}

    def at(path: str) -> tree.Pick:
        return picks.setdefault(path, tree.Pick(path=path))

    for path in args.take:
        at(path).choice = "apply"
    for path in args.keep:
        if path in args.take:
            raise ValidationError(f"--take and --keep both name {path}")
        at(path).choice = "keep"
    for old, new in args.rename:
        at(new).from_ = old
    for path, name in args.rack:
        at(path).rack = client.racks.retrieve(name=name).key
    return list(picks.values())


def _show(
    client: Synnax, prompt: Prompt, args: argparse.Namespace, plan: tree.Plan
) -> None:
    """Prints plan."""
    base = "never applied"
    if plan.base_commit is not None:
        base = f"last applied at {plan.base_commit[:7]}"
    elif args.no_base:
        base = "with no base"
    name = "the records in no project"
    if plan.unit != "":
        name = "a new project"
        if plan.project is not None:
            name = f'"{client.projects.retrieve(key=plan.project).name}"'
    prompt.info(f"{args.path} at {plan.commit[:7]} onto {name} ({base})")
    if len(plan.lines) == 0:
        prompt.info("  The Core matches the files.")
    width = max((len(line.path) for line in plan.lines), default=0)
    for line in plan.lines:
        notes = _notes(client, line)
        prompt.info(f"  {_verb(line)}  {line.path:<{width}}  {notes}".rstrip())
        if args.diff or (line.side == "both" and line.change == "update"):
            for text in _diff(line):
                prompt.info(f"      {text}")
    _show_holders(prompt, plan)
    for warning in plan.warnings:
        prompt.error(f"Warning: {warning}")


def _verb(line: tree.Line) -> str:
    """Returns what an apply does with line, in a fixed width."""
    if line.choice is None:
        return "pick  "
    return f"{line.change if line.choice == 'apply' else 'keep':<6}"


def _notes(client: Synnax, line: tree.Line) -> str:
    """Returns what a person must know of line before an apply."""
    notes = []
    if line.from_ is not None:
        notes.append(f"from {line.from_}")
    if line.side == "core":
        notes.append("changed only in the Core")
    elif line.side == "both" and line.change == "create":
        notes.append("the Core no longer has it. To make it again: --take PATH")
    elif line.side == "both":
        notes.append("CONFLICT: also changed in the Core. To leave it: --keep PATH")
    if len(line.fits) > 0:
        olds = " or ".join(line.fits)
        notes.append(f"new, or a new name of {olds}. To pair them: --rename OLD NEW")
    if len(line.racks) > 0:
        names = [f'"{r.name}"' for r in client.racks.retrieve(keys=line.racks)]
        notes.append(f"needs a rack: --rack PATH NAME, with {' or '.join(names)}")
    if line.running:
        notes.append("changed, not deployed: the task runs with its old config")
    return "; ".join(notes)


def _diff(line: tree.Line) -> list[str]:
    """Returns the lines that change in the file of line, and in the text beside it."""
    out = []
    for before, after in (
        (line.before, line.after),
        (line.before_text, line.after_text),
    ):
        lines = difflib.unified_diff(
            (before or "").splitlines(), (after or "").splitlines(), lineterm=""
        )
        # The first two lines name the files, which the plan already does.
        out += list(lines)[2:]
    return out


def _show_holders(prompt: Prompt, plan: tree.Plan) -> None:
    """Prints the records that hold a record that plan deletes."""
    shown = {line.record for line in plan.lines}
    holders = [e for e in plan.holders.entries if e.record not in shown]
    if len(holders) > 0:
        prompt.info("  The deletes also touch these records:")
    for entry in holders:
        picks = ""
        if len(entry.choices) > 0:
            effects = " or ".join(entry.choices)
            picks = f"  To change it: --holder ID EFFECT, with {effects}"
        prompt.info(f"    {entry.effect}  {entry.record}{picks}")
