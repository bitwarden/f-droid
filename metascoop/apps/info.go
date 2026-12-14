package apps

import (
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
	"metascoop/ghcli"
)

func FindAPK(release ghcli.Release, filename string) *ghcli.ReleaseAsset {
	for i := range release.Assets {
		asset := &release.Assets[i]
		if asset.State != "uploaded" {
			continue
		}

		if asset.Name == filename {
			return asset
		}
	}

	return nil
}

func GenerateReleaseFilename(appName string, tagName string) string {
	var normalName = fmt.Sprintf("%s_%s.apk", appName, tagName)

	var tc = transform.Chain(norm.NFD, runes.Remove(runes.Predicate(func(r rune) bool {
		return unicode.Is(unicode.Mn, r)
	})), norm.NFC)

	cleaned, _, err := transform.String(tc, normalName)
	if err != nil {
		cleaned = normalName
	}

	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return '_'
		}
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		if r == '_' || r == '-' || r == '.' {
			return r
		}
		return -1
	}, cleaned)
}
