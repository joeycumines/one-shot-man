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
func TestSetProcAttrCmdExeUsesRawCommandLine(t *testing.T) {
	const shellCmd = `cd /d "C:\Users\runner\AppData\Local\Temp\osm-verify-x" && "C:\Program Files\osm.exe" -test.run=TestX`

	for _, name := range []string{"cmd.exe", `C:\Windows\System32\cmd.exe`, `C:\Windows\System32\CMD.EXE`, "cmd"} {
		t.Run(name, func(t *testing.T) {
			cmd := osexec.CommandContext(t.Context(), name, "/C", shellCmd)
			setProcAttr(cmd)
			if cmd.SysProcAttr == nil {
				t.Fatal("setProcAttr left SysProcAttr nil")
			}
			if got := cmd.SysProcAttr.CmdLine; got != "/C "+shellCmd {
				t.Fatalf("CmdLine = %q, want the raw command line %q", got, "/C "+shellCmd)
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
}
