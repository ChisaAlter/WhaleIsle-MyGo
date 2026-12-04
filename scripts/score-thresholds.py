#!/usr/bin/env python3
"""Tolerance-based scoring for one acceptance pair.

The contract's threshold 0 counts a 1/255 base difference, which a composition
placeholder can produce even when every control is right. This report therefore
scores the same pair several ways and labels what each proves:

  delta>0    exact bytes (the contract's literal threshold)
  delta>8    ignores a uniform base/wash offset up to 8 levels, so a 9-level base
             delta (MyGo 21,21,23 vs native 12,12,12) falls under it and the
             remaining mismatches are text ink, antialiasing and layout edges
  delta>16   only strong disagreements: wrong glyphs, wrong surfaces, displacement
  wash-mask  acceptance-diff.py --mask-mode auto|both (low-frequency wash removed)
             Auto-discovery (when --wash is omitted) prefers a schema_version==2
             diff-wash.json over diff-wash.v2.json, falling back to
             diff-wash.v2.json when diff-wash.json is absent or legacy non-v2
             (and failing closed if legacy diff-wash.json appears alone).
             When a wash report is present, requires ok is True, mask_mode in
             ("auto", "both"), positive integer dimensions matching (w, h),
             pixels_total == w * h, valid non-bool integer counts
             (0 <= masked <= total and 0 <= mismatch <= unmasked_mismatch <= total),
             finite ratios in [0.0, 1.0] within 1e-5 of count / total,
             non-negative integer threshold if present, and exact pair_sha256
             matching baseline.png and actual.png. Raising ValueError otherwise.
             schema_version=2 maps post-mask remaining mismatch (`mismatch_pixels`
             / `mismatch_ratio`) to `post_mask_mismatch_pixels` /
             `post_mask_mismatch_ratio`, and raw pre-mask mismatch
             (`unmasked_mismatch_pixels` / `unmasked_mismatch_ratio`) to
             `pre_mask_mismatch_pixels` / `pre_mask_mismatch_ratio`.

Per-region numbers are reported for every mode plus the mean absolute delta.

Usage: python scripts/score-thresholds.py <row-dir> [--out score-tolerance.json] [--wash diff-wash.json]
"""

from __future__ import annotations

import hashlib
import io
import json
import math
import pathlib
import sys
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from PIL import Image

REGIONS_DIP = {
    "sidebar": (0, 0, 285, 860),
    "header": (285, 0, 1440, 60),
    "hero": (285, 60, 1440, 400),
    "composer": (285, 400, 1440, 620),
    "footer": (0, 800, 285, 860),
}
SCALE = 1.5
THRESHOLDS = (0, 8, 16)


def _is_int(v: object) -> bool:
    return isinstance(v, int) and not isinstance(v, bool)


def _is_finite_number(v: object) -> bool:
    return isinstance(v, (int, float)) and not isinstance(v, bool) and math.isfinite(float(v))


def _is_sha256_hex(v: object) -> bool:
    return isinstance(v, str) and len(v) == 64 and all(c in "0123456789abcdefABCDEF" for c in v)


def load_image_and_sha256(path: pathlib.Path) -> tuple[Image.Image, str]:
    from PIL import Image

    raw = path.read_bytes()
    digest = hashlib.sha256(raw).hexdigest()
    with Image.open(io.BytesIO(raw)) as img:
        rgb = img.convert("RGB")
    return rgb, digest


def parse_wash_report(
    wash: dict,
    expected_size: tuple[int, int],
    expected_pair_sha256: dict[str, str],
) -> dict:
    if not isinstance(wash, dict):
        raise ValueError("diff-wash.json payload must be a JSON object")
    if wash.get("ok") is not True:
        raise ValueError(f"diff-wash.json ok must be True, got {wash.get('ok')!r}")
    if not _is_int(wash.get("schema_version")) or wash.get("schema_version") != 2:
        raise ValueError(
            f"diff-wash.json unsupported or missing schema_version: {wash.get('schema_version')!r}; expected 2"
        )
    if (
        not isinstance(expected_pair_sha256, dict)
        or not _is_sha256_hex(expected_pair_sha256.get("baseline"))
        or not _is_sha256_hex(expected_pair_sha256.get("actual"))
    ):
        raise ValueError("expected_pair_sha256 must contain 64-char hex 'baseline' and 'actual' digests")
    if (
        not isinstance(expected_size, tuple)
        or len(expected_size) != 2
        or not _is_int(expected_size[0])
        or not _is_int(expected_size[1])
        or expected_size[0] <= 0
        or expected_size[1] <= 0
    ):
        raise ValueError(f"invalid expected_size: {expected_size!r}")
    mask_mode = wash.get("mask_mode")
    if mask_mode not in ("auto", "both"):
        raise ValueError(
            f"diff-wash.json unsupported or missing mask_mode: {mask_mode!r}; expected 'auto' or 'both'"
        )
    if "size" in wash and wash["size"] is not None:
        wash_size = wash["size"]
        if not isinstance(wash_size, dict) or not _is_int(wash_size.get("w")) or not _is_int(wash_size.get("h")):
            raise ValueError(f"diff-wash.json invalid size field: {wash_size!r}")
        parsed_size = (wash_size["w"], wash_size["h"])
    elif _is_int(wash.get("width")) and _is_int(wash.get("height")):
        parsed_size = (wash["width"], wash["height"])
    else:
        raise ValueError(
            "diff-wash.json missing complete integer dimensions (size.w/size.h or width/height)"
        )
    if parsed_size[0] <= 0 or parsed_size[1] <= 0:
        raise ValueError(f"diff-wash.json dimensions must be positive: {parsed_size!r}")
    if parsed_size != expected_size:
        raise ValueError(
            f"diff-wash.json size mismatch: got {parsed_size}, expected {expected_size}"
        )

    total = parsed_size[0] * parsed_size[1]
    pixels_total = wash.get("pixels_total")
    if not _is_int(pixels_total) or pixels_total != total:
        raise ValueError(
            f"diff-wash.json pixels_total mismatch: got {pixels_total!r}, expected {total}"
        )

    pair_sha = wash.get("pair_sha256")
    if (
        not isinstance(pair_sha, dict)
        or not _is_sha256_hex(pair_sha.get("baseline"))
        or not _is_sha256_hex(pair_sha.get("actual"))
    ):
        raise ValueError("diff-wash.json missing valid 64-char hex pair_sha256 digests")
    if (
        pair_sha["baseline"].lower() != expected_pair_sha256["baseline"].lower()
        or pair_sha["actual"].lower() != expected_pair_sha256["actual"].lower()
    ):
        raise ValueError(
            f"diff-wash.json pair_sha256 mismatch: got {pair_sha!r}, expected {expected_pair_sha256!r}"
        )

    masked_pixels = wash.get("masked_pixels")
    mismatch_pixels = wash.get("mismatch_pixels")
    unmasked_mismatch_pixels = wash.get("unmasked_mismatch_pixels")
    if not _is_int(masked_pixels) or not (0 <= masked_pixels <= total):
        raise ValueError(
            f"diff-wash.json invalid masked_pixels: {masked_pixels!r} (expected int in [0, {total}])"
        )
    if (
        not _is_int(mismatch_pixels)
        or not _is_int(unmasked_mismatch_pixels)
        or not (0 <= mismatch_pixels <= unmasked_mismatch_pixels <= total)
    ):
        raise ValueError(
            "diff-wash.json invalid mismatch counts: expected 0 <= mismatch_pixels <= unmasked_mismatch_pixels <= pixels_total"
        )
    if mismatch_pixels > total - masked_pixels:
        raise ValueError(
            f"diff-wash.json mismatch_pixels ({mismatch_pixels}) exceeds unmasked capacity ({total - masked_pixels})"
        )
    if unmasked_mismatch_pixels - mismatch_pixels > masked_pixels:
        raise ValueError(
            "diff-wash.json masked delta (unmasked_mismatch_pixels - mismatch_pixels) exceeds masked_pixels"
        )

    validated_ratios: dict[str, float] = {}
    for count_val, ratio_key in (
        (masked_pixels, "masked_ratio"),
        (mismatch_pixels, "mismatch_ratio"),
        (unmasked_mismatch_pixels, "unmasked_mismatch_ratio"),
    ):
        ratio_val = wash.get(ratio_key)
        if not _is_finite_number(ratio_val):
            raise ValueError(f"diff-wash.json {ratio_key} must be finite numeric, got {ratio_val!r}")
        ratio_f = float(ratio_val)
        if not (0.0 <= ratio_f <= 1.0):
            raise ValueError(f"diff-wash.json {ratio_key} out of [0.0, 1.0]: {ratio_f!r}")
        expected_ratio = count_val / total
        if abs(ratio_f - expected_ratio) > 1e-5:
            raise ValueError(
                f"diff-wash.json {ratio_key} inconsistent with count: got {ratio_f}, expected ~{expected_ratio:.6f}"
            )
        validated_ratios[ratio_key] = ratio_f

    wash_report: dict = {
        "mask_mode": mask_mode,
        "size": {"w": parsed_size[0], "h": parsed_size[1]},
        "pixels_total": total,
        "pair_sha256": {
            "baseline": pair_sha["baseline"].lower(),
            "actual": pair_sha["actual"].lower(),
        },
        "masked_pixels": masked_pixels,
        "masked_ratio": validated_ratios["masked_ratio"],
        "post_mask_mismatch_pixels": mismatch_pixels,
        "post_mask_mismatch_ratio": validated_ratios["mismatch_ratio"],
        "pre_mask_mismatch_pixels": unmasked_mismatch_pixels,
        "pre_mask_mismatch_ratio": validated_ratios["unmasked_mismatch_ratio"],
    }
    if "threshold" in wash:
        threshold = wash["threshold"]
        if not _is_int(threshold) or threshold < 0:
            raise ValueError(f"diff-wash.json threshold must be a non-negative int, got {threshold!r}")
        wash_report["threshold"] = threshold
    return wash_report


def worst_channel(diff: Image.Image) -> Image.Image:
    from PIL import ImageChops

    r, g, b = diff.split()
    return ImageChops.lighter(ImageChops.lighter(r, g), b)


def region_stats(worst: Image.Image, box) -> dict:
    from PIL import ImageStat

    part = worst.crop(box)
    total = part.size[0] * part.size[1]
    if total == 0:
        return {}
    mean = ImageStat.Stat(part).mean[0]
    out = {"pixels": total, "mean_delta": round(mean, 2)}
    data = list(getattr(part, "get_flattened_data", part.getdata)())
    for t in THRESHOLDS:
        n = sum(1 for v in data if v > t)
        out[f"gt{t}"] = n
        out[f"ratio_gt{t}"] = round(n / total, 6)
    return out


class _HelpRequested(Exception):
    pass


def _parse_args(argv: list[str]) -> tuple[pathlib.Path, str, str | None]:
    args = argv[1:]
    row: pathlib.Path | None = None
    out_name = "score-tolerance.json"
    wash_arg: str | None = None
    i = 0
    while i < len(args):
        arg = args[i]
        if arg in ("-h", "--help"):
            raise _HelpRequested()
        elif arg == "--out":
            if i + 1 >= len(args) or not args[i + 1].strip() or args[i + 1].startswith("-"):
                raise ValueError("--out requires a non-empty filename (not an option flag)")
            out_name = args[i + 1]
            i += 2
        elif arg == "--wash":
            if i + 1 >= len(args) or not args[i + 1].strip() or args[i + 1].startswith("-"):
                raise ValueError("--wash requires a non-empty filename (not an option flag)")
            wash_arg = args[i + 1]
            i += 2
        elif arg.startswith("-"):
            raise ValueError(f"unknown option: {arg}")
        elif row is None:
            row = pathlib.Path(arg)
            i += 1
        else:
            raise ValueError(f"unexpected positional argument: {arg}")
    if row is None:
        raise ValueError("missing required <row-dir> argument")
    return row, out_name, wash_arg


def main() -> int:
    if len(sys.argv) < 2:
        print(__doc__)
        return 2
    try:
        row, out_name, wash_arg = _parse_args(sys.argv)
    except _HelpRequested:
        print(__doc__)
        return 0
    except ValueError as exc:
        print(json.dumps({"ok": False, "error": str(exc)}))
        return 2

    from PIL import ImageChops

    base, base_sha = load_image_and_sha256(row / "baseline.png")
    actual, actual_sha = load_image_and_sha256(row / "actual.png")
    pair_sha256 = {
        "baseline": base_sha,
        "actual": actual_sha,
    }
    w = min(base.size[0], actual.size[0])
    h = min(base.size[1], actual.size[1])
    base, actual = base.crop((0, 0, w, h)), actual.crop((0, 0, w, h))
    diff = ImageChops.difference(base, actual)
    worst = worst_channel(diff)

    report: dict = {"schema_version": 2, "size": {"w": w, "h": h}, "absolute": {}}
    report["absolute"] = region_stats(worst, (0, 0, w, h))
    report["regions"] = {}
    for name, (x0, y0, x1, y1) in REGIONS_DIP.items():
        box = (
            int(x0 * SCALE),
            int(y0 * SCALE),
            min(w, int(x1 * SCALE)),
            min(h, int(y1 * SCALE)),
        )
        report["regions"][name] = region_stats(worst, box)

    wash = None
    has_wash = False
    if wash_arg is not None:
        wash_path = row / wash_arg
        if not wash_path.exists():
            raise FileNotFoundError(f"Requested wash report not found: {wash_path}")
        wash = json.loads(wash_path.read_text(encoding="utf-8-sig"))
        has_wash = True
    else:
        std_path = row / "diff-wash.json"
        v2_path = row / "diff-wash.v2.json"
        if std_path.exists():
            std_wash = json.loads(std_path.read_text(encoding="utf-8-sig"))
            has_wash = True
            if isinstance(std_wash, dict) and type(std_wash.get("schema_version")) is int and std_wash["schema_version"] == 2:
                wash = std_wash
            elif isinstance(std_wash, dict) and v2_path.exists():
                wash = json.loads(v2_path.read_text(encoding="utf-8-sig"))
            else:
                wash = std_wash
        elif v2_path.exists():
            wash = json.loads(v2_path.read_text(encoding="utf-8-sig"))
            has_wash = True
    if has_wash:
        report["wash_mask"] = parse_wash_report(wash, (w, h), pair_sha256)
    pathlib.Path(row / out_name).write_text(
        json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8"
    )
    print(json.dumps({"absolute": report["absolute"], "wash_mask": report.get("wash_mask")}, ensure_ascii=False, indent=2))
    for name, st in report["regions"].items():
        print(name, st)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
