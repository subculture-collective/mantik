package alpaca

import (
	"fmt"
	"os"
	"testing"
)

// Gitea runs journal tests on tmpfs to avoid runner disk contention during
// fsync. Set TMPDIR inside the test binary so Go can still build and execute
// tests outside the small, often noexec /dev/shm mount.
func TestMain(m *testing.M) {
	if dir := os.Getenv("MANTIK_ALPACA_TEST_TMPDIR"); dir != "" {
		if err := os.Setenv("TMPDIR", dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}
