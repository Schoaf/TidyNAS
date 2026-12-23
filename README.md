# TidyNAS

**Find duplicates and space hogs on your Synology NAS, review them quickly, and clean up safely.**

TidyNAS is a free package for DSM 7. It finds exact duplicates, similar photos, videos, music and documents, and the largest files and folders. You decide what goes, and everything you remove first goes to a quarantine, where you can restore it.

![Duplicates: a photo album that was synced twice, shown as one entry](docs/screenshots/duplicates.png)

- **Built for real photo collections:** an album that was synced twice is one entry, not hundreds.
- **Safe by design:** nothing is deleted automatically. Each file is checked once more right before it moves, and every cleanup can be undone.
- **Private:** everything runs on your NAS, with no cloud services, accounts or telemetry.
- **Gentle:** scans run with low priority, only read new and changed files again, and can pause and continue.

> TidyNAS is young and developed in the open. It never deletes on its own, but as with any tool that moves files: keep a backup of everything that matters.

## Contents

- [What it does](#what-it-does)
- [How your files stay safe](#how-your-files-stay-safe)
- [Install](#install)
- [First steps](#first-steps)
- [Questions and answers](#questions-and-answers)
- [Help and feedback](#help-and-feedback)
- [Contributing](#contributing)

## What it does

### Exact duplicates

Files with the same content, of any type, sorted by the space they take up.

- **Whole folders at once:** duplicates that are in the same folders are one entry. Files whose copies differ in name or date are listed apart and not selected. TidyNAS shows which files are missing in the folder you keep, and can move them there.
- **Comparison at a glance:** green, yellow and red show whether name, folder and date of the copies are the same, similar or different, and which part of the path differs.
- **A suggested file to keep,** with the reason. A copy that was sorted into a folder of its own beats one in a general, backup or upload folder. **Keep this one** picks another copy, for example because its name says more.
- **Side by side:** open the copies of a photo large, next to each other.
- **Remove emptied folders** together with their files, and **rename folders** right from the list.
- **Intentional duplicates:** mark a group with *Keep all*, or allow duplicates between two folders. A group only comes back when there are more copies than before, also after files were renamed or moved.

![Two copies of a photo side by side](docs/screenshots/compare.png)

### Similar files

- **Photos:** the same picture in another size, quality or format, such as messenger copies, and series taken within seconds. Compare resolution, size and metadata, and look at the pictures side by side, also at full size, where they move together.
- **Videos:** the same video in another resolution, quality or format, by its length and by pictures from inside. This needs FFmpeg, for example the package from [SynoCommunity](https://synocommunity.com/). Without it, TidyNAS compares the preview DSM made and the name.
- **Music:** the same song in another format or bitrate, by artist, title and length.
- **Documents:** the same text in another format or version, such as a PDF and its Word file. TidyNAS reads PDF, Word, Excel, PowerPoint, LibreOffice, EPUB, RTF and text files.

Only the suggested file is selected to stay. Without a clear suggestion, you choose what to keep.

![Similar photos: the original and a smaller messenger copy](docs/screenshots/similar.png)

### Photo review

Go through thumbnails of duplicates, of a whole folder, or of probable clutter such as screenshots, photographed receipts, blurred or dark photos and broken photos that can't be read, and mark only what you want to keep. Keyboard shortcuts make it quick. Photos that were not on the screen are left alone.

![Photo review with one copy of each group marked to keep](docs/screenshots/review.png)

### Disk space

See which folders and files take up the most space, step into them, and move what you don't need to the quarantine. Each folder you open is compared with the disk, so files deleted since the scan no longer count.

![The largest files on the NAS](docs/screenshots/space.png)

### Empty folders

List the folders without any file, also those left over after a cleanup, with what the system still keeps in them, such as DSM thumbnails or Thumbs.db. Remove them in one go and undo it right after.

### Quarantine

Every removed file can be restored until you delete it permanently. The list shows where each file came from and which file was kept in its place, and sorts by time, name, type or size.

![The quarantine with the file that was kept for each one](docs/screenshots/quarantine.png)

### Scans

- **Quick rescans:** only new and changed files are read again.
- **Automatic scans** every day or week at a chosen hour.
- **Pause and continue,** also after a restart of the NAS.
- **Leave things out:** folders by path, and folder and file names wherever they are, also with `*` and `?`, such as `node_modules` or `*.backup`. Duplicates that are only inside software projects are hidden.

![Choosing the shared folders to scan](docs/screenshots/folders.png)

## How your files stay safe

- **Nothing is deleted automatically.** Removed files go to a quarantine. The space is only freed when you delete them there permanently.
- **Checked right before it moves.** Before a duplicate is removed, TidyNAS reads it and the copy that stays once more, and refuses if they differ or if no intact copy is left.
- **Undo** after every cleanup, and **Restore** in the quarantine at any time.
- **Never overwrites:** if a name is already taken, the moved file gets a number.
- **Only what you allow:** TidyNAS runs as its own system user and can only open the shared folders that you give it access to. Reading is enough to find files.
- **No port of its own:** TidyNAS opens in a window of DSM and uses your DSM session, with the same encryption as the rest of DSM. Only members of the administrators group can use it.

The quarantine is the hidden folder `.tidynas-quarantine` in each shared folder, with the original subfolders inside.

## Install

You need **DSM 7.0 or newer** and a NAS with an **Intel or AMD CPU** (`x86_64`, such as the DS224+ or DS920+) or a **64-bit ARM CPU** (`armv8`, such as the DS223 or DS124).

### From the package source (recommended)

With the package source, Package Center also offers the updates.

1. In DSM, open **Package Center > Settings > General** and set **Trust Level** to **Any publisher**. Packages from outside Synology's own catalog need this.
2. In **Package Center > Settings > Package Sources**, choose **Add**, enter the name `TidyNAS` and the location:

   ```
   https://schoaf.github.io/TidyNAS/index.json
   ```

3. Open **Community** in Package Center, install **TidyNAS** and confirm the note about the unknown publisher.

It can take hours until DSM notices a new version. **Check for updates** in TidyNAS makes DSM read all package sources right away.

### By hand

Download the `.spk` for your CPU from the [releases](https://github.com/Schoaf/TidyNAS/releases) and choose **Manual Install** in Package Center. The file `SHA256SUMS` of each release lets you check the download.

## First steps

1. Open **TidyNAS** from the main menu of DSM.
2. Under **Folders**, allow TidyNAS to open your shared folders, one by one or all at once. *Reading* is enough to find files, *cleaning up* is needed to move them.
3. Choose the folders to scan and choose **Scan now**. The first scan reads every file once. Later scans are much quicker.
4. Look through **Duplicates**, **Similar** and **Disk space**, and choose what to remove. You can start once step 1 of the scan is done.
5. When you are sure, delete the files permanently under **Quarantine** to free the space.

## Questions and answers

**Does TidyNAS delete anything on its own?**
No. It only moves files to the quarantine when you tell it to, and only deletes them when you choose to delete them permanently.

**Why do I have to set the trust level to "Any publisher"?**
By default, DSM only installs packages from Synology and its partners. TidyNAS is a community package. Its source code is public, and the packages are built from it on GitHub.

**Which folders does TidyNAS skip?**
Folders that start with `@` (such as DSM's thumbnails in `@eaDir`), `#recycle`, `#snapshot`, the quarantine itself, and everything you leave out under **Folders**.

**Why are some photos without a preview?**
TidyNAS makes previews of JPEG, PNG and similar photos itself. For HEIC and raw photos it uses the thumbnails DSM creates, for example for Synology Photos. When you review a whole folder, photos without a preview are left alone.

**What about Synology Photos, Drive or Hyper Backup?**
TidyNAS moves files like File Station does, so these apps see a moved file as gone. It does not look into the databases of other apps.

**How much does a scan load the NAS?**
A scan runs with the lowest priority and gives way to everything else. The first scan of a large collection can take hours. You can pause it at any time.

**Can I take away the access again?**
Yes, in **Control Panel > Shared Folder > Edit > Permissions > System internal user**, or by uninstalling TidyNAS.

**What happens when I uninstall TidyNAS?**
Your files stay where they are. Restore or delete the quarantine first: after uninstalling, only an administrator can reach `.tidynas-quarantine`, for example over SSH.

**Are domain or LDAP accounts supported?**
Not yet. TidyNAS can be used by local accounts in the administrators group.

## Help and feedback

- Found a bug or have an idea? Open an [issue](https://github.com/Schoaf/TidyNAS/issues). The page **Log** in TidyNAS, also under the package in Package Center, shows what went wrong; copy it into the issue.
- Found a security problem? Please follow [SECURITY.md](SECURITY.md) instead of opening a public issue.

## Contributing

Contributions are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) explains how to build, test and release TidyNAS.

The screenshots show made-up sample files and pictures that were drawn for them.

## License

TidyNAS is free software under the [GPL-3.0](LICENSE).
