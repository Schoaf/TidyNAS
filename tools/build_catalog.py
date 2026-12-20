#!/usr/bin/env python3
"""Build the Package Center source in site/ from the packages in dist/."""

import argparse
import hashlib
import json
import shutil
import tarfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SITE = ROOT / "site"
ICONS = {"icon_72.png": ROOT / "spk/ui/images/icon_72.png", "icon_256.png": ROOT / "spk/PACKAGE_ICON_256.PNG"}


def read_info(package):
    with tarfile.open(package) as tar:
        lines = tar.extractfile("INFO").read().decode().splitlines()
    return {key: value.strip('"') for key, value in (line.split("=", 1) for line in lines)}


def catalog_entry(package, base_url):
    info = read_info(package)
    data = package.read_bytes()
    return {
        "package": info["package"],
        "version": info["version"],
        "dname": info["displayname"],
        "desc": info["description"],
        # The site is static and can't filter by CPU, so DSM picks the matching entry.
        "arch": info["arch"].split(),
        "os_min_ver": info["os_min_ver"],
        "link": f"{base_url}/{package.name}",
        "size": len(data),
        "md5": hashlib.md5(data).hexdigest(),
        "thumbnail": [f"{base_url}/{icon}" for icon in ICONS],
        "thumbnail_retina": [f"{base_url}/icon_256.png"],
        "snapshot": [],
        "qinst": True,
        "qstart": True,
        "qupgrade": True,
        "silent_upgrade": info["silent_upgrade"] == "yes",
        "deppkgs": None,
        "conflictpkgs": None,
        "start": True,
        "startable": "yes",
        "maintainer": info["maintainer"],
        "maintainer_url": info["maintainer_url"],
        "distributor": info["maintainer"],
        "distributor_url": info["maintainer_url"],
        "changelog": "",
        "thirdparty": True,
        "beta": False,
        "price": 0,
        "download_count": 0,
        "category": 0,
        "subcategory": 0,
        "type": 0,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-url", default="https://schoaf.github.io/TidyNAS")
    base_url = parser.parse_args().base_url.rstrip("/")

    packages = sorted((ROOT / "dist").glob("*.spk"))
    if not packages:
        parser.error("no packages in dist/, run build_spk.py first")
    SITE.mkdir(exist_ok=True)
    for source in packages:
        shutil.copy(source, SITE)
    for name, source in ICONS.items():
        shutil.copy(source, SITE / name)
    catalog = {"packages": [catalog_entry(package, base_url) for package in packages]}
    (SITE / "index.json").write_text(json.dumps(catalog, indent=2) + "\n")


if __name__ == "__main__":
    main()
