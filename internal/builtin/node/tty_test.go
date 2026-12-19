package node

import "testing"

func TestTty_IsattyRejectsNonDescriptors(t *testing.T) {
	t.Parallel()
	got := runScript(t, `
		const { isatty } = require("tty");
		report(JSON.stringify([isatty(), isatty(null), isatty("0"), isatty(-1), isatty(1.5), isatty(99), typeof isatty(0)]));
	`)
	if want := `[false,false,false,false,false,false,"boolean"]`; got != want {
		t.Fatalf("isatty = %s, want %s", got, want)
	}
}
