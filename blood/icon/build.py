#!/usr/bin/env python3
"""Draws clack-blood's app icon: Clack's mark on crimson, with a blood drip.

Needs rsvg-convert and Pillow. The mark, the macOS grid and the .icns writer
are Clack's own (assets/icon), so the two icons stay one family.

    python3 blood/icon/build.py
"""
import os
import sys

sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(HERE, "..", "..", "assets", "icon"))
import gen_svg  # noqa: E402

gen_svg.BG_TOP = "#D3122F"
gen_svg.BG_BOTTOM = "#3A0209"
gen_svg.GLYPH = "#FFF1F0"
gen_svg.ACCENT = "#FF5A66"

import build  # noqa: E402

# Drips from the tile's top edge: x, width, length on the 1024 canvas.
DRIPS = ((168, 54, 150), (250, 40, 84), (770, 46, 112), (850, 58, 196))


def drips():
    out = []
    for x, w, n in DRIPS:
        r = w / 2
        out.append(f'<path d="M{x - r} -10V{n - r}A{r} {r} 0 0 0 {x + r} {n - r}V-10Z" fill="#7A0616"/>')
    return "".join(out)


def tile(svg, small):
    """Adds the drips under the mark, clipped to the tile. Too fine for 16-32 px."""
    if small:
        return svg
    clip = '<defs><clipPath id="tile"><rect width="1024" height="1024" rx="225"/></clipPath></defs>'
    mark = gen_svg.glyph(False)
    return svg.replace(mark, f'{clip}<g clip-path="url(#tile)">{drips()}</g>{mark}')


def full(n):
    small = n <= 32
    return build.render_svg(tile(gen_svg.full(small), small), n)


def mac(n):
    small = n <= 32
    return build.render_svg(tile(gen_svg.macos(small), small), n)


if __name__ == "__main__":
    build.mac = mac
    build.write_icns(os.path.join(HERE, "AppIcon.icns"))
    for n in (32, 64, 128, 256, 512, 1024):
        full(n).save(os.path.join(HERE, f"clack-blood-{n}.png"), optimize=True)
