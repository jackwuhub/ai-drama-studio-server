#!/usr/bin/env python3
"""Build the public website from its explicit static file set."""
import argparse
from pathlib import Path
import shutil

parser = argparse.ArgumentParser()
parser.add_argument("--output", required=True)
args = parser.parse_args()
source = Path(__file__).resolve().parent.parent / "website" / "src"
output = Path(args.output).resolve()
if output == source or source in output.parents:
    raise SystemExit("output must be outside website source")
output.mkdir(parents=True, exist_ok=True)
for name in ("index.html", "docs.html", "downloads.html", "downloads.css", "favicon.ico", "favicon-32.png", "site.css", "header-glass.css", "site.js", "motion.css", "motion.js", "docs.css", "docs.js", "yuchuang.webp", "drama-street.webp", "drama-window.webp", "director-set.webp", "cinema.css", "cinema.js", "comic.css", "comic-rain.webp", "storybook.css", "storybook.js", "resource-glass.css", "storyboards.webp", "editing-room.webp", "palace-film.webp", "palace-background.webp", "palace-person.webp", "palace-sketch.webp", "street-film.webp", "street-sketch.webp", "style-forest.webp", "style-city.webp", "style-ink.webp", "rain-overlay.svg", "seo.css", "robots.txt", "sitemap.xml", "googleb87de744acd57bc9.html", "baidu_verify_codeva-YgQ7kzKuhk.html"):
    shutil.copyfile(source / name, output / name)

for name in ("ai-short-drama", "ai-storyboard", "ai-character-assets", "ai-video-generation"):
    (output / name).mkdir(exist_ok=True)
    shutil.copyfile(source / name / "index.html", output / name / "index.html")
