package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"metascoop/apps"
	"metascoop/file"
	"metascoop/ghcli"
	"metascoop/git"
	"metascoop/md"
)

// maxReleasesPerApp is the number of most recent releases containing an app's APK that are kept in
// the F-Droid repo. Older APKs are pruned. Each APK is roughly 90-100 MB, and the GitHub Pages site
// must stay under 1 GB, so raise this with care.
const maxReleasesPerApp = 5

func main() {
	var (
		reposFilePath = flag.String("rp", "repos.yaml", "Path to repos.yaml file")
		repoDir       = flag.String("rd", "fdroid/repo", "Path to fdroid \"repo\" directory")
		commitMsgFile = flag.String("cm", "commit_message.tmp", "Path to the commit message file")
		debugMode     = flag.Bool("debug", false, "Debug mode won't run the fdroid command")
	)
	flag.Parse()

	fmt.Println("::group::Initializing")

	reposList, err := apps.ParseRepoFile(*reposFilePath)
	if err != nil {
		log.Fatalf("parsing given repos file: %s\n", err.Error())
	}

	fdroidIndexFilePath := filepath.Join(*repoDir, "index-v1.json")

	initialFdroidIndex, err := apps.ReadIndex(fdroidIndexFilePath)
	if err != nil {
		log.Fatalf("reading f-droid repo index: %s\n", err.Error())
	}

	err = os.MkdirAll(*repoDir, 0o644)
	if err != nil {
		log.Fatalf("creating repo directory: %s\n", err.Error())
	}

	fmt.Println("::endgroup::Initializing")

	var (
		haveError          bool
		apkInfoMap         = make(map[string]apps.Application)
		toRemovePaths      []string
		repoAppReleasesMap = make(map[string]map[*apps.Application][]ghcli.Release)
		mu                 sync.Mutex
		wg                 sync.WaitGroup
	)

	isCommittingNewReleases := false

	for _, repo := range reposList {
		wg.Add(1)
		go func(repo apps.Repo) {
			defer wg.Done()

			fmt.Printf("::group::Repo: %s/%s\n", repo.Owner, repo.Name)

			err, releases := getRepositoryReleases(repo)
			if err != nil {
				log.Printf("Error while listing repo releases for %q: %s\n", repo.GitURL, err.Error())
				mu.Lock()
				haveError = true
				mu.Unlock()
				return
			}

			log.Printf("Received %d releases", len(releases))

			var appWg sync.WaitGroup
			for _, app := range repo.Applications {
				appWg.Add(1)
				go func(app apps.Application) {
					defer appWg.Done()

					fmt.Printf("::group::App %s\n", app.Name)

					// Only releases that contain this app's APK count towards the limit, so that
					// releases of other apps from the same repo (e.g. Authenticator) don't reduce
					// the number of builds we keep.
					keptReleases := 0
					for _, release := range releases {
						if keptReleases >= maxReleasesPerApp {
							log.Printf("%d latest releases have been processed for app %s, skipping the rest.", maxReleasesPerApp, app.Name)
							break
						}
						fmt.Printf("::group::Release %s\n", release.TagName)

						if release.Draft {
							log.Printf("Skipping draft %q\n", release.TagName)
							continue
						}
						if release.Prerelease {
							log.Printf("Skipping pre-release %q\n", release.TagName)
							continue
						}
						if release.TagName == "" {
							log.Printf("Skipping release with empty tag name")
							continue
						}
						if apps.IsIgnoredRelease(release.TagName) {
							log.Printf("Skipping ignored release %q\n", release.TagName)
							continue
						}

						log.Printf("Working on release with tag name %q", release.TagName)
						var apk *ghcli.ReleaseAsset = apps.FindAPK(release, app.Filename)

						if apk == nil {
							log.Printf("Couldn't find any F-Droid assets for application %s in %q with file name %s", app.Filename, release.Name, app.Filename)
							continue
						}

						keptReleases++

						appName := apps.GenerateReleaseFilename(app.Id, release.TagName)

						log.Printf("Target APK name: %s\n", appName)

						appClone := app

						appClone.ReleaseDescription = release.Body
						if appClone.ReleaseDescription != "" {
							// %q so untrusted release notes can't emit GitHub Actions workflow commands ("::...") into the log.
							log.Printf("Release notes: %q", appClone.ReleaseDescription)
						}

						mu.Lock()
						apkInfoMap[appName] = appClone
						mu.Unlock()

						appTargetPath := filepath.Join(*repoDir, appName)

						// If the app file already exists for this version, we skip processing this release and move to the next
						if _, err := os.Stat(appTargetPath); !errors.Is(err, os.ErrNotExist) {
							log.Printf("Already have APK for version %q at %q\n", release.TagName, appTargetPath)
							continue
						}

						log.Printf("Downloading APK %q from release %q to %q", apk.Name, release.TagName, appTargetPath)

						err = downloadAsset(appTargetPath, repo.Owner, repo.Name, apk.ID)
						if err != nil {
							log.Printf("Error while downloading app %q (artifact id %d) from from release %q to %q: %s", repo.GitURL, apk.ID, release.TagName, appTargetPath, err.Error())
							mu.Lock()
							haveError = true
							mu.Unlock()
							break
						}

						log.Printf("Successfully downloaded app for version %q", release.TagName)
						fmt.Printf("::endgroup:App %s\n", app.Name)
						mu.Lock()
						isCommittingNewReleases = true

						if repoAppReleasesMap[repo.GitURL] == nil {
							repoAppReleasesMap[repo.GitURL] = make(map[*apps.Application][]ghcli.Release)
						}
						repoAppReleasesMap[repo.GitURL][&app] = append(repoAppReleasesMap[repo.GitURL][&app], release)
						mu.Unlock()
					}

					if haveError {
						return
					}
				}(app)
			}

			appWg.Wait()

			if isCommittingNewReleases {
				log.Printf("Changes detected for repo: %s", repo.GitURL)
			}

			fmt.Printf("::endgroup::Repo: %s/%s\n", repo.Owner, repo.Name)
		}(repo)
	}

	wg.Wait()

	var commitMsg strings.Builder
	if isCommittingNewReleases {
		log.Printf("New commits detected in at least one repo. Creating commit message with application update details.")
		// Create the commit title with modified repo names. E.g., "Update apps from repo1, repo2".
		repoNames := make([]string, 0, len(repoAppReleasesMap))
		for repoURL := range repoAppReleasesMap {
			repoName := strings.TrimPrefix(repoURL, "https://github.com/")
			repoNames = append(repoNames, repoName)
		}
		commitMsg.WriteString(fmt.Sprintf("Updated apps from %s", strings.Join(repoNames, ", ")))

		// Add newlines before starting commit body
		commitMsg.WriteString("\n\n")

		// Add header for updated repositories
		commitMsg.WriteString("## Updated repositories\n")

		for repoURL, appReleasesMap := range repoAppReleasesMap {

			// Add a h2 header for each unique repo with changes. E.g., "## [bitwarden/android](https://github.com/bitawrden/android)".
			repoFullName := strings.TrimPrefix(repoURL, "https://github.com/")
			commitMsg.WriteString(fmt.Sprintf("## [%s](%s)\n", repoFullName, repoURL))

			// Add h3 header for apps section.
			commitMsg.WriteString("### Apps\n")

			// Add details section for each app. E.g., "## Bitwarden" or "## Bitwarden Beta".
			for application, appReleases := range appReleasesMap {
				commitMsg.WriteString(fmt.Sprintf("####  %s\n\n", application.Name))

				// Add links to each release of the app. E.g., "- [v2024.11.0](https://github.com/bitwarden/android/releases/v2024.11.0)".
				for i, appRelease := range appReleases {
					releaseName := appRelease.Name
					if releaseName == "" {
						releaseName = appRelease.TagName
					}
					releaseTagUrl := appRelease.HTMLURL
					commitMsg.WriteString(fmt.Sprintf("  - [%s](%s)", releaseName, releaseTagUrl))

					// Append "latest" if this is the newest release
					if i == 0 {
						commitMsg.WriteString(" **latest**")
					}
					commitMsg.WriteString("\n")
				}
			}
		}
	} else {
		log.Printf("No new releases detected.")
	}

	if haveError {
		os.Exit(1)
	}

	// Remove APKs that are no longer among the latest processed releases. Without this, every
	// release adds another APK to the repo directory, and the GitHub Pages artifact eventually
	// exceeds its 1 GB size limit. Running this before "fdroid update" drops them from the index too.
	fmt.Println("::group::Pruning stale APKs")
	prunedApks, err := pruneStaleAPKs(*repoDir, apkInfoMap)
	if err != nil {
		log.Fatalf("pruning stale APKs: %s\n", err.Error())
	}
	log.Printf("Pruned %d stale APK(s)", len(prunedApks))
	fmt.Println("::endgroup::Pruning stale APKs")

	if !*debugMode {
		fmt.Println("::group::F-Droid: Creating metadata stubs")
		// Now, we run the fdroid update command
		cmd := exec.Command("fdroid", "update", "--pretty", "--create-metadata", "--delete-unknown")
		cmd.Stderr = os.Stderr
		cmd.Stdout = os.Stdout
		cmd.Stdin = os.Stdin
		cmd.Dir = filepath.Dir(*repoDir)

		log.Printf("Running %q in %s", cmd.String(), cmd.Dir)

		err = cmd.Run()

		if err != nil {
			log.Println("Error while running \"fdroid update -c\":", err.Error())

			fmt.Println("::endgroup::F-Droid: Creating metadata stubs")
			os.Exit(1)
		}
		fmt.Println("::endgroup::F-Droid Creating metadata stubs")
	}

	fmt.Println("Filling in metadata")

	fdroidIndex, err := apps.ReadIndex(fdroidIndexFilePath)
	if err != nil {
		log.Fatalf("reading f-droid repo index: %s\n::endgroup::\n", err.Error())
	}

	walkPath := filepath.Join(filepath.Dir(*repoDir), "metadata")
	err = filepath.WalkDir(walkPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".yml") {
			return err
		}

		pkgname := strings.TrimSuffix(filepath.Base(path), ".yml")

		fmt.Printf("::group::Package %s\n", pkgname)

		return func() error {
			defer fmt.Printf("::endgroup::Package %s\n", pkgname)
			log.Printf("Working on %q", pkgname)

			meta, err := apps.ReadMetaFile(path)
			if err != nil {
				log.Printf("Reading meta file %q: %s", path, err.Error())
				return nil
			}

			latestPackage, ok := fdroidIndex.FindLatestPackage(pkgname)
			if !ok {
				return nil
			}

			log.Printf("The latest version is %q with versionCode %d", latestPackage.VersionName, latestPackage.VersionCode)

			apkInfo, ok := apkInfoMap[latestPackage.ApkName]
			if !ok {
				log.Printf("Cannot find apk info for %q", latestPackage.ApkName)
				return nil
			}

			// Now update with some info
			for _, repo := range reposList {
				if repoHasApp(repo, latestPackage.PackageName) {
					setNonEmpty(meta, "AuthorName", repo.Owner)
					setNonEmpty(meta, "License", repo.License)
					setNonEmpty(meta, "SourceCode", repo.GitURL)
					setNonEmpty(meta, "WebSite", repo.WebSite)
					setNonEmpty(meta, "IssueTracker", repo.IssueTracker)

					summary := repo.Summary
					// See https://f-droid.org/en/docs/Build_Metadata_Reference/#Summary for max length
					const maxSummaryLength = 80
					if len(summary) > maxSummaryLength {
						summary = summary[:maxSummaryLength-3] + "..."

						log.Printf("Truncated summary to length of %d (max length)", len(summary))
					}
					setNonEmpty(meta, "Summary", summary)
					break // Found the repo, no need to continue
				}
			}

			fn := apkInfo.Name
			if fn == "" {
				fn = apkInfo.Id
			}
			setNonEmpty(meta, "Name", fn)
			setNonEmpty(meta, "Description", apkInfo.Description)

			if len(apkInfo.Categories) != 0 {
				meta["Categories"] = apkInfo.Categories
			}

			if len(apkInfo.AntiFeatures) != 0 {
				meta["AntiFeatures"] = strings.Join(apkInfo.AntiFeatures, ",")
			}

			meta["CurrentVersion"] = latestPackage.VersionName
			meta["CurrentVersionCode"] = latestPackage.VersionCode

			log.Printf("Set current version info to versionName=%q, versionCode=%d", latestPackage.VersionName, latestPackage.VersionCode)

			err = apps.WriteMetaFile(path, meta)
			if err != nil {
				log.Printf("Writing meta file %q: %s", path, err.Error())
				return nil
			}

			log.Printf("Updated metadata file %q", path)

			if apkInfo.ReleaseDescription != "" {
				destFilePath := filepath.Join(walkPath, latestPackage.PackageName, "en-US", "changelogs", fmt.Sprintf("%d.txt", latestPackage.VersionCode))

				err = os.MkdirAll(filepath.Dir(destFilePath), os.ModePerm)
				if err != nil {
					log.Printf("Creating directory for changelog file %q: %s", destFilePath, err.Error())
					return nil
				}

				err = os.WriteFile(destFilePath, []byte(apkInfo.ReleaseDescription), os.ModePerm)
				if err != nil {
					log.Printf("Writing changelog file %q: %s", destFilePath, err.Error())
					return nil
				}

				log.Printf("Wrote release notes to %q", destFilePath)
			}

			// Find the repo for this package
			var repoForPackage *apps.Repo
			for _, repo := range reposList {
				if repoHasApp(repo, latestPackage.PackageName) {
					repoForPackage = &repo
					break
				}
			}
			if repoForPackage == nil {
				log.Printf("Could not find repo for package %s", latestPackage.PackageName)
				return nil
			}

			log.Printf("Cloning git repository to search for screenshots")

			gitRepoPath, err := git.CloneRepo(repoForPackage.GitURL)
			if err != nil {
				log.Printf("Cloning git repo from %q: %s", repoForPackage.GitURL, err.Error())
				return nil
			}
			defer os.RemoveAll(gitRepoPath)

			metadata, err := apps.FindMetadata(gitRepoPath)
			if err != nil {
				log.Printf("finding metadata in git repo %q: %s", gitRepoPath, err.Error())
				return nil
			}

			log.Printf("Found %d screenshots", len(metadata.Screenshots))

			screenshotsPath := filepath.Join(walkPath, latestPackage.PackageName, "en-US", "phoneScreenshots")

			_ = os.RemoveAll(screenshotsPath)

			var sccounter int = 1
			for _, sc := range metadata.Screenshots {
				var ext = filepath.Ext(sc)
				if ext == "" {
					log.Printf("Invalid: screenshot file extension is empty for %q", sc)
					continue
				}

				var newFilePath = filepath.Join(screenshotsPath, fmt.Sprintf("%d%s", sccounter, ext))

				err = os.MkdirAll(filepath.Dir(newFilePath), os.ModePerm)
				if err != nil {
					log.Printf("Creating directory for screenshot file %q: %s", newFilePath, err.Error())
					return nil
				}

				err = file.Move(sc, newFilePath)
				if err != nil {
					log.Printf("Moving screenshot file %q to %q: %s", sc, newFilePath, err.Error())
					return nil
				}

				log.Printf("Wrote screenshot to %s", newFilePath)

				sccounter++
			}

			toRemovePaths = append(toRemovePaths, screenshotsPath)

			return nil
		}()
	})

	if err != nil {
		log.Printf("Error while walking metadata: %s", err.Error())

		os.Exit(1)
	}

	if !*debugMode {
		fmt.Println("::group::F-Droid: Reading updated metadata")

		// Now, we run the fdroid update command again to regenerate the index with our new metadata
		cmd := exec.Command("fdroid", "update", "--pretty", "--delete-unknown")
		cmd.Stderr = os.Stderr
		cmd.Stdout = os.Stdout
		cmd.Stdin = os.Stdin
		cmd.Dir = filepath.Dir(*repoDir)

		log.Printf("Running %q in %s", cmd.String(), cmd.Dir)

		err = cmd.Run()
		if err != nil {
			log.Println("Error while running \"fdroid update -c\":", err.Error())

			fmt.Println("::endgroup::F-Droid: Reading updated metadata")
			os.Exit(1)
		}
		fmt.Println("::endgroup::F-Droid: Reading updated metadata")
	}

	fmt.Println("::group::Assessing changes")

	// Now at the end, we read the index again
	fdroidIndex, err = apps.ReadIndex(fdroidIndexFilePath)
	if err != nil {
		log.Fatalf("reading f-droid repo index: %s\n::endgroup::\n", err.Error())
	}

	// Now we can remove all paths that were marked for doing so

	for _, rmpath := range toRemovePaths {
		err = os.RemoveAll(rmpath)
		if err != nil {
			log.Fatalf("removing path %q: %s\n", rmpath, err.Error())
		}
	}

	// We can now generate the README file
	readmePath := filepath.Join(filepath.Dir(filepath.Dir(*repoDir)), "README.md")
	err = md.RegenerateReadme(readmePath, fdroidIndex)
	if err != nil {
		log.Fatalf("error generating %q: %s\n", readmePath, err.Error())
	}

	cpath, hasSignificantChanges := apps.HasSignificantChanges(initialFdroidIndex, fdroidIndex)
	if hasSignificantChanges {
		log.Printf("The index %q had a significant change at JSON path %q", fdroidIndexFilePath, cpath)
		// If there were no new releases, we add a commit title indicating the index has changes.
		if !isCommittingNewReleases {
			commitMsg.WriteString("Automatic index update\n\n")
		}
	} else {
		log.Printf("The index files didn't change significantly")
		if !isCommittingNewReleases {
			log.Printf("No new releases detected either. Exiting with code 2.")
			os.Exit(2)
		}
	}

	changedFiles, err := git.GetChangedFileNames(*repoDir)
	if err != nil {
		log.Fatalf("getting changed files: %s\n::endgroup::\n", err.Error())
	}

	// If only the index files changed, we ignore the commit
	var modifiedFiles []string
	for _, fname := range changedFiles {
		if !strings.Contains(fname, "index") {
			hasSignificantChanges = true
			modifiedFiles = append(modifiedFiles, fname)
			log.Printf("File %q is a significant change", fname)
		}
	}

	// If there were modified files, we add them to the commit message
	if len(modifiedFiles) > 0 {

		// If there were new releases, we add a header to separate metadata changes.
		if isCommittingNewReleases {
			commitMsg.WriteString("## Metadata updates:\n\n")
		}
		commitMsg.WriteString("We performed updates to repository metadata files.\n")
		commitMsg.WriteString("<details>\n<summary>See what changed</summary>\n\n")
		for _, fname := range modifiedFiles {
			commitMsg.WriteString(fmt.Sprintf("  - %s\n", fname))
		}
		commitMsg.WriteString("</details>\n")
	}

	if haveError {
		os.Exit(1)
	}

	fmt.Println("::endgroup::Assessing changes")

	// If we don't have any significant changes, we report it with exit code 2.
	if !hasSignificantChanges {
		os.Exit(2)
	}

	// Otherwise, we write the commit message and exit with code 0.

	// Create a temporary commit message file.
	tempFile, err := os.Create(*commitMsgFile)
	if err != nil {
		log.Fatalf("Error creating commit message file: %v", err)
	}
	defer tempFile.Close()
	log.Printf("Commit message file created: %s", *commitMsgFile)

	// Write the commit message to the file.
	_, err = tempFile.WriteString(commitMsg.String())
	if err != nil {
		log.Printf("Error writing commit message file: %s", err)
	} else {
		log.Printf("Commit message written to %s\n%s", *commitMsgFile, commitMsg.String())
	}
}

func getRepositoryReleases(repo apps.Repo) (error, []ghcli.Release) {
	log.Printf("Looking up %s/%s on GitHub", repo.Owner, repo.Name)
	gitHubRepo, err := ghcli.GetRepo(repo.Owner, repo.Name)
	if err != nil {
		log.Printf("Error while looking up repo: %s", err.Error())
	} else {
		repo.Summary = gitHubRepo.Description

		if gitHubRepo.License != "" {
			repo.License = gitHubRepo.License
		}

		log.Printf("Data from GitHub: summary=%q, license=%q", repo.Summary, repo.License)
	}

	releases, err := ghcli.ListReleases(repo.Owner, repo.Name)
	return err, releases
}

func setNonEmpty(m map[string]interface{}, key string, value string) {
	if value != "" || m[key] == "Unknown" {
		m[key] = value

		log.Printf("Set %s to %q", key, value)
	}
}

// downloadAsset downloads a release asset to targetFile via a temp file, so a failed
// or truncated download is never kept.
func downloadAsset(targetFile, owner, name string, assetID int64) error {
	targetTemp := targetFile + ".tmp"

	f, err := os.Create(targetTemp)
	if err != nil {
		return err
	}

	err = ghcli.DownloadAsset(owner, name, assetID, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(targetTemp)
		return err
	}

	return os.Rename(targetTemp, targetFile)
}

// pruneStaleAPKs deletes every APK in repoDir whose file name is not a key of keep, and returns
// the names of the deleted files. If keep is empty, nothing is deleted, so that an empty or failed
// release lookup can never wipe the repository.
func pruneStaleAPKs(repoDir string, keep map[string]apps.Application) ([]string, error) {
	if len(keep) == 0 {
		log.Printf("No current APKs were identified, skipping pruning")
		return nil, nil
	}

	entries, err := os.ReadDir(repoDir)
	if err != nil {
		return nil, err
	}

	var removed []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(name), ".apk") {
			continue
		}
		if _, ok := keep[name]; ok {
			continue
		}

		log.Printf("Removing stale APK %q", name)
		if err := os.Remove(filepath.Join(repoDir, name)); err != nil {
			return removed, err
		}
		removed = append(removed, name)
	}

	return removed, nil
}

func repoHasApp(repo apps.Repo, packageName string) bool {
	for _, app := range repo.Applications {
		if app.PackageName == packageName {
			return true
		}
	}
	return false
}
