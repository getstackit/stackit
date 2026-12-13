"""Check the published pages with an HTML5 parser, including generated fragments."""

import json
import os
import re
from pathlib import Path
from urllib.parse import unquote, urljoin, urlsplit
from xml.etree import ElementTree

import html5lib

site = Path(__file__).parent / "_site"
urls = [loc.text for loc in ElementTree.parse(site / "sitemap.xml").iterfind(".//{*}loc")]
base = min(urls, key=len)
anchors = {}
links = []
errors = []
titles = set()
for url in urls:
    path = site / url.removeprefix(base) / "index.html"
    doc = html5lib.parse(path.read_text(), namespaceHTMLElements=False)
    anchors[url] = {node.get("id") for node in doc.iter() if "id" in node.attrib}
    if "__config" not in anchors[url] or len(list(doc.iter("h1"))) != 1:
        errors.append(f"{url} has malformed content or a missing page heading")
    title = doc.findtext(".//title")
    if not title or title in titles:
        errors.append(f"{url} has a missing or duplicate title")
    titles.add(title)
    if [n.get("href") for n in doc.findall(".//link[@rel='canonical']")] != [url]:
        errors.append(f"{url} must have exactly one matching canonical URL")
    if os.getenv("CI", "").lower() == "true":
        for prop in ("og:title", "twitter:title"):
            nodes = doc.findall(f".//meta[@property='{prop}']")
            if [n.get("content") for n in nodes] != [title]:
                errors.append(f"{url} inconsistent {prop}")
    json.loads(doc.findtext(".//script[@type='application/ld+json']"))
    if url in {base + "cli/sync/", base + "cli/restack/"}:
        # Only check generated examples. The prose above also shows these flags.
        examples = []
        in_usage = False
        for node in doc.iter():
            if node.tag == "h2":
                in_usage = node.get("id") == "usage-and-flags"
            if in_usage and node.tag == "pre":
                examples.append("".join(node.itertext()))
        for flag in ("--all-stacks", "--verbose"):
            if not any(flag in block for block in examples):
                errors.append(f"{url} missing generated example for {flag}")
    for video in doc.iter("video"):
        for key in ("src", "poster"):
            asset = urljoin(url, video.get(key, ""))
            if not (site / asset.removeprefix(base)).is_file():
                errors.append(f"{url} missing video {key} {asset}")
    for a in doc.iter("a"):
        if href := a.get("href"):
            target = urljoin(url, href)
            if target.startswith(base):
                links.append((url, target))

reference = (site.parent / "includes/cli-reference.md").read_text()
expected = set(re.findall(r"^## .+? \{#(stackit-[^}]+)\}", reference, re.M))
missing = expected - anchors[base + "cli/reference/"]
if not expected or missing:
    errors.append(f"Missing CLI reference sections {sorted(missing)}")

for url, target in links:
    parts = urlsplit(target)
    page = parts._replace(fragment="", query="").geturl()
    if page not in anchors:
        if (site / page.removeprefix(base)).is_file():
            continue
    elif not parts.fragment or unquote(parts.fragment) in anchors[page]:
        continue
    errors.append(f"{url} -> {target}")

if errors:
    raise SystemExit("\n".join(sorted(set(errors))))
print(f"Checked {len(urls)} pages and {len(links)} internal links")
