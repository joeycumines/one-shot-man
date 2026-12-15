package command

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/joeycumines/one-shot-man/internal/selfupdate"
)

// updateHTTPTimeout bounds each HTTP request (release metadata, checksum,
// archive) so a stalled connection on a remote host cannot hang the
// command indefinitely.
const updateHTTPTimeout = 15 * time.Minute

// UpdateCommand replaces the running osm binary with the latest release.
type UpdateCommand struct {
	*BaseCommand
	version string
	// updater builds the updater for a run; tests replace it to point at a
	// fake release server and a scratch target.
	updater func() (selfupdate.Updater, error)
}

// NewUpdateCommand creates the update command. version is the running
// binary's version, used for reporting and the User-Agent.
func NewUpdateCommand(version string) *UpdateCommand {
	c := &UpdateCommand{
		BaseCommand: NewBaseCommand(
			"update",
			"Install the latest osm release over this binary",
			"update",
		),
		version: version,
	}
	c.updater = c.defaultUpdater
	return c
}

func (c *UpdateCommand) defaultUpdater() (selfupdate.Updater, error) {
	target, err := selfupdate.Executable()
	if err != nil {
		return selfupdate.Updater{}, err
	}
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	return selfupdate.Updater{
		Source: selfupdate.Source{
			HTTP:      &http.Client{Timeout: updateHTTPTimeout},
			APIBase:   selfupdate.DefaultAPIBase,
			Repo:      selfupdate.DefaultRepo,
			Token:     token,
			UserAgent: "osm/" + c.version,
		},
		Target: target,
		GOOS:   runtime.GOOS,
		GOARCH: runtime.GOARCH,
		Verify: selfupdate.VerifyVersion,
	}, nil
}

// Execute installs the latest release.
func (c *UpdateCommand) Execute(args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 {
		_, _ = fmt.Fprintf(stderr, "unexpected arguments: %v\n", args)
		return &SilentError{Err: fmt.Errorf("%w: %v", ErrUnexpectedArguments, args)}
	}
	u, err := c.updater()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	_, _ = fmt.Fprintf(stderr, "Updating osm %s at %s\n", c.version, u.Target)
	res, err := u.Run(ctx)
	if err != nil {
		return fmt.Errorf("update failed: %w", err)
	}
	_, _ = fmt.Fprintf(stdout, "Installed %s: %s\n", res.Tag, res.Version)
	return nil
}
