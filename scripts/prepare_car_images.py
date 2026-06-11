#!/usr/bin/env python3
"""Prepare car hero images for the evcc-cos web dashboard.

Raw source images (any format Pillow can read: png, jpg, webp, avif, …) are
read from a source directory, the background is removed, and the result is
composited onto a fixed transparent canvas with consistent padding so every
car renders at the same size in the dashboard hero — no layout shift when the
user switches cars in Settings.

Processing is incremental: an output is only regenerated when its source is
newer (or the output is missing), so re-running is cheap.

Usage:
    prepare_car_images.py [--src DIR] [--out DIR] [--force]

Defaults match the repo layout:
    --src assets/car
    --out server/routes/webui
"""

from __future__ import annotations

import argparse
import os
import sys

# Canonical hero canvas. Matches the original audiq6 asset (16:9) so all
# car images share identical dimensions.
CANVAS_W = 2000
CANVAS_H = 1125

# Fractional content box the car is fitted into and centered on. Mirrors the
# padding of the reference audiq6 image (~10% sides, ~24% top/bottom).
PAD_X = 0.10
PAD_TOP = 0.245
PAD_BOTTOM = 0.238

# Source extensions to consider.
EXTS = (".png", ".jpg", ".jpeg", ".webp", ".avif", ".bmp", ".tiff")


def log(msg: str) -> None:
    print(f"[prepare-images] {msg}")


def process_one(remove, new_session, Image, session, src_path: str, out_path: str) -> None:
    from PIL import Image as _Image  # noqa: F401  (ensure plugin import side effects)

    src = Image.open(src_path).convert("RGBA")
    # Downscale very large sources before matting for speed; keep quality.
    src.thumbnail((1600, 1600), Image.LANCZOS)

    cut = remove(
        src,
        session=session,
        alpha_matting=True,
        alpha_matting_foreground_threshold=240,
        alpha_matting_background_threshold=10,
        alpha_matting_erode_size=5,
    )
    bbox = cut.getbbox()
    if bbox is None:
        raise ValueError("background removal produced an empty image")
    cut = cut.crop(bbox)
    cw, ch = cut.size

    # Target content box (in pixels) on the canonical canvas.
    box_w = CANVAS_W * (1.0 - 2 * PAD_X)
    box_h = CANVAS_H * (1.0 - PAD_TOP - PAD_BOTTOM)
    cx = CANVAS_W * 0.5
    cy = CANVAS_H * (PAD_TOP + (1.0 - PAD_TOP - PAD_BOTTOM) / 2.0)

    scale = min(box_w / cw, box_h / ch)
    nw, nh = max(1, round(cw * scale)), max(1, round(ch * scale))
    cut = cut.resize((nw, nh), Image.LANCZOS)

    canvas = Image.new("RGBA", (CANVAS_W, CANVAS_H), (0, 0, 0, 0))
    canvas.alpha_composite(cut, (round(cx - nw / 2), round(cy - nh / 2)))
    canvas.save(out_path)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--src", default="assets/car", help="source image directory")
    parser.add_argument("--out", default="server/routes/webui", help="output directory")
    parser.add_argument("--force", action="store_true", help="reprocess even if up to date")
    args = parser.parse_args()

    if not os.path.isdir(args.src):
        log(f"source dir {args.src!r} not found; nothing to do")
        return 0

    sources = [
        f for f in sorted(os.listdir(args.src))
        if f.lower().endswith(EXTS)
    ]
    if not sources:
        log(f"no source images in {args.src!r}; nothing to do")
        return 0

    # Determine work first so we only import the heavy ML deps if needed.
    jobs: list[tuple[str, str]] = []
    for name in sources:
        src_path = os.path.join(args.src, name)
        stem = os.path.splitext(name)[0]
        out_path = os.path.join(args.out, f"{stem}.png")
        if args.force or not os.path.exists(out_path) or (
            os.path.getmtime(src_path) > os.path.getmtime(out_path)
        ):
            jobs.append((src_path, out_path))
        else:
            log(f"up to date: {out_path}")

    if not jobs:
        log("all images up to date")
        return 0

    try:
        from PIL import Image
        from rembg import remove, new_session
    except ImportError as exc:  # pragma: no cover - dependency guard
        log(f"missing dependency: {exc}. Run `make images` (installs into .venv).")
        return 1

    os.makedirs(args.out, exist_ok=True)
    session = new_session("isnet-general-use")
    for src_path, out_path in jobs:
        log(f"processing {src_path} -> {out_path}")
        process_one(remove, new_session, Image, session, src_path, out_path)
    log(f"done ({len(jobs)} image(s))")
    return 0


if __name__ == "__main__":
    sys.exit(main())
