"""Check the published pages with an HTML5 parser, including generated fragments."""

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
for url in urls:
    path = site / url.removeprefix(base) / "index.html"
    doc = html5lib.parse(path.read_text(), namespaceHTMLElements=False)
    anchors[url] = {node.get("id") for node in doc.iter() if "id" in node.attrib}
    if "__config" not in anchors[url] or len(list(doc.iter("h1"))) != 1:
        errors.append(f"{url} has malformed content or a missing page heading")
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
