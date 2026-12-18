package updates

import "testing"

func TestStableVsNightlyChannelFiltering(t *testing.T) {
	rawJSON := []byte(`[
		{
			"tag_name": "v0.1.58",
			"name": "NativeIDEA 0.1.58",
			"prerelease": false,
			"draft": false,
			"assets": [
				{"name": "NativeIDEA-0.1.58-macos-arm64.tar.gz", "browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.1.58/NativeIDEA-0.1.58-macos-arm64.tar.gz"}
			]
		},
		{
			"tag_name": "v0.1.59-nightly.20261209",
			"name": "Nightly 2026-12-09",
			"prerelease": true,
			"draft": false,
			"assets": [
				{"name": "NativeIDEA-0.1.59-nightly-macos-arm64.tar.gz", "browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.1.59-nightly.20261209/NativeIDEA-0.1.59-nightly-macos-arm64.tar.gz"}
			]
		}
	]`)

	releases, err := ParseReleasesJSON(rawJSON)
	if err != nil {
		t.Fatalf("ParseReleasesJSON: %v", err)
	}
	if len(releases) != 2 {
		t.Fatalf("len(releases) = %d, want 2", len(releases))
	}
	if releases[0].Channel != ChannelStable || releases[1].Channel != ChannelNightly {
		t.Fatalf("channels = %q, %q", releases[0].Channel, releases[1].Channel)
	}

	// On Stable channel running 0.1.58: nightly pre-release is excluded -> up to date.
	stableRes, err := SelectRelease(releases, "0.1.58", ChannelStable, "darwin", "arm64")
	if err != nil {
		t.Fatalf("SelectRelease stable: %v", err)
	}
	if stableRes.Status != StatusUpToDate || stableRes.Latest == nil || stableRes.Latest.Version != "0.1.58" {
		t.Fatalf("stable result = %+v", stableRes)
	}

	// On Nightly channel running 0.1.58: nightly pre-release is selected as update available!
	nightlyRes, err := SelectRelease(releases, "0.1.58", ChannelNightly, "darwin", "arm64")
	if err != nil {
		t.Fatalf("SelectRelease nightly: %v", err)
	}
	if nightlyRes.Status != StatusUpdateAvailable || nightlyRes.Latest == nil || nightlyRes.Latest.Version != "0.1.59-nightly.20261209" {
		t.Fatalf("nightly result = %+v", nightlyRes)
	}
}
