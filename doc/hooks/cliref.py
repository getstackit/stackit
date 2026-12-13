"""Render Cobra help as Markdown, keeping literal terminal text out of HTML."""

import re
import subprocess
from html import escape
from pathlib import Path


def help_text(binary, *args):
    return subprocess.check_output([binary, *args, "--help"], text=True, timeout=15)


def commands(help_output):
    _, _, listing = help_output.partition("Available Commands:\n")
    for line in listing.splitlines():
        if not line.strip():
            break
        if "passthrough" not in line.lower():
            yield line.split()[0]


def flags(section):
    rows = ["| Flag | Description |", "|:-----|:------------|"]
    for line in section.splitlines():
        if line.lstrip().startswith("-"):
            flag, _, note = line.strip().partition("  ")
            note = escape(note.strip(), quote=False).replace("|", "&#124;")
            rows.append(f"| `{flag}` | {note} |")
    return "\n".join(rows)


def format_help(raw):
    description, _, usage = raw.partition("\nUsage:\n")
    usage, _, options = usage.partition("\nFlags:\n")
    # Cobra prints Command.Example after usage. Some commands also include
    # a hand-written Examples section in their long description.
    usage, _, command_examples = usage.partition("\nExamples:\n")
    usage = usage.split("\n\n")[0].strip()
    options = options.partition("\nGlobal Flags:")[0]
    body, _, examples = description.partition("\nExamples:\n")
    parts = [f"```text\n{usage}\n```"]
    # Help may contain HTML-like placeholders and shell comments starting with #.
    for paragraph in body.strip().split("\n\n"):
        if re.search(r"^\s{2,}\S", paragraph, re.M):
            parts.append(f"```text\n{paragraph}\n```")
        else:
            parts.append(escape(paragraph, quote=False))
    for block in (examples, command_examples):
        if block:
            parts.append("```bash\n" + re.sub("^  ", "", block.rstrip(), flags=re.M) + "\n```")
    if options:
        parts.extend(["**Flags**", flags(options)])
    return "\n\n".join(parts)


def on_pre_build(config):
    doc = Path(config.docs_dir).parent
    binary = doc.parent / "bin/stackit"
    main = help_text(binary)
    names = list(commands(main))
    if not names:
        raise ValueError("No CLI commands found in stackit --help")
    sections = ["```text\nstackit <command> [flags]\n```"]
    for name in names:
        sections.append(f"## {name} {{#stackit-{name}}}")
        if (doc / f"src/cli/{name}.md").exists():
            sections.append(f"[stackit {name} examples and flags]({name}.md)")
        else:
            sections.append(format_help(help_text(binary, name)))
    sections.extend(["## Global Flags", flags(main.partition("\nFlags:\n")[2])])
    (doc / "includes/cli-reference.md").write_text("\n\n".join(sections) + "\n")


def on_page_markdown(markdown, page, config, files):
    if cmd := page.meta.get("command"):
        binary = Path(config.docs_dir).parents[1] / "bin/stackit"
        help_output = help_text(binary, *cmd.split())
        return markdown + "\n## Usage and flags\n\n" + format_help(help_output)
