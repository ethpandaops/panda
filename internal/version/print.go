package version

import (
	"encoding/json"
	"fmt"
	"io"
)

func Info() map[string]string {
	return map[string]string{
		"version":    Version,
		"git_commit": GitCommit,
		"build_time": BuildTime,
	}
}

func Fprint(w io.Writer, name string, asJSON bool) error {
	if asJSON {
		data, err := json.MarshalIndent(Info(), "", "  ")
		if err != nil {
			return fmt.Errorf("marshaling version info: %w", err)
		}

		_, err = fmt.Fprintln(w, string(data))

		return err
	}

	_, err := fmt.Fprintf(w, "%s version %s (commit: %s, built: %s)\n",
		name, Version, GitCommit, BuildTime)

	return err
}
