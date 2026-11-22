//go:build windows

package pty

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestSpawnConPTY_ResolvesLifecycleBeforeAllocating(t *testing.T) {
	names := []string{"CreatePseudoConsole", "ResizePseudoConsole", "ClosePseudoConsole"}
	for _, missing := range names {
		for _, cause := range []error{windows.ERROR_PROC_NOT_FOUND, windows.ERROR_CALL_NOT_IMPLEMENTED, windows.ERROR_ACCESS_DENIED} {
			t.Run(fmt.Sprintf("%s/%v", missing, cause), func(t *testing.T) {
				var found []string
				allocated := false
				lookupErr := &windows.DLLError{Err: cause, ObjName: missing, Msg: "native procedure lookup failed"}
				proc, err := spawnConPTY(context.Background(), SpawnConfig{Command: "unused.exe"}, func(name string) error {
					found = append(found, name)
					if name == missing {
						return lookupErr
					}
					return nil
				}, func(*windows.Handle, *windows.Handle, *windows.SecurityAttributes, uint32) error {
					allocated = true
					return errors.New("pipe allocation must not run")
				})
				if proc != nil || allocated || !errors.Is(err, lookupErr) || !errors.Is(err, cause) || !strings.Contains(err.Error(), missing) {
					t.Fatalf("lookup failure lost its boundary or cause: proc=%v allocated=%t error=%v lookups=%v", proc, allocated, err, found)
				}
				want := conPTYProbeUnavailable
				if cause == windows.ERROR_ACCESS_DENIED {
					want = conPTYProbeFailure
				}
				if verdict, _ := classifyConPTYAttempt(conPTYProbeAttempt{spawnErr: err}); verdict != want {
					t.Fatalf("lookup failure classified as %v, want %v", verdict, want)
				}
			})
		}
	}

	t.Run("available", func(t *testing.T) {
		var found []string
		allocations := 0
		allocationErr := errors.New("stop at first pipe allocation")
		proc, err := spawnConPTY(context.Background(), SpawnConfig{Command: "unused.exe"}, func(name string) error {
			found = append(found, name)
			return nil
		}, func(*windows.Handle, *windows.Handle, *windows.SecurityAttributes, uint32) error {
			allocations++
			if !reflect.DeepEqual(found, names) {
				t.Errorf("allocated a pipe before resolving every lifecycle procedure: %v", found)
			}
			return allocationErr
		})
		if proc != nil || allocations != 1 || !errors.Is(err, allocationErr) {
			t.Fatalf("available API did not reach pipe allocation exactly once: proc=%v count=%d err=%v", proc, allocations, err)
		}
	})
}

func TestBuildCommandLineQuotesExecutableWithoutArguments(t *testing.T) {
	got := buildCommandLine(`C:\Users\under user\AppData\Local\Temp\helper.exe`, nil)
	if !strings.HasPrefix(got, `"C:\Users\under user\AppData\Local\Temp\helper.exe"`) {
		t.Fatalf("buildCommandLine returned unquoted executable path: %q", got)
	}
}

func TestBuildCommandLineEscapesArguments(t *testing.T) {
	got := buildCommandLine(`C:\Users\under user\helper.exe`, []string{"hello world"})
	if !strings.HasPrefix(got, `"C:\Users\under user\helper.exe"`) || !strings.Contains(got, `"hello world"`) {
		t.Fatalf("buildCommandLine did not escape executable and argument: %q", got)
	}
}
