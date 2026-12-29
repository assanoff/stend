package cli

import (
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/assanoff/stend/internal/hurl"
)

// reportCommand is `stend report`: works with the hurl HTML report (report/;
// with .stend/stend.yaml the report directory of the stand).
type reportCommand struct {
	Open reportOpenCommand `command:"open" description:"open the latest HTML report in a browser: report/index.html, or with .stend/stend.yaml that of the stand"`
}

// reportOpenCommand is `stend report open`.
type reportOpenCommand struct {
	Name string `long:"name" value-name:"NAME" description:"with .stend/stend.yaml: open the report of the copy of the stand named NAME"`
}

func (c *reportOpenCommand) Execute(args []string) error {
	if err := noMore("report open", args); err != nil {
		return err
	}
	t, err := findTarget(c.Name, newStands)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(filepath.Join(t.report, "index.html"))
	if err != nil {
		return err
	}
	if !hurl.FileExists(abs) {
		return fmt.Errorf("report not found: %s (run `stend suite --report` first)", abs)
	}
	return openReport(t.stdout, abs)
}

// openReport opens the report at path, an HTML file, with the default
// application of the system, and says so on w. The opener gets the path
// itself, not a file:// URL: openers take such a URL apart each in its own way
// (xdg-open cuts it at # and ?).
func openReport(w io.Writer, path string) error {
	_, _ = fmt.Fprintf(w, "[REPORT] Opening file://%s\n", path)
	return openWith(path, "the report; open it manually: file://"+path)
}

// openURL opens target, an http:// URL or a file path, with the default
// application of the system.
func openURL(target string) error {
	return openWith(target, target+"; open it manually")
}

// openWith opens arg with the default application of the system; what
// says in the error what it is when there is no such application.
func openWith(arg, what string) error {
	opener := browser()
	if _, err := exec.LookPath(opener); err != nil {
		return fmt.Errorf("%q not found for opening %s", opener, what)
	}
	return startOpener(opener, arg)
}

// startOpener starts the program opener with arg and does not wait for it;
// a variable for the tests.
var startOpener = func(opener, arg string) error {
	return exec.Command(opener, arg).Start()
}

// browser returns the program that opens a file or a URL with the default
// application of the system.
func browser() string {
	switch runtime.GOOS {
	case "darwin":
		return "open"
	case "windows":
		return "explorer"
	}
	return "xdg-open"
}
