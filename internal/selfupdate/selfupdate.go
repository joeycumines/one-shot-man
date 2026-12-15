// Package selfupdate replaces the running osm binary with the latest
// GitHub release build for the same OS and architecture.
//
// The flow is: query the latest published release, download the platform
// archive, verify it against the release's .sha256 sidecar, extract the
// binary, stage it beside the installed binary, smoke-test it, and swap it
// into place. Nothing touches the installed binary until every earlier step
// has succeeded.
package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
)

// Updater installs the latest release over Target.
type Updater struct {
	// Source resolves and downloads releases.
	Source Source
	// Target is the resolved path of the binary to replace.
	Target string
	// GOOS and GOARCH select the release asset.
	GOOS, GOARCH string
	// Verify smoke-tests the staged binary and returns its version line.
	Verify func(ctx context.Context, path string) (string, error)
}

// Result describes a completed update.
type Result struct {
	// Tag is the installed release tag.
	Tag string
	// Version is the version line the installed binary reported.
	Version string
}

// Run performs the update.
func (u Updater) Run(ctx context.Context) (res Result, err error) {
	rel, err := u.Source.Latest(ctx)
	if err != nil {
		return Result{}, err
	}
	name := AssetName(rel.Tag, u.GOOS, u.GOARCH)
	if _, err := rel.Asset(name); err != nil {
		return Result{}, fmt.Errorf("%w (no build for %s/%s; if %s was just published its assets may still be uploading, retry shortly)", err, u.GOOS, u.GOARCH, rel.Tag)
	}
	dir, err := os.MkdirTemp("", "osm-update-*")
	if err != nil {
		return Result{}, fmt.Errorf("create download directory: %w", err)
	}
	defer func() {
		if rerr := os.RemoveAll(dir); rerr != nil {
			err = errors.Join(err, fmt.Errorf("remove download directory: %w", rerr))
		}
	}()
	archive, err := u.Source.Download(ctx, rel, name, dir)
	if err != nil {
		return Result{}, err
	}
	var version string
	err = Install(ctx, u.Target, u.GOOS,
		func(w io.Writer) error { return ExtractBinary(archive, u.GOOS, w) },
		func(ctx context.Context, path string) error {
			v, err := u.Verify(ctx, path)
			version = v
			return err
		},
	)
	if err != nil {
		return Result{}, err
	}
	return Result{Tag: rel.Tag, Version: version}, nil
}
