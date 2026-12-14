# Local development and testing

This repo is a generated F-Droid repository. **metascoop** (`metascoop/`) downloads the APKs of the GitHub releases listed in `repos.yaml`, runs `fdroid update` to build the index, fills in the app metadata and regenerates the app table in `README.md`. CI runs it nightly with the real signing key (`.github/workflows/fdroid.yml`).

## Prerequisites

- Go (version in `metascoop/go.mod`)
- [fdroidserver](https://f-droid.org/docs/Installing_the_Server_and_Repo_Tools/) (`brew install fdroidserver`)
- JDK (`keytool` creates the throwaway signing key)
- [`gh`](https://cli.github.com/), logged in (`gh auth login`); metascoop calls it for all GitHub API access and downloads (in CI, via `GH_TOKEN`)
- git

## Running locally

```sh
./run_metascoop_local.sh                 # full run, including `fdroid update`
./run_metascoop_local.sh --skip-fdroid   # metascoop only, no signing key needed
```

A full run needs `fdroid/keystore.p12` and `fdroid/config.yml`. If both are missing, the script creates a throwaway key and config (both gitignored). If only one exists, it stops.

`--skip-fdroid` runs metascoop with `-debug`, which skips `fdroid update`. Use it to check that `repos.yaml` changes reach `fdroid/metadata/<package>.yml`. The README and the index files are not regenerated.

Exit code `0` means changes were detected, `2` means no significant changes, and `1` is an error.

A full run re-signs the tracked index files in `fdroid/repo` with the throwaway key. Do not commit them. To clean up:

```sh
git status --short
git checkout -- fdroid README.md
git clean -fd fdroid/repo/diff
```

## Testing

```sh
cd metascoop
go test ./...
```

To check a change to `repos.yaml` or the metascoop code, run `./run_metascoop_local.sh --skip-fdroid` and look at `git diff fdroid/metadata/`. Then run `./run_metascoop_local.sh` to check the README and index files. Clean up before committing.

`fdroid/repo` holds several GB of APKs, so a first run that has to download missing releases can take a while.

## Repository layout

| Path | What it is |
| --- | --- |
| `repos.yaml` | Input: the repos and apps to publish, and their metadata |
| `metascoop/` | The Go tool |
| `fdroid/repo/` | Output: APKs and index files |
| `fdroid/metadata/` | Per-app metadata, changelogs and screenshots |
| `README.md` | The app table between the auto-generated markers is output. Don't edit it by hand. |
| `base_fdroid_config.yml` | Template for `fdroid/config.yml` |
| `run_metascoop.sh` | CI entry point |
| `run_metascoop_local.sh` | Local entry point |

## Configuring apps in `repos.yaml`

```yaml
android:
  git: "https://github.com/bitwarden/android"
  summary: "Short description"                     # max 80 chars, longer is truncated
  website: "https://bitwarden.com"
  issue_tracker: "https://github.com/bitwarden/android/issues"
  applications:
    - filename: "com.x8bit.bitwarden-fdroid.apk"   # release asset to download
      id: "bitwarden"                              # prefix of the stored APK filename
      package_name: "com.x8bit.bitwarden"          # must match the APK's package name
      name: "Bitwarden"
      categories:
        - Security
      description: |
        Multi-line description.
```

- Keys are case-sensitive. `Summary:` is ignored; use `summary:`.
- Don't change `id` for an existing app. It names the APK files, so every release would be re-downloaded and the old APKs left behind as duplicates.
- If `package_name` doesn't match, the repo-level fields (`summary`, `website`, `issue_tracker`) and screenshots are not applied to that app.
- `repos.yaml` takes precedence over the source repo. Empty or missing values are skipped, so they never blank an existing value in the metadata file.

## Where metadata values come from

| Metadata field | Source |
| --- | --- |
| `AuthorName` | `repos.yaml`: owner in the repo's `git` URL |
| `SourceCode` | `repos.yaml`: the repo's `git` |
| `Summary` | `repos.yaml`: the repo's `summary` |
| `WebSite` | `repos.yaml`: the repo's `website` |
| `IssueTracker` | `repos.yaml`: the repo's `issue_tracker` |
| `Name`, `Description`, `Categories`, `AntiFeatures` | `repos.yaml`: the app's `name`, `description`, `categories`, `anti_features` |
| `CurrentVersion`, `CurrentVersionCode` | latest package in the F-Droid index |
| Changelog | GitHub release notes of the source repo |
| Screenshots | image files with "screenshot" in their path in the source repo |

The README table is built from `index-v1.json`, so it only changes after a full run.
