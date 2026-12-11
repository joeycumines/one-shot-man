//go:build windows

package exec

import (
	osexec "os/exec"
	"testing"
)

// TestSetProcAttrCmdExeUsesRawCommandLine pins the cmd.exe command-line
// contract: the shell command must reach cmd.exe verbatim so its own quoting
// (for example `cd /d "C:\dir" && "exe" arg`) survives. Go's default escaping
// targets CommandLineToArgvW and corrupts such compound commands.
//
// SysProcAttr.CmdLine replaces the whole line CreateProcess passes the child,
// so it must still begin with the program-name token; only the arguments after
// it are cmd.exe's own to parse.
func TestSetProcAttrCmdExeUsesRawCommandLine(t *testing.T) {
	const shellCmd = `cd /d "C:\Users\runner\AppData\Local\Temp\osm-verify-x" && "C:\Program Files\osm.exe" -test.run=TestX`

	for _, name := range []string{"cmd.exe", `C:\Windows\System32\cmd.exe`, `C:\Windows\System32\CMD.EXE`, "cmd"} {
		t.Run(name, func(t *testing.T) {
			cmd := osexec.CommandContext(t.Context(), name, "/C", shellCmd)
			setProcAttr(cmd)
			if cmd.SysProcAttr == nil {
				t.Fatal("setProcAttr left SysProcAttr nil")
			}
			// Args[0] is the program name exactly as the caller passed it, so
			// the raw line keeps it as the first token and adds the arguments
			// unmodified.
			want := name + " /C " + shellCmd
			if got := cmd.SysProcAttr.CmdLine; got != want {
				t.Fatalf("CmdLine = %q, want the raw command line %q", got, want)
			}
		})
	}

	// A non-cmd program keeps Go's argument escaping (CmdLine stays empty).
	t.Run("other program", func(t *testing.T) {
		cmd := osexec.CommandContext(t.Context(), "where.exe", "git")
		setProcAttr(cmd)
		if cmd.SysProcAttr == nil {
			t.Fatal("setProcAttr left SysProcAttr nil")
		}
		if cmd.SysProcAttr.CmdLine != "" {
			t.Fatalf("CmdLine = %q for a non-cmd program, want empty", cmd.SysProcAttr.CmdLine)
		}
	})

	// The program-name token is escaped with CommandLineToArgvW rules, so a
	// cmd.exe path containing spaces still arrives as one token even though
	// everything after it is raw. Only the token is quoted; the shell command
	// is untouched.
	t.Run("program path with spaces", func(t *testing.T) {
		const name = `C:\Program Files\cmd.exe`
		cmd := osexec.CommandContext(t.Context(), name, "/C", shellCmd)
		setProcAttr(cmd)
		if cmd.SysProcAttr == nil {
			t.Fatal("setProcAttr left SysProcAttr nil")
		}
		want := `"` + name + `"` + " /C " + shellCmd
		if got := cmd.SysProcAttr.CmdLine; got != want {
			t.Fatalf("CmdLine = %q, want the quoted program name %q", got, want)
		}
	})
}
