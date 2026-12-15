package selfupdate

// The release asset contract is defined by go-release-action's release.sh,
// which .github/workflows/release.yml drives with binary_name "osm", the
// default compress_assets mode, and sha256sum enabled:
//
//   - archive name: <binary>-<tag>-<goos>-<goarch>, plus ".zip" for windows
//     and ".tar.gz" for every other GOOS;
//   - archive layout: the binary (with ".exe" on windows) sits at the archive
//     root, next to the extra_files (LICENSE, README.md);
//   - checksum: a sibling asset named <archive>.sha256 holding the lowercase
//     hex SHA-256 of the archive.
//
// Changing any of these in the workflow breaks `osm update` for every
// installed binary, so the workflow and this file must move together.

// binaryBase is the binary_name passed to go-release-action.
const binaryBase = "osm"

// checksumSuffix names the sha256sum sidecar of an archive asset.
const checksumSuffix = ".sha256"

// BinaryName returns the executable file name for goos.
func BinaryName(goos string) string {
	if goos == "windows" {
		return binaryBase + ".exe"
	}
	return binaryBase
}

// AssetName returns the release archive name for tag and platform.
func AssetName(tag, goos, goarch string) string {
	name := binaryBase + "-" + tag + "-" + goos + "-" + goarch
	if goos == "windows" {
		return name + ".zip"
	}
	return name + ".tar.gz"
}
