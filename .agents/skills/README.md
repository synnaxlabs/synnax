# Skills

Shared skills for every agent in this repo. Each folder holds one `SKILL.md` and the
files it loads. `.claude/skills` links to this folder.

There are two kinds. Agents load most skills on their own, from the description. The
user types some skills as commands, such as `/itemize` and `/restate`.

## Writing a skill

<!-- R-e8e7d0 ruled Q2149 -->

- A skill SHOULD hold steps. When a rule must hold even if the skill does not load, the
  rule SHOULD also have one line in a rules file (root `AGENTS.md`, a folder
  `AGENTS.md`, or a guide in `docs/agents/`) that states it and names the skill.

<!-- R-3a60ac ruled Q2149 -->

- Where an agent loads a skill on its own, the description is the trigger. It SHOULD
  lead with the main use in plain words, then give the other uses, then say what the
  skill is not for. Every description MUST stay under 1,024 characters and parse as
  YAML, with `name` equal to the folder name. `.github/scripts/tests/test_skills.py`
  checks the parse and the name.

<!-- R-9d9780 ruled Q2149 Q2160 -->

- Where the user types a skill as a command, its body SHOULD do what the user means by
  the command, and its description matters less. A change to what a typed skill does
  SHOULD reach the user in the PR, because it changes the user's own tool.

<!-- R-0407e2 ruled Q2149 -->

- A skill SHOULD use the house form: sentence case, numbered steps with a "done when"
  where a step has an end, and MUST, SHOULD, and MAY as root `AGENTS.md` "How rules
  work" defines them, with no capitals or emoji for emphasis. When a ruling changes a
  skill's process, the same PR SHOULD edit the skill.

<!-- R-b413d5 ruled Q2149 Q2160 -->

- If no step uses a skill and nobody loaded or typed it in a month, then it SHOULD be
  retired, after one line to its author. Typed calls count as use.
