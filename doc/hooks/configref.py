"""
Generate config reference documentation from stackit docs config output.

This hook runs during the build process and generates the config-reference.md
file in the includes directory based on the config metadata registry.
"""

import subprocess
from pathlib import Path
from mkdocs.config.defaults import MkDocsConfig


def on_pre_build(config: MkDocsConfig):
    """Generate config reference documentation before building the site."""
    doc_dir = Path(config.docs_dir).parent
    binary = doc_dir.parent / "bin/stackit"
    config_docs, yaml_example = (
        subprocess.check_output([binary, "docs", cmd], text=True)
        for cmd in ("config", "yaml-example")
    )
    output = _build_config_reference(config_docs, yaml_example)
    (doc_dir / "includes/config-reference.md").write_text(output)


def _build_config_reference(config_docs: str, yaml_example: str) -> str:
    """Build the complete config reference document."""
    output = []

    output.append(config_docs)

    output.append("## Team configuration (`.stackit.yaml`)")
    output.append("")
    output.append("For team-wide settings that should be shared across all contributors, create a `.stackit.yaml` file in your repository root and commit it to version control. Team settings act as defaults that individual developers can override in their personal git config.")
    output.append("")
    output.append("See the [Team Collaboration Guide](../workflows/collaboration.md) for collaboration patterns using shared configuration.")
    output.append("")
    output.append("```yaml")
    output.append(yaml_example)
    output.append("```")
    output.append("")

    return '\n'.join(output)
