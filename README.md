# TidyNAS

A cleanup tool for Synology NAS: find duplicates, review them quickly, and remember which ones are there on purpose.

> **Early development:** TidyNAS moves files only when you tell it to, and checks them first. Still, have a backup of everything that matters.

## Features

- **Exact duplicates** of any file type, sorted by the space they take up
- **Whole folders at once:** duplicates that are in the same folders are one entry, so a photo album that was synced twice takes one click. Files whose copies differ in name or date are listed separately and not selected. TidyNAS shows which files are missing in the folder you keep and can move them there
- **Intentional duplicates:** mark a group with *Keep all*, or allow duplicates between two folders. Renaming or moving the files doesn't matter; a group only comes back when there are more copies than before
- **Comparison at a glance:** green, yellow and red show whether name, folder and date of the copies are the same, similar or different, and which part of the path differs
- **Suggested file to keep**, with the reason. A copy that was sorted into a folder of its own beats one in a general, backup or upload folder
- **Similar photos:** finds the same picture in another size, quality or format, such as messenger copies, and series of photos taken within seconds. Compare resolution, size and metadata, and look at the pictures large and side by side, also at full size, where they move together. Only the suggested file is selected to stay; without a clear suggestion you choose the ones to keep
- **Similar videos:** finds the same video in another resolution, quality or format by its length and by pictures from inside. This needs FFmpeg, for example the package from [SynoCommunity](https://synocommunity.com/). Without it, TidyNAS compares the preview that DSM made and the name
- **Similar music:** finds the same song in another format or bitrate by artist, title and length
- **Similar documents:** finds the same text in another format or version, such as a PDF and its Word file, by the words and numbers in it. It reads PDF, Word, Excel, PowerPoint, LibreOffice, EPUB, RTF and text files. Documents without text, such as scans, count with the same name in another format
- **Disk space:** see which folders and files take up the most space, step into them, and move what you don't need to the quarantine
- **Photo review:** go through thumbnails of duplicates or of a whole folder and mark only what you want to keep. Photos that were not on the screen are left alone, and so are photos without a preview when you review a whole folder
- **Probably clutter:** a review of screenshots, photographed notes and receipts, and blurred or dark photos. Simple rules find them on the NAS, so some are missed and some are wrong. Nothing is selected for removal in advance
- **File Station:** the link icon next to a path opens its folder in File Station
- **Quarantine:** removed files can be restored until you delete them permanently. Right before a duplicate is removed, TidyNAS reads it and the copy that stays once more
- **Empty folders:** Disk space lists folders without any file, also those left over after a cleanup, and removes them with their thumbnails and system files such as .DS_Store
- **Automatic scan:** every day or week at a chosen hour. A paused scan continues then
- **Folders to leave out:** by path, such as a folder of software projects, or by name wherever they are, such as node_modules
- **DSM notifications:** administrators get a message in DSM when a scan or the look into new files took longer than 5 minutes
- **Quick rescans:** only new and changed files are read again
- **Low priority:** a scan gives way to everything else on the NAS
- **Pause and continue:** a paused scan goes on at the step where it was, also after a restart. Removing files is possible from step 2 on

Everything runs on the NAS, without cloud services or telemetry.

## Install

Requires DSM 7.0 or newer.

1. In DSM, open **Package Center > Settings > Package Sources** and choose **Add**.
2. Enter the name `TidyNAS` and the location `https://schoaf.github.io/TidyNAS/index.json`.
3. Open **Community**, install **TidyNAS** and confirm the warning about the unknown publisher.

Package Center then also offers new versions as updates. It can take hours until DSM notices one. **Check for updates** in TidyNAS makes DSM read all your package sources right away.

To install by hand instead, download the `.spk` for your CPU from the [releases](https://github.com/Schoaf/TidyNAS/releases) and use **Manual Install**: `x86_64` for Intel and AMD models such as the DS224+, `armv8` for 64-bit ARM models such as the DS223.

## Set up

1. Open **TidyNAS** from the main menu of DSM. Only members of the administrators group can use it. Accounts from a domain or LDAP directory are not supported yet.
2. Under **Folders**, allow TidyNAS to open your shared folders, one by one or all at once. *Reading* is enough to find files, *cleaning up* is needed to move them.
3. Choose the folders to scan, then start the scan.

TidyNAS runs as its own system user, because it also works while nobody is signed in. You can take away its access at any time in **Control Panel > Shared Folder > Edit > Permissions > System internal user**.

Folders that start with `@`, and `#recycle` and `#snapshot`, are skipped.

## Quarantine

Removed files are moved to the hidden folder `.tidynas-quarantine` in the same shared folder, with their original subfolders. They still take up space until you delete them permanently under **Quarantine**. Nothing is deleted automatically.

Restore or delete them before you uninstall TidyNAS. Afterwards, only an administrator can reach this folder, for example over SSH.

Previews of HEIC and raw photos come from the thumbnails that DSM creates, for example for Synology Photos.

## Security

TidyNAS runs in a window of DSM and uses your DSM session, so there is no second login. It opens no port of its own: every request goes through DSM, with the same encryption as the rest of DSM.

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
