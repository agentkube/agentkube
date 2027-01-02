package handlers

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/agentkube/operator/pkg/kubeconfig"
)

const printedWord = "word: "

// TestPrintWords is not a test. TestTerminalCommandKeepsEachWord runs it in place of kubectl.
func TestPrintWords(t *testing.T) {
	if os.Getenv("AGENTKUBE_PRINT_WORDS") == "" {
		t.Skip("only used by another test")
	}
	for _, word := range flag.Args() {
		fmt.Println(printedWord + word)
	}
}

func TestTerminalCommandKeepsEachWord(t *testing.T) {
	t.Setenv("AGENTKUBE_PRINT_WORDS", "1")
	cluster := &kubeconfig.Context{OriginalName: "R&D (team) one", Path: "my files/config"}

	command, err := kubectlCommandFor(cluster, "kubectl  debug node/a&b $HOME;c (d) -it --image=busybox", runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}

	arguments := strings.TrimPrefix(command, "kubectl ")
	output, err := shellForTest(os.Args[0] + " -test.run=^TestPrintWords$ -- " + arguments).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}

	var got []string
	for _, line := range strings.Split(string(output), "\n") {
		if word, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), printedWord); ok {
			got = append(got, word)
		}
	}

	want := []string{"--context", "R&D (team) one", "--kubeconfig", "my files/config",
		"debug", "node/a&b", "$HOME;c", "(d)", "-it", "--image=busybox"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestWordsATerminalCannotHoldAreRefused(t *testing.T) {
	for _, test := range []struct{ word, goos string }{
		{"two\nlines", "darwin"}, {"two\nlines", "linux"}, {"two\nlines", "windows"},
		{"%PATH%", "windows"}, {`a"b`, "windows"},
	} {
		if got, err := quoteForShell(test.word, test.goos); err == nil {
			t.Errorf("%s: %q was accepted as %s", test.goos, test.word, got)
		}
	}

	if _, err := kubectlCommandFor(&kubeconfig.Context{OriginalName: "dev"}, "kubectl debug node/%PATH%", "windows"); err == nil {
		t.Error("a variable was accepted in a Windows command")
	}
}
