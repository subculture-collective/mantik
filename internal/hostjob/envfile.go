package hostjob

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// maxEnvFile is the largest settings file ReadEnvFile reads.
const maxEnvFile = 64 << 10

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ReadEnvFile reads NAME=value lines, for the env argument of Runner.Start. A
// leading "~/" means the home directory. An empty path reads nothing. Their
// values are never shown: an error names the file, never a line of it.
func ReadEnvFile(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(path, "~/") {
		path = filepath.Join(home, path[2:])
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > maxEnvFile {
		return nil, errors.New("the settings file cannot be read")
	}
	var out []string
	for line := range strings.SplitSeq(string(raw), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && envName.MatchString(key) {
			out = append(out, key+"="+strings.Trim(value, `"'`))
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s holds no settings", filepath.Base(path))
	}
	return out, nil
}
