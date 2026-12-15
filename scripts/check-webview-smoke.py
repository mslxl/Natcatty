#!/usr/bin/env python3
"""Fail unless native smoke evidence covers every supported WebView engine."""

import argparse
import json
from pathlib import Path


EXPECTED = {
    "wkwebview": (
        "darwin",
        ("Macintosh", "AppleWebKit"),
        ("Chrome/", "Edg/", "Edg"),
    ),
    "webview2": ("windows", ("Windows", "Edg/"), ()),
    "webkitgtk": ("linux", ("Linux", "AppleWebKit"), ("Chrome/", "Edg/", "Edg")),
}
CHECKS = {
    "csp-script-self",
    "csp-inline-blocked",
    "csp-remote-image-blocked",
    "csp-connect-self",
    "ime-composition",
    "clipboard-image-paste-event",
    "blob-image",
    "save-reopen",
}


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("root", type=Path)
    args = parser.parse_args()

    found = {}
    for path in sorted(args.root.rglob("*.json")):
        try:
            report = json.loads(path.read_text())
        except (OSError, json.JSONDecodeError) as error:
            raise SystemExit(f"{path}: invalid smoke report: {error}")
        engine = report.get("engine")
        if engine not in EXPECTED:
            raise SystemExit(f"{path}: unknown engine {engine!r}")
        if engine in found:
            raise SystemExit(f"{path}: duplicate engine {engine}")
        if report.get("schema") != 1:
            raise SystemExit(f"{path}: unsupported smoke report schema")
        platform, required_fragments, forbidden_fragments = EXPECTED[engine]
        if report.get("platform") != platform:
            raise SystemExit(f"{path}: {engine} ran on {report.get('platform')!r}")
        agent = report.get("userAgent", "")
        if any(fragment not in agent for fragment in required_fragments):
            raise SystemExit(f"{path}: user agent does not identify {engine}")
        if any(fragment in agent for fragment in forbidden_fragments):
            raise SystemExit(f"{path}: user agent is not {engine}")
        if set(report.get("checks", [])) != CHECKS:
            raise SystemExit(f"{path}: incomplete smoke checks")
        found[engine] = path

    missing = sorted(set(EXPECTED) - set(found))
    if missing:
        raise SystemExit(f"missing native WebView smoke evidence: {', '.join(missing)}")
    for engine in sorted(found):
        print(f"{engine}: {found[engine]}")


if __name__ == "__main__":
    main()
