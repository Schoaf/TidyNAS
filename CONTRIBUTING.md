# Contributing to TidyNAS

Thanks for helping. Bug reports, ideas and pull requests are all welcome.

## Before you start

- **Bugs and ideas:** open an [issue](https://github.com/Schoaf/TidyNAS/issues) first, so we can agree on the way before you write code.
- **Security problems:** see [SECURITY.md](SECURITY.md).
- **One change per pull request.** Small pull requests are reviewed faster.

## How it is built

TidyNAS is a single Go program without CGO, with a web interface in plain JavaScript modules. DSM shows the interface in a window and passes the requests through a small CGI bridge, so TidyNAS opens no port of its own.

| Path | What is in it |
| --- | --- |
| `*.go` | The server: scan, duplicates, similar files, cleanup, quarantine, settings |
| `web/` | The interface: `index.html`, `assets/js/*.js`, `assets/style.css` |
| `spk/` | Package files for DSM: scripts, privileges, the DSM app entry and icons |
| `tools/` | Building the packages, the Package Center source, and a smoke test |
| `docs/screenshots/` | The pictures in the README |

The index is a SQLite database (`modernc.org/sqlite`). Its schema changes through the list `migrations` in `store.go`. Add new migrations at the end and never change a released one.

## Build and test

You need Go (see `go.mod`) and Python 3.

```sh
go vet ./...
go test -race ./...
python3 tools/build_spk.py      # writes the packages to dist/
tools/smoke_test.sh dist/*-x86_64.spk   # on Linux x86_64
```

The tests create shared folders in a temporary directory and run real scans and cleanups there. Please add a test for every change in the server.

To try a package, install it on a NAS with **Manual Install** in Package Center. A test NAS or a virtual DSM is the safest place.

## Rules for changes

- **Safety first.** Files only move to the quarantine, never get deleted directly, and are checked right before they move. Changes that weaken this are not accepted.
- **Format and check:** `gofmt`, `go vet` and `shellcheck` must pass. The pipeline checks them.
- **Clear names:** booleans start with a verb such as `is` or `has`, and names say what they hold.
- **The interface is in English** and in plain, short sentences.
- **Commit messages** state the intent in the imperative, such as "Show the quarantine as a table". Put each fixed problem in its own commit.

## Releases

The maintainer releases: set the version in `VERSION`, commit, and push a matching tag such as `v0.28.4`. The pipeline tests and builds the packages, publishes the GitHub release, and updates the Package Center source on GitHub Pages.

## License

By contributing, you agree that your contribution is licensed under the [GPL-3.0](LICENSE).
