package node

import (
	"os"

	"github.com/joeycumines/goja"
	"golang.org/x/term"
)

// TtyRequire is the loader for require("tty"). The subset is isatty(fd), which
// is synchronous in Node too: it queries the descriptor and never waits.
// Scripts can only hold the three standard descriptors, so any other value
// reports false, as Node does for an invalid one.
func TtyRequire(_ *goja.Runtime, module *goja.Object) {
	exports := module.Get("exports").(*goja.Object)
	_ = exports.Set("isatty", func(fd goja.Value) bool {
		if fd == nil {
			return false
		}
		n, ok := fd.Export().(int64)
		if !ok {
			return false
		}
		switch n {
		case 0:
			return term.IsTerminal(int(os.Stdin.Fd()))
		case 1:
			return term.IsTerminal(int(os.Stdout.Fd()))
		case 2:
			return term.IsTerminal(int(os.Stderr.Fd()))
		default:
			return false
		}
	})
}
