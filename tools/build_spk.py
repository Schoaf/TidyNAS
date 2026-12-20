#!/usr/bin/env python3
"""Build the TidyNAS packages (.spk) for all supported CPU families into dist/."""

import argparse
import io
import os
import subprocess
import tarfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SPK = ROOT / "spk"
DIST = ROOT / "dist"
# Synology family -> GOARCH and the platforms that DSM reports for it
ARCHITECTURES = {
    "x86_64": (
        "amd64",
        "apollolake avoton braswell broadwell broadwellnk broadwellnkv2 broadwellntb broadwellntbap "
        "bromolow cedarview coffeelake denverton epyc7002 epyc7003 epyc7003ntb geminilake geminilakenk "
        "grantley icelaked kvmx64 purley r1000 r1000nk skylaked v1000 v1000nk",
    ),
    "armv8": ("arm64", "rtd1296 rtd1619 rtd1619b armada37xx"),
}


def add(tar, name, data, mode=0o644):
    entry = tarfile.TarInfo(name)
    entry.size = len(data)
    entry.mode = mode
    tar.addfile(entry, io.BytesIO(data))


def build_binary(goarch, version):
    target = DIST / f"tidynas-{goarch}"
    subprocess.run(
        ["go", "build", "-trimpath", "-ldflags", f"-s -w -X main.version={version}", "-o", target, "."],
        cwd=ROOT,
        env={**os.environ, "CGO_ENABLED": "0", "GOOS": "linux", "GOARCH": goarch},
        check=True,
    )
    data = target.read_bytes()
    target.unlink()
    return data


def build_payload(binary):
    buffer = io.BytesIO()
    with tarfile.open(fileobj=buffer, mode="w:gz", format=tarfile.GNU_FORMAT) as tar:
        add(tar, "bin/tidynas", binary, 0o755)
        for path in sorted((SPK / "ui").rglob("*")):
            if path.is_file():
                add(tar, str(path.relative_to(SPK)), path.read_bytes())
    return buffer.getvalue()


def build_info(platforms, version):
    fields = {
        "package": "TidyNAS",
        "version": version,
        "os_min_ver": "7.0-40000",
        "displayname": "TidyNAS",
        "description": "Find duplicates and large files and clean them up safely.",
        "arch": platforms,
        "maintainer": "Schoaf",
        "maintainer_url": "https://github.com/Schoaf/TidyNAS",
        "dsmuidir": "ui",
        "dsmappname": "com.github.schoaf.tidynas",
        "adminprotocol": "http",
        "adminport": "28095",
        "adminurl": "/",
    }
    return "".join(f'{key}="{value}"\n' for key, value in fields.items()).encode()


def build_package(arch, goarch, platforms, version):
    target = DIST / f"TidyNAS-{version}-{arch}.spk"
    payload = build_payload(build_binary(goarch, version))
    with tarfile.open(target, "w", format=tarfile.GNU_FORMAT) as tar:
        add(tar, "INFO", build_info(platforms, version))
        add(tar, "package.tgz", payload)
        for path in sorted((SPK / "scripts").iterdir()):
            add(tar, f"scripts/{path.name}", path.read_bytes(), 0o755)
        add(tar, "conf/privilege", (SPK / "conf/privilege").read_bytes())
        for icon in ("PACKAGE_ICON.PNG", "PACKAGE_ICON_256.PNG"):
            add(tar, icon, (SPK / icon).read_bytes())
    print(target.relative_to(ROOT))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--build-number", type=int, default=1)
    args = parser.parse_args()
    version = f"{(ROOT / 'VERSION').read_text().strip()}-{args.build_number}"
    DIST.mkdir(exist_ok=True)
    for arch, (goarch, platforms) in ARCHITECTURES.items():
        build_package(arch, goarch, platforms, version)


if __name__ == "__main__":
    main()
