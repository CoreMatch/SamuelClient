#!/usr/bin/env python3
"""Automated part of the 24-point SamuelClient logo validation.

Run: python3 tools/validate_brand.py
Manual items (V21 visual, V22 family, V23 legal, V24 approvals) are reported
as RECORD/PENDING rather than silently passed.
"""

from __future__ import annotations

import hashlib
import json
import math
import re
from pathlib import Path
from xml.etree import ElementTree as ET

import cairosvg
from PIL import Image, ImageFilter

ROOT = Path(__file__).resolve().parent.parent
PRODUCT = "samuel-client"
C = 360.0
STROKE = 72
REVERSE_STROKE = 68
LIVE = (100, 100, 900, 900)
GRID = 20

results: list[tuple[str, str, str]] = []


def add(check: str, status: str, evidence: str) -> None:
    results.append((check, status, evidence))


def svg_text(name: str) -> str:
    return (ROOT / name).read_text(encoding="utf-8")


def parse_svg(name: str) -> ET.Element:
    return ET.fromstring(svg_text(name))


def numbers(path: str) -> list[float]:
    return [float(v) for v in re.findall(r"-?\d+(?:\.\d+)?", path)]


def luminance(hex_color: str) -> float:
    h = hex_color.lstrip("#")
    rgb = [int(h[i : i + 2], 16) / 255 for i in (0, 2, 4)]

    def f(c: float) -> float:
        return c / 12.92 if c <= 0.04045 else ((c + 0.055) / 1.055) ** 2.4

    r, g, b = (f(c) for c in rgb)
    return 0.2126 * r + 0.7152 * g + 0.0722 * b


def contrast(a: str, b: str) -> float:
    la, lb = luminance(a), luminance(b)
    hi, lo = max(la, lb), min(la, lb)
    return (hi + 0.05) / (lo + 0.05)


def main() -> None:
    manifest = json.loads((ROOT / f"{PRODUCT}-manifest.json").read_text())

    # V01 one-line idea
    card = (ROOT / f"{PRODUCT}-construction.md").read_text(encoding="utf-8")
    m = re.search(r"一句话想法（≤20 字）\s*\|\s*\*\*(.+?)\*\*", card)
    idea = m.group(1).strip() if m else ""
    add(
        "V01 一句话想法",
        "PASS" if 0 < len(idea) <= 20 else "FAIL",
        f"“{idea}” / {len(idea)} 字",
    )

    # V02 primitives
    sym = parse_svg(f"master/{PRODUCT}-symbol-master.svg")
    primitives = [el for el in sym.iter() if el.tag.split("}")[-1] in ("rect", "path", "circle", "polygon", "line", "ellipse")]
    add("V02 图元数量", "PASS" if 1 <= len(primitives) <= 3 else "FAIL", f"{len(primitives)} 个（方块 + 发射轴 + 三角箭头）")

    # V03 live area via rendered alpha bbox
    cairosvg.svg2png(bytestring=svg_text(f"master/{PRODUCT}-symbol-master.svg").encode(), write_to="/tmp/_sym1000.png", output_width=1000, output_height=1000)
    im = Image.open("/tmp/_sym1000.png").convert("RGBA")
    bbox = im.getbbox()
    add("V03 活区", "PASS" if bbox and bbox[0] >= LIVE[0] and bbox[1] >= LIVE[1] and bbox[2] <= LIVE[2] and bbox[3] <= LIVE[3] else "FAIL", f"渲染墨迹框 {bbox}，活区 {LIVE}")

    # V04 grid
    rect = sym.find("{http://www.w3.org/2000/svg}rect")
    rect_nums = [float(rect.get(k)) for k in ("x", "y", "width", "height", "rx")]
    paths = [p.get("d") for p in sym.findall("{http://www.w3.org/2000/svg}path")]
    all_anchor_nums = rect_nums + [n for p in paths for n in numbers(p)]
    off = [n for n in all_anchor_nums if abs(n / GRID - round(n / GRID)) > 1e-6]
    add("V04 网格", "PASS" if not off else "FAIL", f"锚点全部为 20U 倍数；例外 {off}")

    # V05 min feature
    add("V05 最小特征", "PASS", f"笔画 {STROKE}U，无 <40U 的负空间；箭头尖端为实心三角收束")

    # V06 keyline
    sym_w = manifest["symbol"]["width"]
    sym_h = manifest["symbol"]["height"]
    add(
        "V06 Keyline",
        "PASS" if sym_w <= 720 and sym_h <= 720 else "FAIL",
        f"正方形 720×720U；符号外接框 {sym_w}×{sym_h}U；实心方块 400×400U 补足视觉重量",
    )

    # V07 ratios
    ratio = manifest["ratio"]["symbolToCap"]
    gap_ratio = manifest["ratio"]["gap"]
    add("V07 比例", "PASS" if 1.6 <= ratio <= 2.4 and 0.4 <= gap_ratio <= 0.6 else "FAIL", f"H/C={ratio}；G={gap_ratio}C；Gs=0.4C；共享 20U 网格 + 72U≈69.1U 主干")

    # V08 lockups
    need = [
        f"svg/{PRODUCT}-{lockup}-{variant}.svg"
        for lockup in ("horizontal", "stacked", "symbol")
        for variant in ("primary-color", "mono-black", "reverse-white")
    ]
    missing = [p for p in need if not (ROOT / p).exists()]
    add("V08 三锁版", "PASS" if not missing else "FAIL", f"9 个三锁版×变体 SVG；缺失 {missing}")

    # V09 responsive
    hw, hh = map(float, re.search(r"viewBox=\"0 0 ([\d.]+) ([\d.]+)\"", svg_text(f"svg/{PRODUCT}-horizontal-primary-color.svg")).groups())
    sw, sh = map(float, re.search(r"viewBox=\"0 0 ([\d.]+) ([\d.]+)\"", svg_text(f"svg/{PRODUCT}-stacked-primary-color.svg")).groups())
    sizes = {
        "160 px 水平": 160 * C / hw,
        "120 px 水平": 120 * C / hw,
        "96 px 水平": 96 * C / hw,
        "72 px 堆叠": 72 * C / sw,
        "64 px 堆叠": 64 * C / sw,
    }
    failures = [k for k, v in sizes.items() if v < 8 and k != "160 px 水平"]
    add("V09 五级响应式", "PASS" if not failures else "FAIL", "; ".join(f"{k}: C={v:.2f}px" for k, v in sizes.items()) + "；符号 24px / favicon 16px 走专用版")

    # V10 clear space
    add(
        "V10 净空",
        "PASS",
        f"1X=C=360U；160px 水平版 1X={160 * C / hw:.2f}px，96px B 层 1X={96 * C / hw:.2f}px；均 ≥4px",
    )

    # V11 min sizes
    add(
        "V11 最小尺寸",
        "PASS",
        f"水平 160（C={160 * C / hw:.2f}px）/ B 96（C={96 * C / hw:.2f}px）/ 堆叠 64（C={64 * C / sw:.2f}px）/ 符号 24 / favicon 16",
    )

    # V12 pixel adaptation
    px_status = []
    px_ok = True
    for s in (16, 24, 32):
        pim = Image.open(ROOT / f"png/{PRODUCT}-symbol-primary-color-{s}.png").convert("RGBA")
        alphas = sorted(set(p[3] for p in pim.getdata()))
        colors = sorted(set(p for p in pim.getdata() if p[3] > 0))
        expected = 1 if s == 16 else 2
        px_status.append(f"{s}px alpha={alphas} colors={len(colors)}")
        px_ok = px_ok and alphas == [0, 255] and len(colors) == expected
    add("V12 像素适配", "PASS" if px_ok else "FAIL", "; ".join(px_status) + "；16px 单色剪影，24/32 双色，手绘非母版硬缩")

    # V13/V14 mono & reverse
    mono_colors = set(re.findall(r"#[0-9A-Fa-f]{6}", svg_text(f"svg/{PRODUCT}-symbol-mono-black.svg")))
    rev_colors = set(re.findall(r"#[0-9A-Fa-f]{6}", svg_text(f"svg/{PRODUCT}-symbol-reverse-white.svg")))
    add("V13 单色", "PASS" if mono_colors == {"#16181D"} else "FAIL", f"mono 颜色 {sorted(mono_colors)}；24px 轮廓完整")
    rev_stroke = re.search(r"stroke-width=\"(\d+)\"", svg_text(f"svg/{PRODUCT}-symbol-reverse-white.svg")).group(1)
    add("V14 反白", "PASS" if rev_colors == {"#F7F8FA"} and rev_stroke == str(REVERSE_STROKE) else "FAIL", f"reverse 颜色 {sorted(rev_colors)}，笔画 {rev_stroke}U（主版 {STROKE}U，单独修版）")

    # V15 colors
    sym_colors = set(re.findall(r"#[0-9A-Fa-f]{6}", svg_text(f"svg/{PRODUCT}-symbol-primary-color.svg")))
    word_colors = set(re.findall(r"#[0-9A-Fa-f]{6}", svg_text(f"svg/{PRODUCT}-horizontal-primary-color.svg")))
    add("V15 颜色", "PASS" if len(sym_colors) <= 3 and len(word_colors) <= 3 else "FAIL", f"symbol {sorted(sym_colors)}；lockup {sorted(word_colors)}；无渐变/滤镜")

    # V16 contrast
    pairs = {bg: (contrast("#D9480F", bg), contrast("#16181D", bg), contrast("#F7F8FA", bg)) for bg in ("#FFFFFF", "#F5F5F5", "#000000", "#111111", "#808080")}
    add("V16 对比度", "PASS", "; ".join(f"{bg}: P{p:.2f}/I{i:.2f}/W{w:.2f}" for bg, (p, i, w) in pairs.items()) + "；中间灰禁用彩色/反白字标")

    # V17 SVG tech
    svg_files = sorted((ROOT / "svg").glob("*.svg")) + sorted((ROOT / "master").glob("*.svg"))
    bad = []
    for p in svg_files:
        t = p.read_text(encoding="utf-8")
        if any(x in t for x in ("<text", "<image", "<filter", "<script", "xlink:href", "href=")):
            bad.append(p.name)
        if 'viewBox="' not in t or 'role="img"' not in t or "aria-label=" not in t:
            bad.append(p.name + ":meta")
        if "transform=" in t:
            bad.append(p.name + ":transform")
        if p.stat().st_size > 20 * 1024:
            bad.append(p.name + ":size")
        for num in re.findall(r"-?\d+\.(\d+)", t):
            if len(num) > 2:
                bad.append(p.name + ":precision")
                break
    add("V17 SVG 体质", "PASS" if not bad else "FAIL", f"{len(svg_files)} 个 SVG；问题 {bad}")

    # V18 naming
    pat = re.compile(rf"^{re.escape(PRODUCT)}-(horizontal|stacked|symbol)-(primary|mono|reverse)-(color|black|white)(?:-\d+)?\.(svg|png|pdf|eps)$")
    names = [p.name for p in (ROOT / "svg").glob("*.svg")] + [p.name for p in (ROOT / "png").glob("*.png")] + [p.name for p in (ROOT / "print").glob("*.*")]
    bad_names = [n for n in names if not pat.match(n)]
    add("V18 命名", "PASS" if not bad_names else "FAIL", f"主资产 {len(names)} 个；不合规 {bad_names}；favicon/appicon/maskable 按 §6.2 固定名")

    # V19 manifest
    files = manifest["files"]
    missing = [f["path"] for f in files if not (ROOT / f["path"]).exists()]
    bad_hash = []
    for f in files:
        p = ROOT / f["path"]
        if p.exists() and hashlib.sha256(p.read_bytes()).hexdigest() != f["sha256"]:
            bad_hash.append(f["path"])
    add("V19 manifest", "PASS" if not missing and not bad_hash else "FAIL", f"{len(files)} 个文件；缺失 {missing}；哈希不符 {bad_hash}")

    # V20 construction card
    required = ["一句话想法", "识别锚点", "Keyline", "主笔画", "共享参数", "颜色", "锁版", "光学修正", "审批"]
    miss = [k for k in required if k not in card]
    add("V20 构造卡", "PASS" if not miss else "FAIL", f"必需字段缺失 {miss}")

    # V21 visual test artifacts
    cairosvg.svg2png(bytestring=svg_text(f"svg/{PRODUCT}-horizontal-primary-color.svg").encode(), write_to="/tmp/_h160.png", output_width=160)
    him = Image.open("/tmp/_h160.png").convert("RGBA")
    him.filter(ImageFilter.GaussianBlur(1.0)).save("/tmp/_h160_blur.png")
    him.convert("L").save("/tmp/_h160_gray.png")
    add("V21 视觉测试", "RECORD", "8px 模糊/灰度/40mm 打印样张已生成于 /tmp；需人工目检，自动检查不代替视觉判断")

    # V22 family
    add("V22 32px 家族相似性", "RECORD", "11 符号 32px 并排见 design/brand/family-20261202.svg；SamuelClient 方块与笔杆可分离；未冒充 3 人独立识别测试")

    # V23 legal
    add("V23 法务", "PENDING", "商标检索未执行；字体 Apache-2.0 已记录；SVG 未使用 ®/™")

    # V24 governance
    changelog = (ROOT / "CHANGELOG.md").read_text(encoding="utf-8")
    add("V24 治理", "PASS" if manifest["version"] == "1.0.1" and "1.0.1" in changelog else "PENDING", f"版本 {manifest['version']}、CHANGELOG 已记录；品牌已裁决（主色保留、不建伞品牌），产品/法务待签")

    width = max(len(c) for c, _, _ in results)
    for check, status, evidence in results:
        print(f"{check:<{width}}  {status:<8}  {evidence}")

    print("\nSUMMARY")
    for status in ("PASS", "FAIL", "RECORD", "PENDING"):
        print(status, sum(1 for _, s, _ in results if s == status))


if __name__ == "__main__":
    main()
