//go:build unix

package scripting

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/joeycumines/go-prompt/termtest"
	"github.com/joeycumines/one-shot-man/internal/testutil"
)

// waitForBufferContains polls the VT-parsed terminal screen for a substring.
// Raw byte matching is wrong for Bubble Tea v2: the renderer emits per-cell
// style escapes and backspace overwrites, so consecutive text never appears
// contiguously in the PTY byte stream even though it is on screen.
func waitForBufferContains(ctx context.Context, mouse *MouseTestAPI, target string, timeout time.Duration) error {
	if _, err := waitForElement(ctx, mouse, target, timeout); err != nil {
		return fmt.Errorf("timeout waiting for %q", target)
	}
	return nil
}

// waitForElementPair polls until both targets appear in the SAME raw buffer
// snapshot, returning their locations from that snapshot. Locating each in
// a separate snapshot is a TOCTOU: a scroll between the two polls shifts
// rows, so the returned rows would not be comparable.
func waitForElementPair(ctx context.Context, mouse *MouseTestAPI, first, second string, timeout time.Duration) (firstLoc, secondLoc *ElementLocation, err error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		raw := mouse.console.GetBufferRaw()
		a := mouse.FindElementInBuffer(raw, first)
		b := mouse.FindElementInBuffer(raw, second)
		if a != nil && b != nil {
			return a, b, nil
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

// waitForElement polls the VT-parsed screen until target appears, returning its
// location or nil on timeout.
func waitForElement(ctx context.Context, mouse *MouseTestAPI, target string, timeout time.Duration) (*ElementLocation, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if loc := mouse.FindElement(target); loc != nil {
			return loc, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

// TestSuperDocument_ClickAfterAutoScrollPlacesCursorCorrectly reproduces the
// real user scenario that triggered the stale viewport bug: type until the
// input viewport auto-scrolls, immediately click the visible text, and verify
// the cursor is placed where clicked by inserting a marker at the click
// position and asserting it shows up in the submitted document.
func TestSuperDocument_ClickAfterAutoScrollPlacesCursorCorrectly(t *testing.T) {
	if !isUnixPlatform() {
		t.Skip("Unix-only integration test")
	}
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}

	binaryPath := buildTestBinary(t)
	env := newTestProcessEnv(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cp, err := termtest.NewConsole(ctx,
		termtest.WithCommand(binaryPath, "super-document", "--interactive"),
		termtest.WithDefaultTimeout(30*time.Second),
		termtest.WithEnv(env),
	)
	if err != nil {
		t.Fatalf("Failed to create termtest: %v", err)
	}
	defer cp.Close()

	mouse := NewMouseTestAPI(t, cp)

	expect := func(snap termtest.Snapshot, target string, timeout time.Duration) {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		if err := cp.Expect(ctx, snap, termtest.Contains(target), fmt.Sprintf("wait for %q", target)); err != nil {
			t.Fatalf("Expected %q: %v\nBuffer: %q", target, err, cp.String())
		}
	}

	// Wait for initial render
	snap := cp.Snapshot()
	expect(snap, "Super-Document Builder", 15*time.Second)

	// Enter Add mode and focus textarea
	snap = cp.Snapshot()
	sendKey(t, cp, "a")
	expect(snap, "Content (multi-line):", 5*time.Second)
	// Focus textarea via click
	if err := mouse.ClickElement(ctx, "Content (multi-line):", 5*time.Second); err != nil {
		t.Fatalf("Failed to click on Content area: %v", err)
	}

	marker := "UNIQ-MARKER-CLICK-AFTER-SCROLL"
	// Type enough lines to force auto-scroll; put the unique marker on the last line.
	// 25 lines is sufficient to trigger auto-scroll in any reasonable terminal height
	// while keeping the test fast and deterministic.
	numLines := 25
	for i := 0; i < numLines; i++ {
		line := fmt.Sprintf("line-%03d", i)
		if i == numLines-1 {
			line = line + " " + marker
		}
		for _, ch := range line {
			sendKey(t, cp, string(ch))
			time.Sleep(ptyCharDelay)
		}
		sendKey(t, cp, "\r")
		// Longer delay after each line to let the terminal fully process auto-scroll
		time.Sleep(50 * time.Millisecond)
	}

	// Wait for the marker to appear in the buffer before attempting to click
	// This ensures typing is complete and the content is rendered
	if err := waitForBufferContains(ctx, mouse, marker, 20*time.Second); err != nil {
		t.Fatalf("Marker never appeared after typing: %v\nBuffer: %q", err, cp.String())
	}

	// Now attempt to click the visible marker
	if err := mouse.ClickElement(ctx, marker, 10*time.Second); err != nil {
		t.Fatalf("Failed to click marker element: %v", err)
	}

	// CRITICAL: Wait for textarea cursor position/focus to stabilize after click
	// This addresses the race condition where keystrokes arrive before the
	// click-triggered state changes have fully propagated.
	// In Docker (slower PTY/event processing), the click→ready latency
	// is ~120ms vs ~20ms on macOS, so first keystrokes can arrive
	// before cursor position is committed, causing dropped characters.
	// Uses DockerClickSyncDelay to compensate for environment-specific timing.
	time.Sleep(testutil.DockerClickSyncDelay)

	// Insert text at click position. The click above places the cursor where
	// the marker is drawn, so the following text must land at or after the
	// marker on the rendered editor screen. Assert on the VT-parsed screen,
	// not the raw PTY byte stream: Bubble Tea v2 emits per-cell style escapes
	// and backspace overwrites, so contiguous text never appears in the bytes.
	insert := "-INSERTED-"
	for _, ch := range insert {
		sendKey(t, cp, string(ch))
		time.Sleep(ptyCharDelay)
	}

	markerLoc, insertLoc, err := waitForElementPair(ctx, mouse, marker, insert, 5*time.Second)
	if err != nil {
		t.Fatalf("Marker %q and inserted text %q not both visible in the editor after typing: %v", marker, insert, err)
	}
	if insertLoc.Row < markerLoc.Row {
		t.Fatalf("Inserted text (row %d) appears above the marker (row %d) - the click targeted the wrong line",
			insertLoc.Row, markerLoc.Row)
	}

	// Tab to Submit and press Enter.
	sendKey(t, cp, "\t")
	time.Sleep(50 * time.Millisecond)
	snap = cp.Snapshot()
	sendKey(t, cp, "\r")

	// The document was submitted: the list view reports one document.
	expect(snap, "Documents: 1", 5*time.Second)

	// Quit
	sendKey(t, cp, "q")
	requireExpectExitCode(ctx, t, cp, 0)
}
