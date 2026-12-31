#!/usr/bin/env python3
"""Rebuild the notification chart glyph atlas from NotoSansCJKsc-Regular.otf.
Usage: python3 scripts/build-wecom-font-atlas.py /path/to/NotoSansCJKsc-Regular.otf
Requires Pillow. The distributed atlas includes the Noto CJK OFL notice.
"""
import json
from pathlib import Path
import sys

from PIL import Image, ImageDraw, ImageFont

out = Path(__file__).resolve().parent.parent / "internal/wecomnotify/assets"
chars = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz .-+/,%¥（）最近七天运营趋势已核实利润元模型调用次数暂无数据日期"
scale = 3
atlas = Image.new("RGBA", (1024, 2048))
entries = {}
x, y, row_height = 1, 1, 0
for size in (18, 22, 30):
    font = ImageFont.truetype(sys.argv[1], size * scale)
    glyphs = {}
    for char in dict.fromkeys(chars):
        left, top, right, bottom = font.getbbox(char, anchor="ls")
        advance = font.getlength(char) / scale
        if right <= left or bottom <= top:
            glyphs[char] = {"advance": advance}
            continue
        mask = Image.new("L", (right-left+6, bottom-top+6))
        ImageDraw.Draw(mask).text((3-left, 3-top), char, font=font, fill=255, anchor="ls")
        # Align bearings to whole pixels before shrinking.
        l, t = left//scale-1, top//scale-1
        r, b = (right+scale-1)//scale+1, (bottom+scale-1)//scale+1
        cell = Image.new("L", ((r-l)*scale, (b-t)*scale))
        cell.paste(mask, (left-l*scale-3, top-t*scale-3))
        cell = cell.resize((r-l, b-t), Image.Resampling.LANCZOS)
        w, h = cell.size
        if x+w+1 >= atlas.width:
            x, y, row_height = 1, y+row_height+2, 0
        if y+h+1 >= atlas.height:
            raise RuntimeError("atlas too small")
        rgba = Image.new("RGBA", cell.size, (255,255,255,0))
        rgba.putalpha(cell)
        atlas.paste(rgba, (x,y))
        glyphs[char] = dict(x=x,y=y,w=w,h=h,dx=l,dy=t,advance=advance)
        x += w+2
        row_height = max(row_height,h)
    entries[str(size)] = glyphs
atlas.crop((0,0,atlas.width,y+row_height+1)).save(out/"chart-glyphs.png", optimize=True)
(out/"chart-glyphs.json").write_text(json.dumps(entries, ensure_ascii=False, separators=(",",":")))
