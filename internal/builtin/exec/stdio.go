package exec

import (
	"fmt"
	"io"
	"os"
	osexec "os/exec"

	"github.com/joeycumines/goja"
)

// StdioMode selects what one of a spawned child's standard streams is
// connected to. The zero value is StdioPipe.
type StdioMode int

const (
	// StdioPipe connects the stream to a pipe the caller reads or writes.
	StdioPipe StdioMode = iota
	// StdioInherit gives the child this process's own stream: the same file,
	// terminal or pipe, with nothing copying bytes in between.
	StdioInherit
	// StdioIgnore connects the stream to the null device.
	StdioIgnore
)

// childOutput is one output stream's two ends as spawnChild wires them. Both
// are nil unless the stream is piped.
type childOutput struct {
	reader *os.File
	writer *os.File
}

// openChildOutput resolves mode for an output stream, returning the writer to
// install on the command. A nil io.Writer makes os/exec open the null device.
func openChildOutput(mode StdioMode, inherited *os.File) (childOutput, io.Writer, error) {
	switch mode {
	case StdioInherit:
		return childOutput{}, inherited, nil
	case StdioIgnore:
		return childOutput{}, nil, nil
	default:
		reader, writer, err := os.Pipe()
		if err != nil {
			return childOutput{}, nil, err
		}
		return childOutput{reader: reader, writer: writer}, writer, nil
	}
}

func (o childOutput) closeWriter() error {
	if o.writer == nil {
		return nil
	}
	return o.writer.Close()
}

// Close releases the parent's read end. It is a no-op for an unpiped stream.
func (o childOutput) Close() error {
	if o.reader == nil {
		return nil
	}
	return o.reader.Close()
}

// openChildInput resolves mode for the child's stdin. The returned pipe is nil
// unless the stream is piped.
func openChildInput(cmd *osexec.Cmd, mode StdioMode) (io.WriteCloser, error) {
	switch mode {
	case StdioInherit:
		cmd.Stdin = os.Stdin
		return nil, nil
	case StdioIgnore:
		return nil, nil
	default:
		return cmd.StdinPipe()
	}
}

func closeChildInput(pipe io.Closer) error {
	if pipe == nil {
		return nil
	}
	return pipe.Close()
}

// parseStdio reads spawn's stdio option, Node's spelling: one mode for all
// three streams, or an array of up to three where a missing, null or undefined
// entry means "pipe". Anything else panics with a TypeError, because a
// misspelled mode silently falling back to a pipe would leave the child
// blocked on output nothing reads.
func parseStdio(rt *goja.Runtime, value goja.Value) (modes [3]StdioMode) {
	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		return modes
	}
	entries, ok := value.Export().([]any)
	if !ok {
		mode := parseStdioMode(rt, value.Export())
		return [3]StdioMode{mode, mode, mode}
	}
	if len(entries) > len(modes) {
		panic(rt.NewTypeError("spawn: stdio supports only stdin, stdout and stderr"))
	}
	for i, entry := range entries {
		if entry != nil {
			modes[i] = parseStdioMode(rt, entry)
		}
	}
	return modes
}

func parseStdioMode(rt *goja.Runtime, value any) StdioMode {
	switch value {
	case "pipe":
		return StdioPipe
	case "inherit":
		return StdioInherit
	case "ignore":
		return StdioIgnore
	default:
		panic(rt.NewTypeError(fmt.Sprintf("spawn: stdio must be 'pipe', 'inherit' or 'ignore', got %v", value)))
	}
}
