package cli

import (
	"cmp"
	"fmt"
	"io"
	"runtime/debug"
)

// Version and Revision are set with -ldflags -X by the image build, which has
// no .git for Go to record the source from.
var Version, Revision string

func runVersion(out io.Writer) error {
	version, revision, modified := Version, Revision, ""
	if info, ok := debug.ReadBuildInfo(); ok {
		version = cmp.Or(version, info.Main.Version)
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				revision = setting.Value
			case "vcs.modified":
				modified = setting.Value
			}
		}
	}
	_, err := fmt.Fprintf(out, "mantik %s\nvcs.revision=%s\nvcs.modified=%s\n",
		cmp.Or(version, "unknown"), cmp.Or(revision, "unknown"), cmp.Or(modified, "unknown"))
	return err
}
