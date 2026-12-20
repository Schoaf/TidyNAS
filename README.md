# TidyNAS

A cleanup tool for Synology NAS: find duplicates, review them quickly, and remember which ones are there on purpose.

> **Early development:** you can sign in and see which shared folders TidyNAS can access. It does not scan or change any files yet.

## Planned

- **Duplicates:** exact copies of any file, and similar photos, videos and music
- **Intentional duplicates:** mark them once and they stay out of the list
- **Quick photo review:** go through thumbnails and mark only what you want to keep
- **Big files and folders:** see what takes up the space
- **Safe cleanup:** files go to a quarantine folder first and can be restored

Everything runs on the NAS, without cloud services or telemetry.

## Install

Requires DSM 7.0 or newer.

1. In DSM, open **Package Center > Settings > Package Sources** and choose **Add**.
2. Enter the name `TidyNAS` and the location `https://schoaf.github.io/TidyNAS/index.json`.
3. Open **Community**, install **TidyNAS** and confirm the warning about the unknown publisher.

Package Center then also offers new versions as updates.

To install by hand instead, download the `.spk` for your CPU from the [releases](https://github.com/Schoaf/TidyNAS/releases) and use **Manual Install**: `x86_64` for Intel and AMD models such as the DS224+, `armv8` for 64-bit ARM models such as the DS223.

## Set up

1. Open **TidyNAS** from the main menu and sign in with a DSM account from the administrators group. Accounts from a domain or LDAP directory are not supported yet.
2. Give TidyNAS access to your folders in **Control Panel > Shared Folder > Edit > Permissions > System internal user**. *Read only* is enough to find files.

TidyNAS uses port 28095 over HTTP, like DSM does by default on port 5000. Your password is therefore sent unencrypted on your network. For HTTPS, add a rule in **Control Panel > Login Portal > Advanced > Reverse Proxy** that points to `http://localhost:28095`. Don't make port 28095 reachable from the internet.

## Build

Requires Go and Python 3.

```sh
go test ./...
python3 tools/build_spk.py
```

The packages are written to `dist/`.

To release, set the version in `VERSION`, commit, and push a matching tag such as `v0.1.0`. The pipeline publishes the GitHub release and updates the package source.

## License

[GPL-3.0](LICENSE)
