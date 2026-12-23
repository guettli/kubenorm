package walk

import (
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// volumeNameDOS asks GetFinalPathNameByHandle for a path with a drive
// letter (VOLUME_NAME_DOS), which golang.org/x/sys/windows does not define.
const volumeNameDOS = 0x0

// Resolve returns the absolute path of p with symlinks resolved, as the
// key of a directory or file: two paths of one file resolve to the same
// string.
//
// It asks Windows for the final path of the opened file instead of using
// filepath.EvalSymlinks, which drops the drive of a link to a rooted path
// (a link to \ resolves to \ alone, and filepath.Abs then puts the drive of
// the working directory in front) and gets a link to another drive wrong.
// The final path has long names, not short ones like RUNNER~1.
func Resolve(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err //nolint:wrapcheck // the callers name the path
	}

	name, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return "", err //nolint:wrapcheck // the callers name the path
	}

	// No access rights: only the name is read. Backup semantics opens
	// directories too.
	h, err := windows.CreateFile(name, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", fmt.Errorf("opening %s: %w", abs, err)
	}

	defer func() { _ = windows.CloseHandle(h) }()

	buf := make([]uint16, windows.MAX_PATH)

	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), volumeNameDOS) //nolint:gosec // len(buf) is at most a returned uint32
		if err != nil {
			return "", fmt.Errorf("final path of %s: %w", abs, err)
		}

		if int(n) < len(buf) {
			break
		}

		buf = make([]uint16, n)
	}

	// \\?\C:\dir or \\?\UNC\server\share\dir.
	final := windows.UTF16ToString(buf)
	if rest, ok := strings.CutPrefix(final, `\\?\UNC\`); ok {
		return `\\` + rest, nil
	}

	return strings.TrimPrefix(final, `\\?\`), nil
}
