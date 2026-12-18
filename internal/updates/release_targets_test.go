package updates

import "testing"

func TestDesktopTargetAndAssetSelectionAllSixTargets(t *testing.T) {
	targetCases := []struct {
		goos, goarch string
		want         string
	}{
		{"darwin", "arm64", "macos_arm64"},
		{"darwin", "amd64", "macos_x64"},
		{"windows", "amd64", "windows_x64"},
		{"windows", "arm64", "windows_arm64"},
		{"linux", "amd64", "linux_x64"},
		{"linux", "arm64", "linux_arm64"},
		{"plan9", "amd64", ""},
	}
	for _, tc := range targetCases {
		if got := DesktopTarget(tc.goos, tc.goarch); got != tc.want {
			t.Errorf("DesktopTarget(%q, %q) = %q, want %q", tc.goos, tc.goarch, got, tc.want)
		}
	}

	assets := []ReleaseAsset{
		{Name: "NativeIDEA-0.2.0-macos_arm64.dmg", DownloadURL: "https://example.test/macos_arm64.dmg"},
		{Name: "NativeIDEA-0.2.0-macos_x64.dmg", DownloadURL: "https://example.test/macos_x64.dmg"},
		{Name: "NativeIDEA-0.2.0-windows_x64.zip", DownloadURL: "https://example.test/windows_x64.zip"},
		{Name: "NativeIDEA-0.2.0-windows_x64.exe", DownloadURL: "https://example.test/windows_x64.exe"},
		{Name: "NativeIDEA-0.2.0-windows_arm64.msix", DownloadURL: "https://example.test/windows_arm64.msix"},
		{Name: "NativeIDEA-0.2.0-windows_arm64.exe", DownloadURL: "https://example.test/windows_arm64.exe"},
		{Name: "NativeIDEA-0.2.0-linux_x64.AppImage", DownloadURL: "https://example.test/linux_x64.AppImage"},
		{Name: "NativeIDEA-0.2.0-linux_x64.AppImage.zsync", DownloadURL: "https://example.test/linux_x64.AppImage.zsync"},
		{Name: "NativeIDEA-0.2.0-linux_x64.pkg.tar.gz", DownloadURL: "https://example.test/linux_x64.pkg.tar.gz"},
		{Name: "NativeIDEA-0.2.0-linux_x64.deb", DownloadURL: "https://example.test/linux_x64.deb"},
		{Name: "NativeIDEA-0.2.0-linux_arm64.AppImage", DownloadURL: "https://example.test/linux_arm64.AppImage"},
		{Name: "NativeIDEA-0.2.0-linux_arm64.AppImage.zsync", DownloadURL: "https://example.test/linux_arm64.AppImage.zsync"},
		{Name: "checksums.txt", DownloadURL: "https://example.test/checksums.txt"},
	}

	selectionCases := []struct {
		goos, goarch string
		wantName     string
	}{
		{"darwin", "arm64", "NativeIDEA-0.2.0-macos_arm64.dmg"},
		{"darwin", "amd64", "NativeIDEA-0.2.0-macos_x64.dmg"},
		{"windows", "amd64", "NativeIDEA-0.2.0-windows_x64.zip"},
		{"windows", "arm64", "NativeIDEA-0.2.0-windows_arm64.msix"},
		{"linux", "amd64", "NativeIDEA-0.2.0-linux_x64.AppImage"},
		{"linux", "arm64", "NativeIDEA-0.2.0-linux_arm64.AppImage"},
	}
	for _, tc := range selectionCases {
		got, err := SelectAsset(assets, tc.goos, tc.goarch)
		if err != nil {
			t.Fatalf("SelectAsset(%s/%s) error = %v", tc.goos, tc.goarch, err)
		}
		if got.Name != tc.wantName {
			t.Errorf("SelectAsset(%s/%s) = %q, want %q", tc.goos, tc.goarch, got.Name, tc.wantName)
		}
	}

	// Verify compound x86_64 and x86-64 asset names match amd64 after token splitting.
	x86Assets := []ReleaseAsset{
		{Name: "NativeIDEA-0.2.0-linux-x86_64.AppImage.zsync", DownloadURL: "https://example.test/zsync"},
		{Name: "NativeIDEA-0.2.0-linux-x86_64.AppImage", DownloadURL: "https://example.test/appimage"},
		{Name: "NativeIDEA-0.2.0-windows-x86-64.zip", DownloadURL: "https://example.test/winzip"},
	}
	gotLinux, err := SelectAsset(x86Assets, "linux", "amd64")
	if err != nil || gotLinux.Name != "NativeIDEA-0.2.0-linux-x86_64.AppImage" {
		t.Fatalf("SelectAsset(linux/amd64 x86_64) = %q, %v", gotLinux.Name, err)
	}
	gotWin, err := SelectAsset(x86Assets, "windows", "amd64")
	if err != nil || gotWin.Name != "NativeIDEA-0.2.0-windows-x86-64.zip" {
		t.Fatalf("SelectAsset(windows/amd64 x86-64) = %q, %v", gotWin.Name, err)
	}
}
