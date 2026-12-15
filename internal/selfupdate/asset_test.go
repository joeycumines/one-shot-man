package selfupdate

import "testing"

// TestAssetName pins the go-release-action naming contract for every
// platform the release workflow builds.
func TestAssetName(t *testing.T) {
	for _, tc := range []struct{ goos, goarch, want string }{
		{"linux", "386", "osm-v1.2.3-linux-386.tar.gz"},
		{"linux", "amd64", "osm-v1.2.3-linux-amd64.tar.gz"},
		{"linux", "arm64", "osm-v1.2.3-linux-arm64.tar.gz"},
		{"darwin", "amd64", "osm-v1.2.3-darwin-amd64.tar.gz"},
		{"darwin", "arm64", "osm-v1.2.3-darwin-arm64.tar.gz"},
		{"windows", "386", "osm-v1.2.3-windows-386.zip"},
		{"windows", "amd64", "osm-v1.2.3-windows-amd64.zip"},
		{"windows", "arm64", "osm-v1.2.3-windows-arm64.zip"},
	} {
		if got := AssetName("v1.2.3", tc.goos, tc.goarch); got != tc.want {
			t.Errorf("AssetName(%s/%s) = %q, want %q", tc.goos, tc.goarch, got, tc.want)
		}
	}
	if got := BinaryName("windows"); got != "osm.exe" {
		t.Errorf("BinaryName(windows) = %q", got)
	}
	if got := BinaryName("linux"); got != "osm" {
		t.Errorf("BinaryName(linux) = %q", got)
	}
}
