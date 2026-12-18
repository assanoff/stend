package cli

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/assanoff/stend/internal/hurl"
)

// reportCommand is `stend report`: works with the hurl HTML report (report/;
// with .stend/stend.yaml the report directory of the stand).
type reportCommand struct {
	Open reportOpenCmd `command:"open" description:"open the latest HTML report in a browser: report/index.html, or with .stend/stend.yaml that of the stand"`
}

// reportOpenCmd is `stend report open`.
type reportOpenCmd struct {
	Name string `long:"name" value-name:"NAME" description:"with .stend/stend.yaml: the report of the copy of the stand named NAME"`
}

func (c *reportOpenCmd) Execute(_ []string) error {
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
	fmt.Printf("[REPORT] Opening file://%s\n", abs)
	return openInBrowser(abs)
}

// openInBrowser opens the path with the OS default application (open/xdg-open).
func openInBrowser(path string) error {
	opener := browser()
	if _, err := exec.LookPath(opener); err != nil {
		return fmt.Errorf("%q not found for opening the report; open it manually: file://%s", opener, path)
	}
	return exec.Command(opener, path).Start()
}

// openURL opens url, http:// or file://, with the default application of
// the system.
func openURL(url string) error {
	opener := browser()
	if _, err := exec.LookPath(opener); err != nil {
		return fmt.Errorf("%q not found for opening %s: open it by hand",
			opener, url)
	}
	return exec.Command(opener, url).Start()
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
