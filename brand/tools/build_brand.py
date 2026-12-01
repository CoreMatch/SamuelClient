#!/usr/bin/env python3
"""SamuelClient brand asset builder.

Single source of truth for the symbol, wordmark and lockups.  All raster and
print deliverables are generated from the SVG masters produced here.

Requirements: fontTools, cairosvg, Pillow; Ghostscript for CMYK PDF/EPS.
Wordmark source font: Noto Sans Condensed Bold (Apache-2.0), see FONT-NOTICE.md.
"""

from __future__ import annotations

import hashlib
import json
import math
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path

from PIL import Image, ImageDraw
import cairosvg
from fontTools.pens.boundsPen import BoundsPen
from fontTools.pens.svgPathPen import SVGPathPen
from fontTools.pens.transformPen import TransformPen
from fontTools.ttLib import TTFont

ROOT = Path(__file__).resolve().parent.parent
PRODUCT = "samuel-client"
NAME = "SamuelClient"
VERSION = "1.0.0"
UPDATED = "2026-12-02"

PRIMARY = "#D9480F"
INK = "#16181D"
PAPER = "#F7F8FA"

FONT_PATH = Path(
    os.environ.get(
        "SAMUEL_WORDMARK_FONT",
        "/usr/share/fonts/google-noto/NotoSans-CondensedBold.ttf",
    )
)

# Symbol geometry (1000 U master canvas, 20 U grid).
BLOCK = dict(x=180, y=420, w=400, h=400, rx=40)
SHAFT = [(580, 420), (740, 260)]
HEAD = [(820, 180), (780, 300), (700, 220)]
STROKE = 72
REVERSE_STROKE = 68
SLOT_W = 640
SLOT_H = 640
C = 360
G = 160
GS = 0.4 * C


def ceil20(v: float) -> int:
    return int(math.ceil(v / 20.0) * 20)


def fmt(v: float) -> str:
    return f"{v:.2f}".rstrip("0").rstrip(".")


def symbol_bbox(stroke: int = STROKE) -> tuple[float, float, float, float]:
    h = stroke / 2.0
    bx0 = min(BLOCK["x"], min(p[0] for p in SHAFT) - h, min(p[0] for p in HEAD))
    by0 = min(BLOCK["y"], min(p[1] for p in SHAFT) - h, min(p[1] for p in HEAD))
    bx1 = max(
        BLOCK["x"] + BLOCK["w"],
        max(p[0] for p in SHAFT) + h,
        max(p[0] for p in HEAD),
    )
    by1 = max(
        BLOCK["y"] + BLOCK["h"],
        max(p[1] for p in SHAFT) + h,
        max(p[1] for p in HEAD),
    )
    return (bx0, by0, bx1, by1)


SLOT_BBOX = symbol_bbox(STROKE)
assert SLOT_BBOX == (180.0, 180.0, 820.0, 820.0), SLOT_BBOX
assert (SLOT_W, SLOT_H) == (640, 640)


def symbol_shapes(
    block_fill: str, v_fill: str, stroke: int = STROKE, dx: float = 0.0, dy: float = 0.0
) -> str:
    (x1, y1), (x2, y2) = SHAFT
    (hx1, hy1), (hx2, hy2), (hx3, hy3) = HEAD
    return (
        f'<rect x="{fmt(BLOCK["x"] + dx)}" y="{fmt(BLOCK["y"] + dy)}" '
        f'width="{BLOCK["w"]}" height="{BLOCK["h"]}" rx="{BLOCK["rx"]}" '
        f'fill="{block_fill}"/>'
        f'<path d="M{fmt(x1 + dx)} {fmt(y1 + dy)} L{fmt(x2 + dx)} {fmt(y2 + dy)}" '
        f'fill="none" stroke="{v_fill}" stroke-width="{stroke}" '
        f'stroke-linecap="round" stroke-linejoin="round"/>'
        f'<path d="M{fmt(hx1 + dx)} {fmt(hy1 + dy)} L{fmt(hx2 + dx)} {fmt(hy2 + dy)} '
        f'L{fmt(hx3 + dx)} {fmt(hy3 + dy)} Z" fill="{v_fill}"/>'
    )


def translate_path(d: str, dx: float, dy: float) -> str:
    """Translate an absolute SVG path (M/L/H/V/Q/C/S/T/Z) without a transform."""
    tokens = re.findall(r"[A-Za-z]|-?\d+(?:\.\d+)?", d)
    out: list[str] = []
    i = 0
    while i < len(tokens):
        tok = tokens[i]
        out.append(tok)
        i += 1
        if tok.upper() == "Z":
            continue
        nums: list[float] = []
        while i < len(tokens) and not tokens[i].isalpha():
            nums.append(float(tokens[i]))
            i += 1
        if not tok.isupper():
            raise ValueError(f"relative path command not supported: {tok}")
        cmd = tok.upper()
        if cmd == "H":
            out.extend(f"{n + dx:.2f}" for n in nums)
        elif cmd == "V":
            out.extend(f"{n + dy:.2f}" for n in nums)
        elif cmd in ("M", "L", "T"):
            for j, num in enumerate(nums):
                out.append(f"{num + (dx if j % 2 == 0 else dy):.2f}")
        elif cmd in ("Q", "C", "S"):
            for j, num in enumerate(nums):
                out.append(f"{num + (dx if j % 2 == 0 else dy):.2f}")
        else:
            raise ValueError(f"unsupported path command {tok}")
    return " ".join(out)


def svg_doc(w: float, h: float, content: str, title: str) -> str:
    return (
        f'<svg xmlns="http://www.w3.org/2000/svg" width="{fmt(w)}" height="{fmt(h)}" '
        f'viewBox="0 0 {fmt(w)} {fmt(h)}" role="img" aria-label="{NAME}">'
        f"<title>{title}</title>{content}</svg>"
    )


# ---------------------------------------------------------------- wordmark

def load_wordmark() -> tuple[str, float, tuple[float, float, float, float]]:
    if not FONT_PATH.exists():
        raise SystemExit(f"wordmark font not found: {FONT_PATH}")
    font = TTFont(FONT_PATH)
    upm = font["head"].unitsPerEm
    cap = font["OS/2"].sCapHeight
    font_size = C * upm / cap
    scale = font_size / upm
    glyphs = font.getGlyphSet()

    raw = subprocess.check_output(
        [
            "hb-shape",
            f"--font-file={FONT_PATH}",
            f"--font-size={upm}",
            "--output-format=json",
            NAME,
        ],
        text=True,
    )
    shaped = json.loads(raw)

    def draw(dx: float = 0.0, dy: float = 0.0, collect: bool = False):
        x = 0.0
        paths: list[str] = []
        bounds = BoundsPen(glyphs)
        for item in shaped:
            gname = item["g"]
            tr = (scale, 0, 0, -scale, x * scale + dx, C + dy)
            pen = SVGPathPen(glyphs, ntos=lambda v: f"{v:.2f}")
            glyphs[gname].draw(TransformPen(pen, tr))
            if collect:
                paths.append(pen.getCommands())
            glyphs[gname].draw(TransformPen(bounds, tr))
            x += item["ax"]
        return paths, bounds.bounds

    _, b1 = draw()
    dx = -b1[0]
    paths, b2 = draw(dx=dx, collect=True)
    path = "".join(paths)
    return path, (b2[2] - b2[0]), b2


WORDMARK_PATH, WORDMARK_W, WORDMARK_BBOX = load_wordmark()


def wordmark_markup(fill: str, dx: float = 0.0, dy: float = 0.0) -> str:
    d = translate_path(WORDMARK_PATH, dx, dy) if (dx or dy) else WORDMARK_PATH
    return f'<path d="{d}" fill="{fill}"/>'


# ---------------------------------------------------------------- lockups

def symbol_slot_markup(scheme: dict, sx: float, sy: float) -> str:
    stroke = scheme.get("stroke", STROKE)
    bx0, by0, bx1, by1 = symbol_bbox(stroke)
    # Center the (optically revised) reverse symbol in the primary slot.
    ox = sx + (SLOT_W - (bx1 - bx0)) / 2.0
    oy = sy + (SLOT_H - (by1 - by0)) / 2.0
    return symbol_shapes(
        scheme["block"], scheme["v"], stroke, dx=ox - bx0, dy=oy - by0
    )


def horizontal_layout() -> dict:
    w_total = ceil20(SLOT_W + G + WORDMARK_W)
    h_total = ceil20(max(SLOT_H, C))
    return dict(
        w=w_total,
        h=h_total,
        sx=(w_total - (SLOT_W + G + WORDMARK_W)) / 2.0,
        sy=(h_total - SLOT_H) / 2.0,
        wx=None,
        wy=None,
    )


def stacked_layout() -> dict:
    w_total = ceil20(max(SLOT_W, WORDMARK_W))
    content_h = SLOT_H + GS + C
    h_total = ceil20(content_h)
    sx = (w_total - SLOT_W) / 2.0
    sy = (h_total - content_h) / 2.0
    return dict(w=w_total, h=h_total, sx=sx, sy=sy, wx=None, wy=None)


def build_lockup(lockup: str, scheme: dict) -> str:
    lay = horizontal_layout() if lockup == "horizontal" else stacked_layout()
    if lockup == "horizontal":
        wx = lay["sx"] + SLOT_W + G
        wy = lay["sy"] + SLOT_H / 2.0 - 2.0 - C / 2.0
    else:
        wx = (lay["w"] - WORDMARK_W) / 2.0
        wy = lay["sy"] + SLOT_H + GS
    content = symbol_slot_markup(scheme, lay["sx"], lay["sy"]) + wordmark_markup(
        scheme["word"], wx, wy
    )
    return svg_doc(lay["w"], lay["h"], content, f"{NAME} — {lockup} — {scheme['id']}")


SCHEMES = {
    "primary-color": dict(
        id="primary-color", block=PRIMARY, v=INK, word=INK, stroke=STROKE
    ),
    "mono-black": dict(id="mono-black", block=INK, v=INK, word=INK, stroke=STROKE),
    "reverse-white": dict(
        id="reverse-white", block=PAPER, v=PAPER, word=PAPER, stroke=REVERSE_STROKE
    ),
}


def build_symbol(scheme: dict) -> str:
    return svg_doc(
        1000,
        1000,
        symbol_shapes(scheme["block"], scheme["v"], scheme.get("stroke", STROKE)),
        f"{NAME} — symbol — {scheme['id']}",
    )


# ---------------------------------------------------------------- raster

def write_svg(path: Path, text: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8")


def render_svg(svg_text: str, out: Path, width: int, height: int | None = None) -> None:
    out.parent.mkdir(parents=True, exist_ok=True)
    cairosvg.svg2png(
        bytestring=svg_text.encode("utf-8"),
        write_to=str(out),
        output_width=width,
        output_height=height if height is not None else width,
    )


def px_colors(scheme: dict) -> tuple[tuple[int, int, int, int], tuple[int, int, int, int]]:
    def rgba(h: str):
        h = h.lstrip("#")
        return (int(h[0:2], 16), int(h[2:4], 16), int(h[4:6], 16), 255)

    return rgba(scheme["block"]), rgba(scheme["v"])


def pixel_symbol(size: int, scheme: dict) -> Image.Image:
    """Hand-drawn pixel-grid symbol; never a downscale of the master."""
    img = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    block_col, v_col = px_colors(scheme)
    if size == 16 and scheme["id"] == "primary-color":
        # 16px rule: one colour, one silhouette, one recognition feature.
        block_col = v_col = (*tuple(int(PRIMARY[i : i + 2], 16) for i in (1, 3, 5)), 255)
    if size == 16:
        d.rounded_rectangle((1, 6, 10, 15), radius=1, fill=block_col)
        d.line([(10, 6), (15, 1)], fill=v_col, width=2)
        d.line([(15, 1), (10, 1)], fill=v_col, width=2)
        d.line([(15, 1), (15, 6)], fill=v_col, width=2)
    elif size == 24:
        d.rounded_rectangle((2, 9, 16, 23), radius=2, fill=block_col)
        d.line([(16, 9), (22, 3)], fill=v_col, width=2)
        d.line([(22, 3), (16, 3)], fill=v_col, width=2)
        d.line([(22, 3), (22, 9)], fill=v_col, width=2)
    elif size == 32:
        d.rounded_rectangle((1, 12, 20, 31), radius=2, fill=block_col)
        d.line([(20, 12), (28, 4)], fill=v_col, width=3)
        d.line([(28, 4), (20, 4)], fill=v_col, width=3)
        d.line([(28, 4), (28, 12)], fill=v_col, width=3)
    else:
        raise ValueError(size)
    return img


def appicon_svg(size: int, background: str, foreground: str, paper_block: bool) -> str:
    # Content is centered and kept inside the 80% safe circle for maskable use.
    diag = math.hypot(SLOT_W, SLOT_H)
    scale = (0.8 * size) / diag
    w = SLOT_W * scale
    h = SLOT_H * scale
    x = (size - w) / 2.0
    y = (size - h) / 2.0
    block = PRIMARY if paper_block else foreground
    v = INK if paper_block else foreground
    inner = symbol_shapes(block, v, STROKE)
    content = (
        f'<rect width="{size}" height="{size}" fill="{background}"/>'
        f'<g transform="translate({fmt(x)} {fmt(y)}) scale({scale:.5f}) '
        f'translate({fmt(-SLOT_BBOX[0])} {fmt(-SLOT_BBOX[1])})">{inner}</g>'
    )
    return svg_doc(size, size, content, f"{NAME} — app icon")


def write_ico(path: Path, images: list[Image.Image]) -> None:
    """Write a multi-image ICO with PNG-compressed entries (16/32/48)."""
    blobs = []
    for im in images:
        buf = Path("/tmp/_ico_tmp.png")
        im.save(buf, format="PNG")
        blobs.append((im.size[0], im.size[1], buf.read_bytes()))
        buf.unlink()
    header = struct_pack("<HHH", 0, 1, len(blobs))
    offset = 6 + 16 * len(blobs)
    directory = b""
    data = b""
    for w, h, blob in blobs:
        directory += struct_pack(
            "<BBBBHHII", w % 256, h % 256, 0, 0, 1, 32, len(blob), offset
        )
        data += blob
        offset += len(blob)
    path.write_bytes(header + directory + data)


def struct_pack(fmt: str, *args) -> bytes:
    import struct

    return struct.pack(fmt, *args)


# ---------------------------------------------------------------- main

def main() -> None:
    dirs = {k: ROOT / k for k in ("master", "svg", "png", "favicon", "print")}
    for d in dirs.values():
        d.mkdir(parents=True, exist_ok=True)

    master_symbol = build_symbol(SCHEMES["primary-color"])
    master_horizontal = build_lockup("horizontal", SCHEMES["primary-color"])
    master_stacked = build_lockup("stacked", SCHEMES["primary-color"])
    write_svg(dirs["master"] / f"{PRODUCT}-symbol-master.svg", master_symbol)
    write_svg(dirs["master"] / f"{PRODUCT}-horizontal-master.svg", master_horizontal)
    write_svg(dirs["master"] / f"{PRODUCT}-stacked-master.svg", master_stacked)

    for variant, scheme in SCHEMES.items():
        symbol_svg = build_symbol(scheme)
        horizontal_svg = build_lockup("horizontal", scheme)
        stacked_svg = build_lockup("stacked", scheme)
        write_svg(dirs["svg"] / f"{PRODUCT}-symbol-{variant}.svg", symbol_svg)
        write_svg(dirs["svg"] / f"{PRODUCT}-horizontal-{variant}.svg", horizontal_svg)
        write_svg(dirs["svg"] / f"{PRODUCT}-stacked-{variant}.svg", stacked_svg)

        # Symbol rasters.
        for size in (16, 24, 32):
            if variant == "primary-color":
                pixel_symbol(size, scheme).save(
                    dirs["png"] / f"{PRODUCT}-symbol-{variant}-{size}.png"
                )
            else:
                raw = pixel_symbol(size, scheme)
                raw.save(dirs["png"] / f"{PRODUCT}-symbol-{variant}-{size}.png")
        for size in (48, 64, 128, 256, 512, 1024):
            render_svg(symbol_svg, dirs["png"] / f"{PRODUCT}-symbol-{variant}-{size}.png", size)

        # Horizontal rasters (width-driven).
        hw, hh = horizontal_layout()["w"], horizontal_layout()["h"]
        for size in (96, 160, 320, 640, 1280):
            render_svg(
                horizontal_svg,
                dirs["png"] / f"{PRODUCT}-horizontal-{variant}-{size}.png",
                size,
                round(size * hh / hw),
            )
        # Stacked rasters (width-driven).
        sw, sh = stacked_layout()["w"], stacked_layout()["h"]
        for size in (64, 96, 192, 384, 768):
            render_svg(
                stacked_svg,
                dirs["png"] / f"{PRODUCT}-stacked-{variant}-{size}.png",
                size,
                round(size * sh / sw),
            )

    # favicon: 16/32 pixel-adapted, 48 master, PNG-compressed ICO.
    ico_images = [
        pixel_symbol(16, SCHEMES["primary-color"]),
        pixel_symbol(32, SCHEMES["primary-color"]),
        Image.open(dirs["png"] / f"{PRODUCT}-symbol-primary-color-48.png").convert("RGBA"),
    ]
    write_ico(dirs["favicon"] / "favicon.ico", ico_images)
    render_svg(
        appicon_svg(180, PAPER, PAPER, paper_block=True),
        dirs["favicon"] / f"{PRODUCT}-appicon-180.png",
        180,
    )
    for size in (192, 512):
        render_svg(
            appicon_svg(size, PRIMARY, PAPER, paper_block=False),
            dirs["favicon"] / f"{PRODUCT}-maskable-{size}.png",
            size,
        )

    # print: vector PDF + EPS, CMYK conversion through Ghostscript.
    pdf_h = dirs["print"] / f"{PRODUCT}-horizontal-primary-color.pdf"
    pdf_s = dirs["print"] / f"{PRODUCT}-symbol-primary-color.pdf"
    cairosvg.svg2pdf(bytestring=master_horizontal.encode(), write_to=str(pdf_h))
    cairosvg.svg2pdf(bytestring=master_symbol.encode(), write_to=str(pdf_s))
    gs_base = ["gs", "-q", "-dNOPAUSE", "-dBATCH", "-dSAFER"]
    for pdf in (pdf_h, pdf_s):
        tmp = pdf.with_suffix(".tmp.pdf")
        subprocess.run(
            gs_base
            + [
                "-sDEVICE=pdfwrite",
                "-sColorConversionStrategy=CMYK",
                "-sProcessColorModel=DeviceCMYK",
                f"-sOutputFile={tmp}",
                str(pdf),
            ],
            check=True,
        )
        tmp.replace(pdf)
    subprocess.run(
        gs_base
        + [
            "-sDEVICE=eps2write",
            f"-sOutputFile={dirs['print'] / f'{PRODUCT}-symbol-primary-color.eps'}",
            str(pdf_s),
        ],
        check=True,
    )

    # manifest
    files = []
    for d in (dirs["svg"], dirs["png"], dirs["favicon"], dirs["print"]):
        for p in sorted(d.iterdir()):
            if not p.is_file():
                continue
            rel = p.relative_to(ROOT).as_posix()
            if p.suffix == ".svg":
                m = re.match(
                    rf"^{re.escape(PRODUCT)}-(horizontal|stacked|symbol)-(primary|mono|reverse)-(color|black|white)\.svg$",
                    p.name,
                )
                lockup, variant = m.group(1), f"{m.group(2)}-{m.group(3)}"
                size = None
                kind = "svg"
            elif p.suffix == ".png":
                m = re.match(
                    rf"^{re.escape(PRODUCT)}-(horizontal|stacked|symbol)-(primary|mono|reverse)-(color|black|white)-(\d+)\.png$",
                    p.name,
                )
                if m:
                    lockup, variant, size = m.group(1), f"{m.group(2)}-{m.group(3)}", int(m.group(4))
                    kind = "png"
                else:
                    lockup, variant, size, kind = "symbol", "primary-color", int(re.search(r"(\d+)", p.stem).group(1)), "png"
            elif p.name == "favicon.ico":
                lockup, variant, size, kind = "symbol", "primary-color", 16, "ico"
            elif p.suffix in (".pdf", ".eps"):
                lockup = "horizontal" if "horizontal" in p.name else "symbol"
                variant, size, kind = "primary-color", None, p.suffix[1:]
            else:
                continue
            files.append(
                {
                    "path": rel,
                    "type": kind,
                    "lockup": lockup,
                    "variant": variant,
                    **({"size": size} if size else {}),
                    "sha256": hashlib.sha256(p.read_bytes()).hexdigest(),
                }
            )

    manifest = {
        "id": PRODUCT,
        "name": NAME,
        "version": VERSION,
        "updated": UPDATED,
        "canonicalPath": "HA/matchcore/SamuelClient/brand",
        "canvas": 1000,
        "grid": 20,
        "liveArea": 800,
        "keyline": "square",
        "stroke": STROKE,
        "cornerRadius": BLOCK["rx"],
        "symbol": {"height": SLOT_H, "width": SLOT_W},
        "wordmark": {"capHeight": C, "tracking": 0.0, "outlined": True},
        "ratio": {"symbolToCap": round(SLOT_H / C, 3), "gap": round(G / C, 3)},
        "clearSpace": {"unit": "capHeight", "value": 1.0, "minPx": 4},
        "minSize": {
            "horizontal": 160,
            "horizontalSmall": 96,
            "stacked": 64,
            "symbol": 24,
            "favicon": 16,
        },
        "colors": {"primary": PRIMARY, "ink": INK, "paper": PAPER, "accent": None},
        "variants": ["primary-color", "mono-black", "reverse-white"],
        "files": files,
        "deprecated": False,
        "owners": {
            "product": NAME,
            "design": "SamuelClient brand session",
            "brand": "approved",
            "legal": "pending",
        },
        "approvals": [
            {"date": UPDATED, "role": "design", "result": "self-checked"},
            {
                "date": UPDATED,
                "role": "brand",
                "result": "approved",
                "notes": "Primary #D9480F retained; no Samuel umbrella brand (SamuelPortal and SamuelClient are separate families)",
            },
            {
                "date": UPDATED,
                "role": "product",
                "result": "pending",
                "notes": "Name follows repository canonical; tagline lockup not delivered",
            },
            {
                "date": UPDATED,
                "role": "legal",
                "result": "pending",
                "notes": "Trademark search not performed (V23)",
            },
        ],
    }
    (ROOT / f"{PRODUCT}-manifest.json").write_text(
        json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )

    print(f"wordmark W={WORDMARK_W:.2f} C={C} W/C={WORDMARK_W / C:.3f}")
    print(
        f"horizontal {horizontal_layout()['w']}x{horizontal_layout()['h']}  "
        f"stacked {stacked_layout()['w']}x{stacked_layout()['h']}"
    )
    print(f"files: {len(files)}")


if __name__ == "__main__":
    main()
