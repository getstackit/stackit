"""Use one title for the browser and social cards, and date source-backed pages."""

from pathlib import Path
import subprocess


def on_page_markdown(markdown, page, config, files):
    title = page.meta.get("title", page.title)
    page.meta["search_title"] = (
        title if "stackit" in title.lower() else f"{title} – {config.site_name}"
    )
    page.update_date = ""
    # A docs rebuild doesn't indicate a content change. Omit dates for
    # generated references, where no individual file represents the page.
    if page.file.abs_src_path and not page.url.startswith("cli/"):
        root = Path(config.docs_dir).parent.parent
        if (root / ".git").exists():
            source = "CONTRIBUTING.md" if page.url == "community/contributing/" else page.file.abs_src_path
            page.update_date = subprocess.check_output(
                ["git", "log", "-1", "--format=%cs", "--", source], cwd=root, text=True
            ).strip()
