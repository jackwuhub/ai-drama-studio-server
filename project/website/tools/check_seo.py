#!/usr/bin/env python3
"""Validate a built public website without JavaScript or network access."""
import json
import sys
from html.parser import HTMLParser
from pathlib import Path
from urllib.parse import urlsplit
import xml.etree.ElementTree as ET

BASE = "https://www.yuchuangworks.com"
root = Path(sys.argv[1]).resolve()


class Page(HTMLParser):
    def __init__(self):
        super().__init__()
        self.titles = []
        self.descriptions = []
        self.canonicals = []
        self.links = []
        self.h1_count = 0
        self.in_title = False
        self.in_json = False
        self.structured = []

    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        if tag == "title":
            self.in_title = True
        if tag == "h1":
            self.h1_count += 1
        if tag == "meta" and a.get("name") == "description":
            self.descriptions.append(a.get("content", ""))
        if tag == "link" and a.get("rel") == "canonical":
            self.canonicals.append(a.get("href"))
        if tag == "a" and a.get("href", "").startswith("/"):
            self.links.append(a["href"])
        if tag == "script" and a.get("type") == "application/ld+json":
            self.in_json = True

    def handle_endtag(self, tag):
        if tag == "title":
            self.in_title = False
        if tag == "script":
            self.in_json = False

    def handle_data(self, data):
        if self.in_title:
            self.titles.append(data)
        if self.in_json:
            self.structured.append(json.loads(data))


def local_file(path):
    target = root / path.lstrip("/")
    return target / "index.html" if path.endswith("/") else target


ns = {"s": "http://www.sitemaps.org/schemas/sitemap/0.9"}
urls = [e.text for e in ET.parse(root / "sitemap.xml").findall("s:url/s:loc", ns)]
assert len(urls) == len(set(urls)) and len(urls) >= 7, urls
assert f"Sitemap: {BASE}/sitemap.xml" in (root / "robots.txt").read_text()
titles, descriptions = set(), set()
for url in urls:
    assert url.startswith(BASE + "/"), url
    path = urlsplit(url).path
    page = Page()
    page.feed(local_file(path).read_text())
    title = "".join(page.titles).strip()
    assert title and title not in titles, (path, title)
    titles.add(title)
    assert len(page.descriptions) == 1 and page.descriptions[0] not in descriptions, path
    assert page.descriptions[0].strip(), path
    descriptions.add(page.descriptions[0])
    assert page.canonicals == [url], (path, page.canonicals)
    assert page.h1_count == 1 and page.structured, (path, page.h1_count)
    assert page.structured[0]["url"] == url, path
    for link in page.links:
        target = urlsplit(link).path
        if target:
            assert local_file(target).is_file(), (path, link)
print(f"SEO checks passed for {len(urls)} static pages")
