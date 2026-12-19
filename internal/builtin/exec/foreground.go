package exec

import (
	"os"
	"os/signal"
	"sync"
	"syscall"
)

// foreground tracks the running children that inherited this process's stdin.
// Signal dispositions belong to the process, so this state does too.
var foreground struct {
	sync.Mutex
	children int
	quit     chan os.Signal
}

// ForegroundChild reports whether a child that inherited stdin is running. The
// signals a terminal sends are then the child's to interpret, however often
// they arrive, and this process only waits for it, as a shell does.
func ForegroundChild() bool {
	foreground.Lock()
	defer foreground.Unlock()
	return foreground.children > 0
}

// enterForeground registers a child and returns the function that removes it.
// Until then SIGQUIT is discarded here, because the terminal also sends it to
// the child and the Go runtime would otherwise dump every stack and exit. A
// caught signal, unlike an ignored one, is back to its default in the child.
func enterForeground() (leave func()) {
	foreground.Lock()
	defer foreground.Unlock()
	if foreground.children == 0 {
		foreground.quit = make(chan os.Signal, 1)
		signal.Notify(foreground.quit, syscall.SIGQUIT)
	}
	foreground.children++
	return sync.OnceFunc(func() {
		foreground.Lock()
		defer foreground.Unlock()
		foreground.children--
		if foreground.children == 0 {
			signal.Stop(foreground.quit)
		}
	})
}
